// Package datalayout defines the fixed file and directory names inside the
// panel data directory (Data_Layout). The names are identical across versions
// and install modes; only the data directory itself is user configurable.
package datalayout

import (
	"path/filepath"
	"strings"
)

// Fixed names inside the data directory. CatalogRemote and CatalogBuiltin are
// slash-separated relative paths so they read the same in logs and JSON.
const (
	DB             = "panel.db"
	SecretKey      = "secret.key"
	CatalogRemote  = "catalog/remote"
	CatalogBuiltin = "catalog/builtin"
	Compose        = "compose"
	Tasks          = "tasks"
	Backups        = "backups"
	AppData        = "appdata"
	Updates        = "updates"
)

// DBPath returns the SQLite database path below dataDir.
func DBPath(dataDir string) string { return filepath.Join(dataDir, DB) }

// SecretKeyPath returns the instance secret key path below dataDir.
func SecretKeyPath(dataDir string) string { return filepath.Join(dataDir, SecretKey) }

// CatalogRemoteDir returns the downloaded remote catalog directory below
// dataDir.
func CatalogRemoteDir(dataDir string) string {
	return filepath.Join(dataDir, filepath.FromSlash(CatalogRemote))
}

// CatalogBuiltinDir returns the extracted built-in catalog cache directory
// below dataDir.
func CatalogBuiltinDir(dataDir string) string {
	return filepath.Join(dataDir, filepath.FromSlash(CatalogBuiltin))
}

// ComposeRoot returns the directory holding every instance Compose project.
func ComposeRoot(dataDir string) string { return filepath.Join(dataDir, Compose) }

// ComposeDir returns the Compose project directory of one instance.
func ComposeDir(dataDir, instanceID string) string {
	return filepath.Join(dataDir, Compose, instanceID)
}

// TasksDir returns the task log directory below dataDir.
func TasksDir(dataDir string) string { return filepath.Join(dataDir, Tasks) }

// BackupsDir returns the default backup directory below dataDir.
func BackupsDir(dataDir string) string { return filepath.Join(dataDir, Backups) }

// AppDataDir returns the default application data directory below dataDir.
func AppDataDir(dataDir string) string { return filepath.Join(dataDir, AppData) }

// ResolveAppDataDir returns the conventional appdata directory for dataRoot.
// When dataRoot already ends with "appdata" (for example the default
// <DataDir>/appdata written by setup), it is returned as-is instead of
// nesting appdata/appdata.
func ResolveAppDataDir(dataRoot string) string {
	trimmed := strings.TrimSpace(dataRoot)
	if trimmed == "" {
		return ""
	}
	cleaned := filepath.Clean(trimmed)
	if filepath.Base(cleaned) == AppData {
		return cleaned
	}
	return AppDataDir(cleaned)
}

// UpdatesDir returns the update state and history directory below dataDir.
func UpdatesDir(dataDir string) string { return filepath.Join(dataDir, Updates) }
