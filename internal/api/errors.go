package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// Error codes returned in the JSON envelope.
const (
	CodeInvalidRequest      = "E_INVALID_REQUEST"
	CodeUnauthorized        = "E_UNAUTHORIZED"
	CodeForbidden           = "E_FORBIDDEN"
	CodeCSRFRequired        = "E_CSRF_REQUIRED"
	CodeCSRFInvalid         = "E_CSRF_INVALID"
	CodeAlreadyInitialized  = "E_ALREADY_INITIALIZED"
	CodeWeakPassword        = "E_WEAK_PASSWORD"
	CodePortUnavailable     = "E_PORT_UNAVAILABLE"
	CodeInvalidUsername     = "E_INVALID_USERNAME"
	CodeInvalidCredentials  = "E_INVALID_CREDENTIALS"
	CodeRateLimited         = "E_RATE_LIMITED"
	CodeInvalidDataRoot     = "E_INVALID_DATA_ROOT"
	CodeDataRootNotWritable = "E_DATA_ROOT_NOT_WRITABLE"
	CodeNotFound            = "E_NOT_FOUND"
	CodePayloadTooLarge     = "E_PAYLOAD_TOO_LARGE"
	CodeInternal            = "E_INTERNAL"

	CodeAppNotFound        = "E_APP_NOT_FOUND"
	CodeAppInvalid         = "E_APP_INVALID"
	CodeCatalogUnavailable = "E_CATALOG_UNAVAILABLE"
	CodeCatalogNotFound    = "E_CATALOG_NOT_FOUND"
	CodeInstanceInUse      = "E_INSTANCE_IN_USE"
	CodeAppIncompatible    = "E_APP_INCOMPATIBLE"
	CodeDeploymentInvalid  = "E_DEPLOYMENT_INVALID"
	CodeInstanceNotFound   = "E_INSTANCE_NOT_FOUND"
	CodeInstanceConflict   = "E_INSTANCE_NAME_CONFLICT"
	CodeTaskNotFound       = "E_TASK_NOT_FOUND"
	CodeTaskStateConflict  = "E_TASK_STATE_CONFLICT"
	CodePortConflict       = "E_PORT_CONFLICT"
	CodePathInvalid        = "E_PATH_INVALID"
	CodeHostUnavailable    = "E_HOST_UNAVAILABLE"
	CodeComposeUnavailable = "E_COMPOSE_UNAVAILABLE"
	CodeBackupNotFound     = "E_BACKUP_NOT_FOUND"
	CodeBackupCorrupted    = "E_BACKUP_CORRUPTED"

	CodeFileRootNotFound = "E_FILE_ROOT_NOT_FOUND"
	CodeFilesReadOnly    = "E_FILES_READ_ONLY"
	CodeFileNotFound     = "E_FILE_NOT_FOUND"
	CodeFileConflict     = "E_FILE_CONFLICT"

	// In-app panel updates (Requirement 12).
	CodeUpdateVersionMismatch = "E_UPDATE_VERSION_MISMATCH"
	CodeUpdateInProgress      = "E_UPDATE_IN_PROGRESS"
	CodeUpdateUnavailable     = "E_UPDATE_UNAVAILABLE"
	CodeUpdateStart           = "E_UPDATE_START"
)

// ErrorBody is the payload of an API error.
type ErrorBody struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
	TaskID  string         `json:"taskId,omitempty"`
	Docs    string         `json:"docs,omitempty"`
}

type errorEnvelope struct {
	Error ErrorBody `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if value != nil {
		_ = json.NewEncoder(w).Encode(value)
	}
}

func writeError(w http.ResponseWriter, status int, code, message string, details map[string]any) {
	writeJSON(w, status, errorEnvelope{Error: ErrorBody{Code: code, Message: message, Details: details}})
}

// maxJSONBodyBytes is the hard limit for JSON request bodies (1 MiB).
const maxJSONBodyBytes int64 = 1 << 20

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	return decodeJSONWithLimit(w, r, dst, maxJSONBodyBytes)
}

func decodeJSONWithLimit(w http.ResponseWriter, r *http.Request, dst any, limit int64) error {
	if limit <= 0 {
		limit = maxJSONBodyBytes
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("请求体只能包含一个 JSON 对象")
	}
	return nil
}

// writeDecodeError maps JSON decode failures to the shared error envelope.
// Oversized bodies get 413/E_PAYLOAD_TOO_LARGE; everything else is a 400.
func writeDecodeError(w http.ResponseWriter, err error) {
	writeDecodeErrorWithLimit(w, err, maxJSONBodyBytes)
}

func writeDecodeErrorWithLimit(w http.ResponseWriter, err error, limit int64) {
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		if limit <= 0 {
			limit = maxJSONBodyBytes
		}
		message := "请求体超过大小限制"
		if limit == maxJSONBodyBytes {
			message = "请求体超过 1MB 限制"
		}
		writeError(w, http.StatusRequestEntityTooLarge, CodePayloadTooLarge, message, map[string]any{"limitBytes": limit})
		return
	}
	writeError(w, http.StatusBadRequest, CodeInvalidRequest, "请求体不是合法的 JSON", nil)
}
