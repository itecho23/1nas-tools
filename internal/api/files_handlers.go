package api

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/itecho23/1nas-tools/internal/files"
	"github.com/itecho23/1nas-tools/internal/settings"
)

type filesRootsResponse struct {
	Roots          []settings.Root `json:"roots"`
	MaxUploadBytes int64           `json:"maxUploadBytes"`
	MaxEditBytes   int64           `json:"maxEditBytes"`
}

type fileEntryResponse struct {
	Entry files.Entry `json:"entry"`
}

type fileContentSaveResponse struct {
	Saved   bool        `json:"saved"`
	Entry   files.Entry `json:"entry"`
	Version string      `json:"version"`
}

type fileUploadItem struct {
	Entry files.Entry `json:"entry"`
}

type fileUploadResponse struct {
	Uploaded []fileUploadItem `json:"uploaded"`
}

type fileTrashResponse struct {
	Trashed bool   `json:"trashed"`
	TrashID string `json:"trashId"`
	Path    string `json:"path"`
}

type fileTrashListResponse struct {
	Entries []files.TrashEntry `json:"entries"`
}

type fileRestoreResponse struct {
	Restored bool   `json:"restored"`
	Path     string `json:"path"`
}

type fileEmptyTrashResponse struct {
	Emptied bool `json:"emptied"`
	Removed int  `json:"removed"`
}

type filePathRequest struct {
	Root string `json:"root"`
	Path string `json:"path"`
}

type fileCreateRequest struct {
	Root    string `json:"root"`
	Path    string `json:"path"`
	Content string `json:"content"`
}

type fileCompressRequest struct {
	Root      string   `json:"root"`
	Paths     []string `json:"paths"`
	Target    string   `json:"target"`
	Overwrite bool     `json:"overwrite"`
}

type fileExtractRequest struct {
	Root      string `json:"root"`
	Path      string `json:"path"`
	TargetDir string `json:"targetDir"`
	Overwrite bool   `json:"overwrite"`
}

type fileCompressResponse struct {
	Compressed bool        `json:"compressed"`
	Entry      files.Entry `json:"entry"`
	FileCount  int         `json:"fileCount"`
	TotalBytes int64       `json:"totalBytes"`
}

type fileExtractResponse struct {
	Extracted  bool   `json:"extracted"`
	TargetDir  string `json:"targetDir"`
	FileCount  int    `json:"fileCount"`
	TotalBytes int64  `json:"totalBytes"`
}

type fileRenameRequest struct {
	Root    string `json:"root"`
	Path    string `json:"path"`
	NewName string `json:"newName"`
}

type fileTransferRequest struct {
	Root      string `json:"root"`
	FromRoot  string `json:"fromRoot"`
	ToRoot    string `json:"toRoot"`
	From      string `json:"from"`
	To        string `json:"to"`
	Overwrite bool   `json:"overwrite"`
}

type fileRestoreRequest struct {
	Root    string `json:"root"`
	Path    string `json:"path"`
	TrashID string `json:"trashId"`
}

type fileEmptyTrashRequest struct {
	Root    string `json:"root"`
	Confirm bool   `json:"confirm"`
}

type fileContentUpdateRequest struct {
	Root            string `json:"root"`
	Path            string `json:"path"`
	Content         string `json:"content"`
	ExpectedVersion string `json:"expectedVersion"`
}

func (s *Server) handleFilesRoots(w http.ResponseWriter, r *http.Request) {
	roots, err := s.settingsSvc.FileRoots(r.Context())
	if err != nil {
		writeFilesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, filesRootsResponse{
		Roots:          roots,
		MaxUploadBytes: s.filesSvc.MaxUploadBytes(),
		MaxEditBytes:   s.filesSvc.MaxEditBytes(),
	})
}

func (s *Server) handleFilesList(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	result, err := s.filesSvc.List(r.Context(), query.Get("root"), query.Get("path"))
	if err != nil {
		writeFilesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleFilesStat(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	entry, err := s.filesSvc.Stat(r.Context(), query.Get("root"), query.Get("path"))
	if err != nil {
		writeFilesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func (s *Server) handleFilesDownload(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	rootID := query.Get("root")
	relative := query.Get("path")
	file, info, err := s.filesSvc.Open(r.Context(), rootID, relative)
	if err != nil {
		writeFilesError(w, err)
		return
	}
	defer file.Close()
	filename := info.Name()
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": filename})
	if disposition == "" {
		disposition = "attachment"
	}
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	if contentType := mime.TypeByExtension(filepath.Ext(filename)); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	s.auditRequest(r, "files.download", auditFileTarget(rootID, relative), "success", "")
	http.ServeContent(w, r, filename, info.ModTime(), file)
}

func (s *Server) handleFilesDownloadZip(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	rootID := query.Get("root")
	rawPaths := query["path"]
	requestedName := query.Get("name")
	plan, err := s.filesSvc.PrepareZipStream(r.Context(), rootID, rawPaths, requestedName)
	if err != nil {
		writeFilesError(w, err)
		return
	}
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": plan.Filename})
	if disposition == "" {
		disposition = "attachment"
	}
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	fileCount, totalBytes, err := plan.WriteTo(r.Context(), w)
	if err != nil {
		s.logger.Warn("stream zip download interrupted", "root", rootID, "filename", plan.Filename, "error", err)
		s.auditRequest(r, "files.download_zip", auditFileTarget(rootID, plan.Filename), "failure", err.Error())
		return
	}
	s.auditRequest(r, "files.download_zip", auditFileTarget(rootID, plan.Filename), "success", fmt.Sprintf("files=%d bytes=%d", fileCount, totalBytes))
}

func (s *Server) handleFilesContentGet(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	result, err := s.filesSvc.ReadContent(r.Context(), query.Get("root"), query.Get("path"))
	if err != nil {
		writeFilesError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleFilesContentPut(w http.ResponseWriter, r *http.Request) {
	editLimit := s.filesSvc.MaxEditBytes()
	const maxEditBodyCap int64 = 64 << 20
	bodyLimit := maxJSONBodyBytes
	if editLimit > 0 {
		if editLimit > maxEditBodyCap/3 {
			bodyLimit = maxEditBodyCap
		} else if candidate := editLimit*3 + (64 << 10); candidate > bodyLimit {
			bodyLimit = candidate
		}
	}
	var req fileContentUpdateRequest
	if err := decodeJSONWithLimit(w, r, &req, bodyLimit); err != nil {
		writeDecodeErrorWithLimit(w, err, editLimit)
		return
	}
	result, err := s.filesSvc.WriteContent(r.Context(), req.Root, req.Path, req.Content, req.ExpectedVersion)
	if err != nil {
		s.auditRequest(r, "files.edit", auditFileTarget(req.Root, req.Path), "failure", err.Error())
		writeFilesError(w, err)
		return
	}
	s.auditRequest(r, "files.edit", auditFileTarget(req.Root, result.Entry.Path), "success", fmt.Sprintf("size=%d", result.Entry.Size))
	writeJSON(w, http.StatusOK, fileContentSaveResponse{Saved: true, Entry: result.Entry, Version: result.Version})
}

func (s *Server) handleFilesUpload(w http.ResponseWriter, r *http.Request) {
	limit := s.filesSvc.MaxUploadBytes()
	r.Body = http.MaxBytesReader(w, r.Body, limit+(64<<20))
	reader, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "上传请求必须是 multipart/form-data", nil)
		return
	}
	query := r.URL.Query()
	rootID := strings.TrimSpace(query.Get("root"))
	relativeDir := strings.TrimSpace(query.Get("path"))
	overwrite := parseBool(query.Get("overwrite"))
	uploaded := make([]fileUploadItem, 0, 1)
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			writeMultipartError(w, err, limit)
			return
		}
		if part.FileName() == "" {
			value, readErr := io.ReadAll(io.LimitReader(part, 1<<20))
			part.Close()
			if readErr != nil {
				writeMultipartError(w, readErr, limit)
				return
			}
			switch part.FormName() {
			case "root":
				if rootID == "" {
					rootID = strings.TrimSpace(string(value))
				}
			case "path":
				if relativeDir == "" {
					relativeDir = strings.TrimSpace(string(value))
				}
			case "overwrite":
				overwrite = parseBool(string(value))
			}
			continue
		}
		if rootID == "" {
			part.Close()
			writeError(w, http.StatusBadRequest, CodeInvalidRequest, "缺少 root 参数", map[string]any{"field": "root"})
			return
		}
		filename := sanitizeUploadName(part.FileName())
		if filename == "" {
			part.Close()
			writeError(w, http.StatusBadRequest, CodeInvalidRequest, "上传文件名无效", nil)
			return
		}
		entry, uploadErr := s.filesSvc.Upload(r.Context(), rootID, relativeDir, filename, part, overwrite)
		part.Close()
		if uploadErr != nil {
			s.auditRequest(r, "files.upload", auditFileTarget(rootID, path.Join(relativeDir, filename)), "failure", uploadErr.Error())
			writeFilesError(w, uploadErr)
			return
		}
		uploaded = append(uploaded, fileUploadItem{Entry: *entry})
		s.auditRequest(r, "files.upload", auditFileTarget(rootID, entry.Path), "success", fmt.Sprintf("size=%d", entry.Size))
	}
	if len(uploaded) == 0 {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "请求中没有上传文件", nil)
		return
	}
	writeJSON(w, http.StatusCreated, fileUploadResponse{Uploaded: uploaded})
}

func writeMultipartError(w http.ResponseWriter, err error, limit int64) {
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		writeError(w, http.StatusRequestEntityTooLarge, CodePayloadTooLarge, "上传请求体超过限制", map[string]any{"limitBytes": limit})
		return
	}
	writeError(w, http.StatusBadRequest, CodeInvalidRequest, "读取上传数据失败", map[string]any{"reason": err.Error()})
}

func (s *Server) handleFilesMkdir(w http.ResponseWriter, r *http.Request) {
	var req filePathRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	entry, err := s.filesSvc.Mkdir(r.Context(), req.Root, req.Path)
	if err != nil {
		s.auditRequest(r, "files.mkdir", auditFileTarget(req.Root, req.Path), "failure", err.Error())
		writeFilesError(w, err)
		return
	}
	s.auditRequest(r, "files.mkdir", auditFileTarget(req.Root, entry.Path), "success", "")
	writeJSON(w, http.StatusCreated, fileEntryResponse{Entry: *entry})
}

func (s *Server) handleFilesCreate(w http.ResponseWriter, r *http.Request) {
	var req fileCreateRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	entry, err := s.filesSvc.CreateFile(r.Context(), req.Root, req.Path, req.Content)
	if err != nil {
		s.auditRequest(r, "files.create", auditFileTarget(req.Root, req.Path), "failure", err.Error())
		writeFilesError(w, err)
		return
	}
	s.auditRequest(r, "files.create", auditFileTarget(req.Root, entry.Path), "success", fmt.Sprintf("size=%d", entry.Size))
	writeJSON(w, http.StatusCreated, fileEntryResponse{Entry: *entry})
}

func (s *Server) handleFilesCompress(w http.ResponseWriter, r *http.Request) {
	var req fileCompressRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	result, err := s.filesSvc.Compress(r.Context(), req.Root, files.CompressOptions{
		Paths:     req.Paths,
		Target:    req.Target,
		Overwrite: req.Overwrite,
	})
	if err != nil {
		s.auditRequest(r, "files.compress", auditFileTarget(req.Root, req.Target), "failure", err.Error())
		writeFilesError(w, err)
		return
	}
	s.auditRequest(r, "files.compress", auditFileTarget(req.Root, result.Entry.Path), "success", fmt.Sprintf("files=%d bytes=%d", result.FileCount, result.TotalBytes))
	writeJSON(w, http.StatusCreated, fileCompressResponse{
		Compressed: true,
		Entry:      result.Entry,
		FileCount:  result.FileCount,
		TotalBytes: result.TotalBytes,
	})
}

func (s *Server) handleFilesExtract(w http.ResponseWriter, r *http.Request) {
	var req fileExtractRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	result, err := s.filesSvc.Extract(r.Context(), req.Root, files.ExtractOptions{
		Path:      req.Path,
		TargetDir: req.TargetDir,
		Overwrite: req.Overwrite,
	})
	if err != nil {
		s.auditRequest(r, "files.extract", auditFileTarget(req.Root, req.Path), "failure", err.Error())
		writeFilesError(w, err)
		return
	}
	s.auditRequest(r, "files.extract", auditFileTarget(req.Root, req.Path), "success", fmt.Sprintf("target=%s files=%d bytes=%d", result.TargetDir, result.FileCount, result.TotalBytes))
	writeJSON(w, http.StatusOK, fileExtractResponse{
		Extracted:  true,
		TargetDir:  result.TargetDir,
		FileCount:  result.FileCount,
		TotalBytes: result.TotalBytes,
	})
}

func (s *Server) handleFilesRename(w http.ResponseWriter, r *http.Request) {
	var req fileRenameRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	entry, err := s.filesSvc.Rename(r.Context(), req.Root, req.Path, req.NewName)
	if err != nil {
		s.auditRequest(r, "files.rename", auditFileTarget(req.Root, req.Path), "failure", err.Error())
		writeFilesError(w, err)
		return
	}
	s.auditRequest(r, "files.rename", auditFileTarget(req.Root, entry.Path), "success", "from="+req.Path)
	writeJSON(w, http.StatusOK, fileEntryResponse{Entry: *entry})
}

func (s *Server) handleFilesMove(w http.ResponseWriter, r *http.Request) {
	var req fileTransferRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	fromRoot, toRoot := req.fromRootID(), req.toRootID()
	entry, err := s.filesSvc.Move(r.Context(), fromRoot, req.From, toRoot, req.To, req.Overwrite)
	if err != nil {
		s.auditRequest(r, "files.move", auditFileTarget(fromRoot, req.From), "failure", err.Error())
		writeFilesError(w, err)
		return
	}
	s.auditRequest(r, "files.move", auditFileTarget(toRoot, entry.Path), "success", "from="+auditFileTarget(fromRoot, req.From))
	writeJSON(w, http.StatusOK, fileEntryResponse{Entry: *entry})
}

func (s *Server) handleFilesCopy(w http.ResponseWriter, r *http.Request) {
	var req fileTransferRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	fromRoot, toRoot := req.fromRootID(), req.toRootID()
	entry, err := s.filesSvc.Copy(r.Context(), fromRoot, req.From, toRoot, req.To, req.Overwrite)
	if err != nil {
		s.auditRequest(r, "files.copy", auditFileTarget(fromRoot, req.From), "failure", err.Error())
		writeFilesError(w, err)
		return
	}
	s.auditRequest(r, "files.copy", auditFileTarget(toRoot, entry.Path), "success", "from="+auditFileTarget(fromRoot, req.From))
	writeJSON(w, http.StatusOK, fileEntryResponse{Entry: *entry})
}

func (s *Server) handleFilesTrash(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	rootID := query.Get("root")
	relative := query.Get("path")
	result, err := s.filesSvc.Trash(r.Context(), rootID, relative)
	if err != nil {
		s.auditRequest(r, "files.delete", auditFileTarget(rootID, relative), "failure", err.Error())
		writeFilesError(w, err)
		return
	}
	s.auditRequest(r, "files.delete", auditFileTarget(rootID, relative), "success", "trashId="+result.TrashID)
	writeJSON(w, http.StatusOK, fileTrashResponse{Trashed: true, TrashID: result.TrashID, Path: result.Path})
}

func (s *Server) handleFilesTrashList(w http.ResponseWriter, r *http.Request) {
	entries, err := s.filesSvc.ListTrash(r.Context(), r.URL.Query().Get("root"))
	if err != nil {
		writeFilesError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, fileTrashListResponse{Entries: entries})
}

func (s *Server) handleFilesTrashRestore(w http.ResponseWriter, r *http.Request) {
	var req fileRestoreRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	restored, err := s.filesSvc.Restore(r.Context(), req.Root, req.Path, req.TrashID)
	if err != nil {
		s.auditRequest(r, "files.restore", auditFileTarget(req.Root, req.Path), "failure", err.Error())
		writeFilesError(w, err)
		return
	}
	s.auditRequest(r, "files.restore", auditFileTarget(req.Root, restored), "success", "trashId="+req.TrashID)
	writeJSON(w, http.StatusOK, fileRestoreResponse{Restored: true, Path: restored})
}

func (s *Server) handleFilesTrashEmpty(w http.ResponseWriter, r *http.Request) {
	var req fileEmptyTrashRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "清空回收站需要二次确认（confirm=true）", nil)
		return
	}
	removed, err := s.filesSvc.EmptyTrash(r.Context(), req.Root)
	if err != nil {
		s.auditRequest(r, "files.empty_trash", auditFileTarget(req.Root, ""), "failure", err.Error())
		writeFilesError(w, err)
		return
	}
	s.auditRequest(r, "files.empty_trash", auditFileTarget(req.Root, ""), "success", fmt.Sprintf("removed=%d", removed))
	writeJSON(w, http.StatusOK, fileEmptyTrashResponse{Emptied: true, Removed: removed})
}

func (req fileTransferRequest) fromRootID() string {
	if strings.TrimSpace(req.FromRoot) != "" {
		return strings.TrimSpace(req.FromRoot)
	}
	return strings.TrimSpace(req.Root)
}

func (req fileTransferRequest) toRootID() string {
	if strings.TrimSpace(req.ToRoot) != "" {
		return strings.TrimSpace(req.ToRoot)
	}
	return strings.TrimSpace(req.Root)
}

func auditFileTarget(rootID, relative string) string {
	if rootID == "" {
		return relative
	}
	return rootID + ":" + relative
}

func parseBool(raw string) bool {
	value, err := strconv.ParseBool(strings.TrimSpace(raw))
	return err == nil && value
}

func sanitizeUploadName(raw string) string {
	name := strings.ReplaceAll(raw, "\\", "/")
	name = path.Base(name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || name == ".trash" {
		return ""
	}
	if strings.ContainsRune(name, 0) {
		return ""
	}
	return name
}

func writeFilesError(w http.ResponseWriter, err error) {
	message := strings.TrimPrefix(err.Error(), "files: ")
	switch {
	case errors.Is(err, files.ErrRootNotFound), errors.Is(err, files.ErrRootUnavailable):
		writeError(w, http.StatusNotFound, CodeFileRootNotFound, message, nil)
	case errors.Is(err, files.ErrReadOnly):
		writeError(w, http.StatusForbidden, CodeFilesReadOnly, message, nil)
	case errors.Is(err, files.ErrPathEscape), errors.Is(err, files.ErrInvalidPath):
		writeError(w, http.StatusBadRequest, CodePathInvalid, message, nil)
	case errors.Is(err, files.ErrNotFound):
		writeError(w, http.StatusNotFound, CodeFileNotFound, message, nil)
	case errors.Is(err, files.ErrConflict):
		writeError(w, http.StatusConflict, CodeFileConflict, message, nil)
	case errors.Is(err, files.ErrTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, CodePayloadTooLarge, message, nil)
	case errors.Is(err, files.ErrUnsupported):
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, message, nil)
	default:
		writeError(w, http.StatusInternalServerError, CodeInternal, "文件操作失败", nil)
	}
}
