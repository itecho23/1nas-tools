package api

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/itecho23/1nas-tools/internal/backup"
	"github.com/itecho23/1nas-tools/internal/compose"
	"github.com/itecho23/1nas-tools/internal/instances"
	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/tasks"
)

// projectFiles are the files of a compose project directory that config edits
// and updates rewrite. The pinned package (.template/) is captured as well.
var projectFiles = []string{"compose.yaml", ".env", configFile, "metadata.json"}

type savedFile struct {
	data    []byte
	mode    os.FileMode
	present bool
}

// projectSnapshot is an in-memory copy of a compose project's own files
// (small: compose.yaml, .env, config.json, metadata.json and .template/).
type projectSnapshot struct {
	dir    string
	files  map[string]savedFile
	pinned map[string]savedFile // relative to .template
}

func captureProject(dir string) (*projectSnapshot, error) {
	snap := &projectSnapshot{dir: dir, files: map[string]savedFile{}, pinned: map[string]savedFile{}}
	for _, name := range projectFiles {
		item, err := readSaved(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		snap.files[name] = item
	}
	root := filepath.Join(dir, pinnedDir)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if errors.Is(err, os.ErrNotExist) {
			return filepath.SkipAll
		}
		if err != nil {
			return err
		}
		if entry.Type().IsRegular() {
			rel, _ := filepath.Rel(root, path)
			item, err := readSaved(path)
			if err != nil {
				return err
			}
			snap.pinned[rel] = item
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return snap, nil
}

func readSaved(path string) (savedFile, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return savedFile{}, nil
	}
	if err != nil {
		return savedFile{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return savedFile{}, err
	}
	return savedFile{data: data, mode: info.Mode().Perm(), present: true}, nil
}

// restore writes every captured file back and removes files that did not
// exist; .template/ is replaced as a whole.
func (p *projectSnapshot) restore() error {
	var problems []error
	for name, item := range p.files {
		path := filepath.Join(p.dir, name)
		if !item.present {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				problems = append(problems, err)
			}
			continue
		}
		if err := os.WriteFile(path, item.data, item.mode); err != nil {
			problems = append(problems, err)
		}
	}
	root := filepath.Join(p.dir, pinnedDir)
	if err := os.RemoveAll(root); err != nil {
		problems = append(problems, err)
	}
	for rel, item := range p.pinned {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			problems = append(problems, err)
			continue
		}
		if err := os.WriteFile(path, item.data, item.mode); err != nil {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}

// rollbackPlan describes how to return an instance to its state before a
// failed config edit or update.
type rollbackPlan struct {
	detail  instances.Detail
	project compose.Project
	files   *projectSnapshot
	backups *backup.Service
	// manifest, when set and restoreData is true, restores the compose
	// directory and the backed up mounts from the pre-update backup (data
	// may have been migrated by the new version).
	manifest    *backup.Manifest
	restoreData bool
	targets     map[string]string
	// restart brings the previous version back up (the instance was running
	// or had been stopped only for the backup).
	restart bool
	action  string // audit action
}

// rollback stops the new containers, restores files (and data), restarts
// the previous configuration and records the outcome in the task log. It
// returns a short summary for the failure message.
func (s *Server) rollback(run *tasks.Run, plan rollbackPlan) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	run.Log("warn", "开始回滚到更新前的状态")
	if err := s.compose.Down(ctx, plan.project); err != nil {
		run.Log("warn", "停止新版本失败："+err.Error())
	}
	restored := "配置文件"
	if plan.restoreData && plan.manifest != nil && plan.backups != nil {
		if err := plan.backups.Restore(ctx, plan.manifest, plan.targets); err != nil {
			run.Log("error", "从备份恢复数据失败："+err.Error()+"；改为只恢复配置文件，备份 "+plan.manifest.ID+" 仍保留，可手动恢复")
			if err := plan.files.restore(); err != nil {
				run.Log("error", "恢复配置文件失败："+err.Error())
			}
		} else {
			restored = "配置文件与数据（备份 " + plan.manifest.ID + "）"
			run.Log("info", "已从备份 "+plan.manifest.ID+" 恢复配置与数据")
		}
	} else if err := plan.files.restore(); err != nil {
		run.Log("error", "恢复配置文件失败："+err.Error())
	} else {
		run.Log("info", "已恢复 compose.yaml、.env、config.json 与固定模板")
	}

	status := model.InstanceStatusStopped
	summary := "已恢复" + restored + "，应用保持停止"
	if plan.restart {
		err := s.compose.Up(ctx, plan.project)
		if err == nil {
			err = s.compose.Health(ctx, plan.project)
		}
		if err != nil {
			status = model.InstanceStatusFailed
			summary = "已恢复" + restored + "，但旧版本未能重新启动：" + err.Error()
			run.Log("error", "旧版本重新启动失败："+err.Error())
		} else {
			status = model.InstanceStatusRunning
			summary = "已回滚：恢复" + restored + "并重新启动旧版本"
			run.Log("info", "旧版本已重新启动并通过健康检查")
		}
	}
	if err := s.instances.UpdateStatus(context.Background(), plan.detail.ID, status); err != nil {
		run.Log("warn", "更新实例状态失败："+err.Error())
	}
	result := "rolled_back"
	if status == model.InstanceStatusFailed {
		result = "rollback_failed"
	}
	s.recordAudit(context.Background(), model.AuditEvent{Action: plan.action, Target: plan.detail.ID, Result: result, Detail: summary})
	return summary
}

// withRollback wraps a task failure with the rollback summary.
func withRollback(err error, summary string) error {
	var failure *tasks.Failure
	if errors.As(err, &failure) {
		return tasks.Fail(failure.Code, fmt.Sprintf("%s。%s", failure.Message, summary))
	}
	return fmt.Errorf("%w。%s", err, summary)
}
