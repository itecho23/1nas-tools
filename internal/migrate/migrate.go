package migrate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/itecho23/1nas-tools/internal/datalayout"
)

// Compose project file names that carry expanded host paths. .template/ holds
// template variables and is never touched.
var (
	textProjectFiles = map[string]bool{"compose.yaml": true, ".env": true}
	jsonProjectFiles = map[string]bool{"config.json": true, "metadata.json": true}
)

// Options configures one migration run.
type Options struct {
	// DataDir is the panel data directory (absolute).
	DataDir string
	// Rule is the prefix rewrite.
	Rule Rule
	// BackupDir receives an unmodified copy of every file that will change,
	// keeping the path relative to DataDir. Required unless DryRun or there is
	// nothing to change.
	BackupDir string
	// DryRun computes and reports the changes without writing anything.
	DryRun bool
	// WriteFile replaces the atomic file writer. Tests inject failures here.
	// Nil uses WriteFileAtomic.
	WriteFile func(path string, data []byte, perm os.FileMode) error
	// BeforeCommit runs inside the SQLite transaction just before Commit.
	// Returning an error aborts the migration (database fault injection).
	BeforeCommit func(ctx context.Context, tx *sql.Tx) error
}

// Result summarises what changed (or would change in a dry run).
type Result struct {
	Changed   bool
	Instances int
	Mounts    int
	Settings  int
	Files     int
	// Details lists per-field and per-file changes for --dry-run output.
	Details []string
	// ChangedFiles lists the data-dir relative paths of changed project files.
	ChangedFiles []string
}

type instanceChange struct {
	id          string
	composeDir  string
	desiredJSON string
}

type mountChange struct {
	instanceID string
	role       string
	hostPath   string
}

type settingChange struct {
	key   string
	value string
}

type fileChange struct {
	path     string // absolute
	rel      string // relative to DataDir
	original []byte
	data     []byte
	mode     os.FileMode
}

// Run rewrites the paths in panel.db and in the Compose project files below
// dataDir. The database update and the file writes form one unit: on any
// failure the transaction is rolled back and every written file is restored.
func Run(ctx context.Context, db *sql.DB, opts Options) (Result, error) {
	if db == nil {
		return Result{}, errors.New("migrate: 需要数据库连接")
	}
	if strings.TrimSpace(opts.DataDir) == "" || !filepath.IsAbs(opts.DataDir) {
		return Result{}, fmt.Errorf("migrate: 数据目录必须是绝对路径：%q", opts.DataDir)
	}
	if opts.Rule.from == "" {
		return Result{}, errors.New("migrate: 缺少改写规则")
	}

	instances, mounts, settings, result, err := collectDBChanges(ctx, db, opts.Rule)
	if err != nil {
		return Result{}, err
	}
	files, fileResult, err := collectFileChanges(opts.DataDir, opts.Rule)
	if err != nil {
		return Result{}, err
	}
	result.Files = len(files)
	result.ChangedFiles = fileResult
	for _, rel := range fileResult {
		result.Details = append(result.Details, "文件 "+filepath.ToSlash(rel))
	}
	result.Changed = result.Instances > 0 || result.Mounts > 0 || result.Settings > 0 || result.Files > 0
	if !result.Changed || opts.DryRun {
		return result, nil
	}
	if strings.TrimSpace(opts.BackupDir) == "" {
		return Result{}, errors.New("migrate: 需要 --backup 目录用于保存原文件")
	}
	if err := backupFiles(opts.DataDir, opts.BackupDir, files); err != nil {
		return Result{}, err
	}

	pathMapPath := filepath.Join(opts.DataDir, "migration", "path-map.json")
	oldPathMap, pathMapExisted, err := readOptional(pathMapPath)
	if err != nil {
		return Result{}, fmt.Errorf("migrate: 读取 %s 失败: %w", pathMapPath, err)
	}
	newPathMap, err := appendPathMap(oldPathMap, opts.Rule, time.Now().UTC())
	if err != nil {
		return Result{}, fmt.Errorf("migrate: 生成 path-map.json 失败: %w", err)
	}

	writer := opts.WriteFile
	if writer == nil {
		writer = WriteFileAtomic
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Result{}, fmt.Errorf("migrate: 开始数据库事务失败（如面板正在运行请先停止）：%w", err)
	}
	// Take the write lock up front: the database and the project files must be
	// rewritten as one unit, even when only files change.
	if _, err := tx.ExecContext(ctx, "UPDATE schema_migrations SET version = version WHERE 0"); err != nil {
		_ = tx.Rollback()
		return Result{}, fmt.Errorf("migrate: 获取数据库写锁失败（如面板正在运行请先停止）：%w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if err := applyDBChanges(ctx, tx, instances, mounts, settings); err != nil {
		return Result{}, err
	}

	var written []fileChange
	pathMapWritten := false
	fail := func(cause error) (Result, error) {
		var problems []error
		for _, change := range written {
			if err := os.WriteFile(change.path, change.original, change.mode); err != nil {
				problems = append(problems, fmt.Errorf("恢复 %s: %w", change.rel, err))
			}
		}
		if pathMapWritten {
			if pathMapExisted {
				if err := os.WriteFile(pathMapPath, oldPathMap, 0o640); err != nil {
					problems = append(problems, fmt.Errorf("恢复 path-map.json: %w", err))
				}
			} else if err := os.Remove(pathMapPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				problems = append(problems, fmt.Errorf("删除 path-map.json: %w", err))
			}
		}
		_ = tx.Rollback()
		if len(problems) > 0 {
			return Result{}, fmt.Errorf("%w（回滚时出错：%v）", cause, errors.Join(problems...))
		}
		return Result{}, cause
	}

	for _, change := range files {
		if err := writer(change.path, change.data, change.mode); err != nil {
			return fail(fmt.Errorf("migrate: 写入 %s 失败: %w", change.rel, err))
		}
		written = append(written, change)
	}
	if err := writer(pathMapPath, newPathMap, 0o640); err != nil {
		return fail(fmt.Errorf("migrate: 写入 path-map.json 失败: %w", err))
	}
	pathMapWritten = true
	if opts.BeforeCommit != nil {
		if err := opts.BeforeCommit(ctx, tx); err != nil {
			return fail(fmt.Errorf("migrate: 数据库更新失败: %w", err))
		}
	}
	if err := tx.Commit(); err != nil {
		return fail(fmt.Errorf("migrate: 提交数据库失败: %w", err))
	}
	committed = true
	return result, nil
}

// collectDBChanges reads the tables that can contain host paths and computes
// their new values. Rows whose value does not change are omitted.
func collectDBChanges(ctx context.Context, db *sql.DB, rule Rule) ([]instanceChange, []mountChange, []settingChange, Result, error) {
	var result Result
	instances, err := collectInstances(ctx, db, rule, &result)
	if err != nil {
		return nil, nil, nil, Result{}, err
	}
	mounts, err := collectMounts(ctx, db, rule, &result)
	if err != nil {
		return nil, nil, nil, Result{}, err
	}
	settings, err := collectSettings(ctx, db, rule, &result)
	if err != nil {
		return nil, nil, nil, Result{}, err
	}
	return instances, mounts, settings, result, nil
}

func collectInstances(ctx context.Context, db *sql.DB, rule Rule, result *Result) ([]instanceChange, error) {
	rows, err := db.QueryContext(ctx, "SELECT id, compose_dir, desired_json FROM instances ORDER BY seq ASC")
	if err != nil {
		return nil, fmt.Errorf("migrate: 读取 instances 失败: %w", err)
	}
	defer rows.Close()
	var changes []instanceChange
	for rows.Next() {
		var id, composeDir, desiredJSON string
		if err := rows.Scan(&id, &composeDir, &desiredJSON); err != nil {
			return nil, fmt.Errorf("migrate: 扫描 instances 失败: %w", err)
		}
		newDir, dirChanged := rule.RewritePath(composeDir)
		newDesired, desiredChanged := rewriteDesiredJSON(desiredJSON, rule)
		if !dirChanged && desiredChanged == 0 {
			continue
		}
		if dirChanged {
			result.Details = append(result.Details, fmt.Sprintf("instances %s compose_dir: %s -> %s", id, composeDir, newDir))
		}
		if desiredChanged > 0 {
			result.Details = append(result.Details, fmt.Sprintf("instances %s desired_json: %d 个字符串", id, desiredChanged))
		}
		result.Instances++
		changes = append(changes, instanceChange{id: id, composeDir: newDir, desiredJSON: newDesired})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("migrate: 读取 instances 失败: %w", err)
	}
	return changes, nil
}

func collectMounts(ctx context.Context, db *sql.DB, rule Rule, result *Result) ([]mountChange, error) {
	rows, err := db.QueryContext(ctx, "SELECT instance_id, role, host_path FROM instance_mounts ORDER BY instance_id ASC, role ASC")
	if err != nil {
		return nil, fmt.Errorf("migrate: 读取 instance_mounts 失败: %w", err)
	}
	defer rows.Close()
	var changes []mountChange
	for rows.Next() {
		var instanceID, role, hostPath string
		if err := rows.Scan(&instanceID, &role, &hostPath); err != nil {
			return nil, fmt.Errorf("migrate: 扫描 instance_mounts 失败: %w", err)
		}
		newPath, changed := rule.RewritePath(hostPath)
		if !changed {
			continue
		}
		result.Details = append(result.Details, fmt.Sprintf("instance_mounts %s/%s: %s -> %s", instanceID, role, hostPath, newPath))
		result.Mounts++
		changes = append(changes, mountChange{instanceID: instanceID, role: role, hostPath: newPath})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("migrate: 读取 instance_mounts 失败: %w", err)
	}
	return changes, nil
}

func collectSettings(ctx context.Context, db *sql.DB, rule Rule, result *Result) ([]settingChange, error) {
	rows, err := db.QueryContext(ctx, "SELECT key, value FROM settings ORDER BY key ASC")
	if err != nil {
		return nil, fmt.Errorf("migrate: 读取 settings 失败: %w", err)
	}
	defer rows.Close()
	var changes []settingChange
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, fmt.Errorf("migrate: 扫描 settings 失败: %w", err)
		}
		newValue, changed := rewriteSettingValue(key, value, rule)
		if changed == 0 {
			continue
		}
		result.Details = append(result.Details, fmt.Sprintf("settings %s: %d 处", key, changed))
		result.Settings++
		changes = append(changes, settingChange{key: key, value: newValue})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("migrate: 读取 settings 失败: %w", err)
	}
	return changes, nil
}

func applyDBChanges(ctx context.Context, tx *sql.Tx, instances []instanceChange, mounts []mountChange, settings []settingChange) error {
	for _, change := range instances {
		if _, err := tx.ExecContext(ctx, "UPDATE instances SET compose_dir = ?, desired_json = ? WHERE id = ?", change.composeDir, change.desiredJSON, change.id); err != nil {
			return fmt.Errorf("migrate: 更新实例 %s 失败: %w", change.id, err)
		}
	}
	for _, change := range mounts {
		if _, err := tx.ExecContext(ctx, "UPDATE instance_mounts SET host_path = ? WHERE instance_id = ? AND role = ?", change.hostPath, change.instanceID, change.role); err != nil {
			return fmt.Errorf("migrate: 更新实例挂载 %s/%s 失败: %w", change.instanceID, change.role, err)
		}
	}
	for _, change := range settings {
		if _, err := tx.ExecContext(ctx, "UPDATE settings SET value = ? WHERE key = ?", change.value, change.key); err != nil {
			return fmt.Errorf("migrate: 更新设置 %s 失败: %w", change.key, err)
		}
	}
	return nil
}

// collectFileChanges walks compose/ and rewrites the project files. The
// pinned .template/ directory is skipped; backups/ and tasks/ are outside
// compose/ and therefore untouched.
func collectFileChanges(dataDir string, rule Rule) ([]fileChange, []string, error) {
	root := datalayout.ComposeRoot(dataDir)
	var changes []fileChange
	var rels []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, os.ErrNotExist) {
				return filepath.SkipAll
			}
			return walkErr
		}
		if entry.IsDir() {
			if entry.Name() == ".template" {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		name := entry.Name()
		isText := textProjectFiles[name]
		isJSON := jsonProjectFiles[name]
		if !isText && !isJSON {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		original, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("migrate: 读取 %s 失败: %w", path, err)
		}
		var updated string
		var count int
		switch name {
		case "compose.yaml":
			updated, count = rewriteCompose(string(original), rule)
		case ".env":
			updated, count = rewriteEnvFile(string(original), rule)
		case "config.json":
			updated, count = rewriteConfigJSON(string(original), rule)
		case "metadata.json":
			updated, count = rewriteMetadataJSON(string(original), rule)
		}
		if count == 0 {
			return nil
		}
		rel, err := filepath.Rel(dataDir, path)
		if err != nil {
			return err
		}
		changes = append(changes, fileChange{
			path:     path,
			rel:      rel,
			original: original,
			data:     []byte(updated),
			mode:     info.Mode().Perm(),
		})
		rels = append(rels, rel)
		return nil
	})
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("migrate: 扫描 compose 目录失败: %w", err)
	}
	return changes, rels, nil
}

// backupFiles copies every file that will change to backupDir, preserving its
// path relative to dataDir.
func backupFiles(dataDir, backupDir string, changes []fileChange) error {
	for _, change := range changes {
		target := filepath.Join(backupDir, change.rel)
		if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
			return fmt.Errorf("migrate: 创建备份目录失败: %w", err)
		}
		if err := os.WriteFile(target, change.original, change.mode); err != nil {
			return fmt.Errorf("migrate: 备份 %s 失败: %w", change.rel, err)
		}
	}
	return nil
}

type pathMapEntry struct {
	From string `json:"from"`
	To   string `json:"to"`
	At   string `json:"at"`
}

// appendPathMap appends {from,to,at} to an existing path-map.json document.
func appendPathMap(old []byte, rule Rule, now time.Time) ([]byte, error) {
	entries := make([]pathMapEntry, 0, 4)
	if len(strings.TrimSpace(string(old))) > 0 {
		if err := json.Unmarshal(old, &entries); err != nil {
			return nil, fmt.Errorf("现有文件不是合法的 JSON 数组: %w", err)
		}
	}
	entries = append(entries, pathMapEntry{From: rule.from, To: rule.to, At: now.Format(time.RFC3339)})
	body, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(body, '\n'), nil
}

func readOptional(path string) ([]byte, bool, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		return data, true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	return nil, false, err
}

// WriteFileAtomic writes data to a temporary file in the destination directory
// and renames it over path, so a crash never leaves a half-written project
// file. It is the default Options.WriteFile.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".migrate-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Chmod(perm); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
