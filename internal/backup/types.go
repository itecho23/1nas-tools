// Package backup archives an instance before risky operations (app updates)
// and restores it on failure. An archive holds the compose project directory
// and the mount roles listed in app.yaml backup.paths, plus a manifest with
// the sha256 of every file and of the archive itself.
//
// Layout: <root>/<instance-id>/<backup-id>/{data.tar.gz,manifest.json}
package backup

import (
	"errors"
	"regexp"
	"time"
)

// Source is one directory included in a backup.
type Source struct {
	// Name is "compose" for the project directory or "mount:<role>".
	Name string `json:"name"`
	// HostPath is the logical host path shown to users.
	HostPath string `json:"hostPath,omitempty"`
	// Path is the panel-visible path used for IO (never persisted).
	Path string `json:"-"`
}

// FileEntry records one archived regular file.
type FileEntry struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Manifest describes one backup.
type Manifest struct {
	Schema        int         `json:"schema"`
	ID            string      `json:"id"`
	InstanceID    string      `json:"instanceId"`
	AppID         string      `json:"appId"`
	AppVersion    string      `json:"appVersion"`
	Reason        string      `json:"reason"`
	CreatedAt     time.Time   `json:"createdAt"`
	Sources       []Source    `json:"sources"`
	Files         []FileEntry `json:"files"`
	ArchiveSize   int64       `json:"archiveSize"`
	ArchiveSHA256 string      `json:"archiveSha256"`
}

// CreateParams describes what to back up.
type CreateParams struct {
	InstanceID string
	AppID      string
	AppVersion string
	Reason     string
	Sources    []Source
}

// Errors returned by the service.
var (
	ErrNotFound  = errors.New("备份不存在")
	ErrCorrupted = errors.New("备份已损坏，拒绝恢复")
)

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

const (
	schema       = 1
	archiveName  = "data.tar.gz"
	manifestName = "manifest.json"
)
