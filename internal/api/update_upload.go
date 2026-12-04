package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/itecho23/1nas-tools/internal/catalog/signing"
	"github.com/itecho23/1nas-tools/internal/installmode"
	"github.com/itecho23/1nas-tools/internal/release"
	"github.com/itecho23/1nas-tools/internal/selfupdate"
	"github.com/itecho23/1nas-tools/internal/updates"
	"github.com/itecho23/1nas-tools/internal/version"
)

const (
	maxUpdateSumsBytes = 256 << 10
	maxUpdateSigBytes  = 16 << 10
)

// handleSystemUpdateUpload accepts a manually downloaded Release_Archive (.tar.gz)
// — optionally accompanied by SHA256SUMS and SHA256SUMS.sig for offline hosts —
// verifies its Ed25519 signature and SHA-256 digest, and launches the native
// Update_Helper using the exact same atomic install + health + rollback flow.
func (s *Server) handleSystemUpdateUpload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	if s.installDetection.Mode != installmode.ModeNative {
		writeError(w, http.StatusConflict, CodeUpdateUnavailable, "离线安装包更新仅支持直接安装（native）部署；Docker 部署请拉取或导入镜像更新", map[string]any{"mode": string(s.installDetection.Mode)})
		return
	}
	if !s.systemdRun() || strings.TrimSpace(s.invocationID()) == "" {
		reason := "面板不是由 systemd 托管，请使用手动更新命令"
		writeError(w, http.StatusConflict, CodeUpdateUnavailable, "当前部署无法立即更新："+reason, map[string]any{"reason": reason})
		return
	}
	if s.updateInProgress() {
		applyErr := s.inProgressError()
		writeError(w, applyErr.status, applyErr.code, applyErr.message, applyErr.details)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, selfupdate.NativeMaxArtifactSize+(8<<20))
	reader, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "上传请求必须是 multipart/form-data", nil)
		return
	}

	updateID := selfupdate.NewUpdateID()
	uploadDir := filepath.Join(s.selfStore.UploadsDir(), updateID)
	if err := os.MkdirAll(uploadDir, 0o750); err != nil {
		writeError(w, http.StatusInternalServerError, CodeUpdateStart, "创建更新上传目录失败："+err.Error(), nil)
		return
	}
	keepUploadDir := false
	defer func() {
		if !keepUploadDir {
			_ = os.RemoveAll(uploadDir)
		}
	}()

	var (
		archiveName   string
		archivePath   string
		archiveSize   int64
		archiveSHA256 string
		sumsBytes     []byte
		sigBytes      []byte
	)

	for {
		part, nextErr := reader.NextPart()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			writeMultipartError(w, nextErr, selfupdate.NativeMaxArtifactSize)
			return
		}
		field := part.FormName()
		switch field {
		case "archive", "file":
			rawName := filepath.Base(strings.TrimSpace(part.FileName()))
			if rawName == "" || rawName == "." || rawName == "/" || strings.ContainsAny(rawName, `/\`) {
				part.Close()
				writeError(w, http.StatusBadRequest, CodeInvalidRequest, "请上传有效的 .tar.gz 安装包文件", map[string]any{"field": "archive"})
				return
			}
			ver, arch, parseErr := parseReleaseArchiveFilename(rawName)
			if parseErr != nil {
				part.Close()
				writeError(w, http.StatusBadRequest, CodeInvalidRequest, parseErr.Error(), map[string]any{"field": "archive"})
				return
			}
			if arch != runtime.GOARCH {
				part.Close()
				writeError(w, http.StatusBadRequest, CodeInvalidRequest, fmt.Sprintf("安装包架构为 linux_%s，与当前主机架构 linux_%s 不匹配", arch, runtime.GOARCH), map[string]any{"field": "archive", "expectedArch": runtime.GOARCH, "gotArch": arch})
				return
			}
			if _, semverErr := version.ParseSemver(ver); semverErr != nil {
				part.Close()
				writeError(w, http.StatusBadRequest, CodeInvalidRequest, "安装包文件名中的版本号不合法："+ver, map[string]any{"field": "archive"})
				return
			}
			destPath := filepath.Join(uploadDir, rawName)
			size, digest, copyErr := saveUploadedArchive(destPath, part, selfupdate.NativeMaxArtifactSize)
			part.Close()
			if copyErr != nil {
				if isMaxBytesErr(copyErr) {
					writeError(w, http.StatusRequestEntityTooLarge, CodeInvalidRequest, "安装包超过 200 MiB 大小限制", map[string]any{"field": "archive"})
					return
				}
				writeError(w, http.StatusBadRequest, CodeInvalidRequest, "保存上传安装包失败："+copyErr.Error(), map[string]any{"field": "archive"})
				return
			}
			archiveName = rawName
			archivePath = destPath
			archiveSize = size
			archiveSHA256 = digest

		case "sums":
			data, readErr := readLimitedPart(part, maxUpdateSumsBytes)
			part.Close()
			if readErr != nil {
				writeError(w, http.StatusBadRequest, CodeInvalidRequest, "读取 SHA256SUMS 失败："+readErr.Error(), map[string]any{"field": "sums"})
				return
			}
			sumsBytes = data

		case "signature", "sig":
			data, readErr := readLimitedPart(part, maxUpdateSigBytes)
			part.Close()
			if readErr != nil {
				writeError(w, http.StatusBadRequest, CodeInvalidRequest, "读取 SHA256SUMS.sig 失败："+readErr.Error(), map[string]any{"field": "signature"})
				return
			}
			sigBytes = data

		default:
			_, _ = io.Copy(io.Discard, io.LimitReader(part, 1<<20))
			part.Close()
		}
	}

	if archivePath == "" {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "请先选择需要上传的 .tar.gz 安装包", map[string]any{"field": "archive"})
		return
	}
	targetVersion, _, _ := parseReleaseArchiveFilename(archiveName)

	localSpec := &selfupdate.LocalPackageSpec{ArchivePath: archivePath}
	switch {
	case len(sumsBytes) > 0 && len(sigBytes) > 0:
		sums, parseErr := release.ParseSums(sumsBytes)
		if parseErr != nil {
			writeError(w, http.StatusBadRequest, CodeInvalidRequest, "SHA256SUMS 格式无效："+parseErr.Error(), map[string]any{"field": "sums"})
			return
		}
		if _, verifyErr := release.VerifySums(sumsBytes, sigBytes, s.trustedKeys); verifyErr != nil {
			writeError(w, http.StatusBadRequest, CodeInvalidRequest, "SHA256SUMS 签名校验失败，请确认使用官方发布的签名文件："+verifyErr.Error(), map[string]any{"field": "signature"})
			return
		}
		expectedDigest, ok := sums[archiveName]
		if !ok {
			writeError(w, http.StatusBadRequest, CodeInvalidRequest, fmt.Sprintf("SHA256SUMS 中不包含 %s", archiveName), map[string]any{"field": "sums"})
			return
		}
		if !strings.EqualFold(expectedDigest, archiveSHA256) {
			writeError(w, http.StatusBadRequest, CodeInvalidRequest, "安装包 SHA-256 摘要与 SHA256SUMS 不一致，文件可能下载不完整或已损坏", map[string]any{"field": "archive"})
			return
		}
		sumsPath := filepath.Join(uploadDir, "SHA256SUMS")
		sigPath := filepath.Join(uploadDir, "SHA256SUMS.sig")
		if err := os.WriteFile(sumsPath, sumsBytes, 0o640); err != nil {
			writeError(w, http.StatusInternalServerError, CodeUpdateStart, "写入 SHA256SUMS 失败："+err.Error(), nil)
			return
		}
		if err := os.WriteFile(sigPath, sigBytes, 0o640); err != nil {
			writeError(w, http.StatusInternalServerError, CodeUpdateStart, "写入 SHA256SUMS.sig 失败："+err.Error(), nil)
			return
		}
		localSpec.SumsPath = sumsPath
		localSpec.SignaturePath = sigPath

	case len(sumsBytes) > 0 || len(sigBytes) > 0:
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "离线签名校验需要同时提供 SHA256SUMS 与 SHA256SUMS.sig；若在线版本已检查，也可仅上传安装包", nil)
		return

	default:
		manifestBytes, manifestSig, ok := s.panelUpd.SignedManifest()
		if !ok {
			writeError(w, http.StatusBadRequest, CodeInvalidRequest, "尚未获取已签名的在线版本信息：请先点击「检查更新」，或在下方同时上传该版本的 SHA256SUMS 与 SHA256SUMS.sig", nil)
			return
		}
		if _, verifyErr := signing.VerifyDetached(manifestBytes, manifestSig, s.trustedKeys); verifyErr != nil {
			writeError(w, http.StatusBadRequest, CodeInvalidRequest, "在线发布清单签名无效，请重新检查更新或上传 SHA256SUMS 与 SHA256SUMS.sig", nil)
			return
		}
		var rel updates.Release
		if err := json.Unmarshal(manifestBytes, &rel); err != nil {
			writeError(w, http.StatusBadRequest, CodeInvalidRequest, "在线发布清单格式错误，请重新检查更新", nil)
			return
		}
		asset := updates.SelectAsset(&rel, "linux", runtime.GOARCH)
		if asset == nil {
			writeError(w, http.StatusBadRequest, CodeInvalidRequest, fmt.Sprintf("在线发布清单缺少 linux_%s 安装包校验信息，请同时上传 SHA256SUMS 与 SHA256SUMS.sig", runtime.GOARCH), nil)
			return
		}
		if asset.Name != archiveName {
			writeError(w, http.StatusBadRequest, CodeInvalidRequest, fmt.Sprintf("上传文件 %s 与当前在线最新版本 %s 不一致；如需安装该版本，请同时上传对应版本的 SHA256SUMS 与 SHA256SUMS.sig", archiveName, asset.Name), map[string]any{"expectedFile": asset.Name})
			return
		}
		if !strings.EqualFold(asset.SHA256, archiveSHA256) {
			writeError(w, http.StatusBadRequest, CodeInvalidRequest, "安装包 SHA-256 摘要校验失败，文件可能下载不完整或已被篡改", map[string]any{"field": "archive"})
			return
		}
		manifestPath := filepath.Join(uploadDir, "latest.json")
		manifestSigPath := filepath.Join(uploadDir, "latest.json.sig")
		if err := os.WriteFile(manifestPath, manifestBytes, 0o640); err != nil {
			writeError(w, http.StatusInternalServerError, CodeUpdateStart, "写入发布清单失败："+err.Error(), nil)
			return
		}
		if err := os.WriteFile(manifestSigPath, manifestSig, 0o640); err != nil {
			writeError(w, http.StatusInternalServerError, CodeUpdateStart, "写入发布清单签名失败："+err.Error(), nil)
			return
		}
		localSpec.ManifestPath = manifestPath
		localSpec.ManifestSigPath = manifestSigPath
	}

	s.applyMu.Lock()
	locked := true
	defer func() {
		if locked {
			s.applyMu.Unlock()
		}
	}()

	if err := s.selfStore.TryLock(); err != nil {
		if errors.Is(err, selfupdate.ErrLocked) {
			applyErr := s.inProgressError()
			writeError(w, applyErr.status, applyErr.code, applyErr.message, applyErr.details)
			return
		}
		writeError(w, http.StatusInternalServerError, CodeUpdateStart, "获取更新锁失败："+err.Error(), nil)
		return
	}
	defer s.selfStore.Unlock()

	s.reconcileUpdates(r.Context())

	now := s.now().UTC()
	if current, err := s.selfStore.Current(); err != nil {
		writeError(w, http.StatusInternalServerError, CodeUpdateStart, "读取更新状态失败："+err.Error(), nil)
		return
	} else if current != nil && current.InProgress(now) {
		applyErr := s.inProgressError()
		writeError(w, applyErr.status, applyErr.code, applyErr.message, applyErr.details)
		return
	}

	state := selfupdate.UpdateState{
		ID:           updateID,
		Mode:         string(installmode.ModeNative),
		Trigger:      selfupdate.TriggerManual,
		From:         s.version,
		To:           targetVersion,
		Phase:        selfupdate.PhaseStarting,
		Method:       "native · 本地安装包",
		StartedAt:    now,
		HeartbeatAt:  now,
		LocalPackage: localSpec,
		Asset: &updates.Asset{
			Name:   archiveName,
			SHA256: archiveSHA256,
			Size:   archiveSize,
		},
	}
	if err := s.selfStore.WriteCurrent(state); err != nil {
		writeError(w, http.StatusInternalServerError, CodeUpdateStart, "写入更新状态失败："+err.Error(), nil)
		return
	}
	s.applyMu.Unlock()
	locked = false

	if err := s.launchUpdate(r.Context(), &state, nil); err != nil {
		s.failUpdate(state, err)
		s.auditRequest(r, "system.update.upload", "panel", "failure", err.Error())
		writeError(w, http.StatusInternalServerError, CodeUpdateStart, "启动更新失败："+err.Error(), map[string]any{"error": err.Error()})
		return
	}
	keepUploadDir = true
	s.auditRequest(r, "system.update.upload", "panel", "success", state.From+" → "+state.To+"（"+archiveName+"）")
	writeJSON(w, http.StatusAccepted, updateApplyResponse{UpdateID: state.ID, State: &state})
}

func parseReleaseArchiveFilename(name string) (ver, arch string, err error) {
	if !strings.HasPrefix(name, selfupdate.NativeBinaryName+"_") || !strings.HasSuffix(name, ".tar.gz") {
		return "", "", fmt.Errorf("安装包文件名需为 1nas-tools_<版本>_linux_<架构>.tar.gz（收到 %q）", name)
	}
	trimmed := strings.TrimSuffix(strings.TrimPrefix(name, selfupdate.NativeBinaryName+"_"), ".tar.gz")
	idx := strings.LastIndex(trimmed, "_linux_")
	if idx <= 0 {
		return "", "", fmt.Errorf("无法从安装包文件名 %q 识别版本与架构", name)
	}
	ver = trimmed[:idx]
	arch = trimmed[idx+len("_linux_"):]
	if ver == "" || arch == "" {
		return "", "", fmt.Errorf("无法从安装包文件名 %q 识别版本与架构", name)
	}
	return ver, arch, nil
}

func saveUploadedArchive(dest string, r io.Reader, limit int64) (int64, string, error) {
	file, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640)
	if err != nil {
		return 0, "", err
	}
	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(file, hasher), io.LimitReader(r, limit+1))
	if copyErr == nil && written > limit {
		copyErr = &http.MaxBytesError{Limit: limit}
	}
	if syncErr := file.Sync(); copyErr == nil && syncErr != nil {
		copyErr = syncErr
	}
	if closeErr := file.Close(); copyErr == nil && closeErr != nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		_ = os.Remove(dest)
		return written, "", copyErr
	}
	if written <= 0 {
		_ = os.Remove(dest)
		return 0, "", errors.New("上传的安装包为空")
	}
	return written, hex.EncodeToString(hasher.Sum(nil)), nil
}

func readLimitedPart(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("文件超过大小上限（%d 字节）", limit)
	}
	if len(data) == 0 {
		return nil, errors.New("文件内容为空")
	}
	return data, nil
}

func isMaxBytesErr(err error) bool {
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr)
}
