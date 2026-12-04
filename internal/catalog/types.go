// Package catalog loads the built-in application catalog and evaluates
// whether an application can run on a given host.
package catalog

import (
	"path/filepath"
	"sync"
	"time"
)

// Compatibility status values returned by the engine.
const (
	CompatibilityCompatible   = "compatible"
	CompatibilityWarnings     = "compatible_with_warnings"
	CompatibilityIncompatible = "incompatible"
)

// Check status values.
const (
	CheckPass = "pass"
	CheckWarn = "warn"
	CheckFail = "fail"
	CheckSkip = "skip"
)

// DefaultVersion is the built-in catalog version used when index.yaml does not
// declare one.
const DefaultVersion = "2026.12.0"

// Application origin values. Source tells the UI (and the deployment pipeline)
// where an application package lives and who may modify it.
const (
	// SourceBuiltin marks a package shipped read-only inside catalog/apps (the
	// only source of app store entries).
	SourceBuiltin = "builtin"
	// SourceCustom marks an instance deployed from a user defined Docker app
	// (store → 新增自定义应用 → 直接部署到系统). Such packages are never
	// stored in the catalog; the value is used for instance metadata and the
	// generated compose template origin.
	SourceCustom = "custom"
)

// CacheControlHeader is the HTTP cache policy for application icons.
const CacheControlHeader = "public, max-age=300, must-revalidate"

// CategoryChineseName returns the Chinese display name of a category.
func CategoryChineseName(category string) string {
	if name, ok := categoryChineseNames[category]; ok {
		return name
	}
	return category
}

var categoryChineseNames = map[string]string{
	"downloads":    "下载",
	"media":        "影音",
	"network":      "网络",
	"security":     "安全",
	"monitoring":   "监控",
	"automation":   "自动化",
	"home":         "家庭",
	"storage":      "存储",
	"productivity": "效率",
	"tools":        "工具",
}

// Categories returns every category accepted by the loader, in display order.
func Categories() []string {
	return []string{"media", "downloads", "network", "storage", "productivity", "monitoring", "automation", "home", "security", "tools"}
}

// Signature status values.
const (
	// SignatureBuiltin marks the catalog shipped inside the panel image. It is
	// trusted because it is part of the panel release, not because of a
	// signature, and the API says so.
	SignatureBuiltin = "builtin"
	// SignatureVerified marks a remote catalog whose index.json signature was
	// verified with a public key compiled into the panel.
	SignatureVerified = "signed"
)

// SignatureStatus reports where the loaded catalog came from and whether a
// signature was verified for it.
type SignatureStatus struct {
	Status    string `yaml:"status" json:"status"`
	Verified  bool   `yaml:"verified" json:"verified"`
	KeyID     string `yaml:"key_id" json:"keyId,omitempty"`
	Algorithm string `yaml:"algorithm" json:"algorithm,omitempty"`
	SignedAt  string `yaml:"signed_at" json:"signedAt,omitempty"`
	Message   string `yaml:"message" json:"message,omitempty"`
}

// Requires declares the host capabilities an application needs.
type Requires struct {
	DockerAPI string   `yaml:"docker_api" json:"dockerApi,omitempty"`
	Mounts    []string `yaml:"mounts" json:"mounts,omitempty"`
	Platforms []string `yaml:"platforms" json:"platforms,omitempty"`
	Devices   []string `yaml:"devices" json:"devices,omitempty"`
}

// Port describes one exposed application port.
type Port struct {
	Container int    `yaml:"container" json:"container"`
	Prefer    int    `yaml:"prefer" json:"prefer"`
	Protocol  string `yaml:"protocol" json:"protocol"`
	Bind      string `yaml:"bind" json:"bind"`
	Show      bool   `yaml:"show" json:"show"`
	Fixed     bool   `yaml:"fixed" json:"fixed,omitempty"`
}

// Mount describes one bind mount or named volume required by an application.
type Mount struct {
	Target        string `yaml:"target" json:"target"`
	Type          string `yaml:"type" json:"type"`
	Default       string `yaml:"default" json:"default,omitempty"`
	Mode          string `yaml:"mode" json:"mode"`
	Required      bool   `yaml:"required" json:"required"`
	Create        bool   `yaml:"create" json:"create,omitempty"`
	HardlinkGroup string `yaml:"hardlink_group" json:"hardlinkGroup,omitempty"`
}

// EnvVar describes one configurable environment variable.
type EnvVar struct {
	Type        string `yaml:"type" json:"type"`
	Default     any    `yaml:"default" json:"default,omitempty"`
	Required    bool   `yaml:"required" json:"required,omitempty"`
	Secret      bool   `yaml:"secret" json:"secret,omitempty"`
	Generator   string `yaml:"generator" json:"generator,omitempty"`
	Description string `yaml:"description" json:"description,omitempty"`
}

// Risk declares an elevated privilege or host capability the user must confirm
// before deployment.
type Risk struct {
	ID      string `yaml:"id" json:"id"`
	Level   string `yaml:"level" json:"level"`
	Message string `yaml:"message" json:"message"`
}

// Health describes the post-deploy health probe.
type Health struct {
	Type    string `yaml:"type" json:"type"`
	Port    string `yaml:"port" json:"port,omitempty"`
	Path    string `yaml:"path" json:"path,omitempty"`
	Timeout string `yaml:"timeout" json:"timeout,omitempty"`
}

// Backup declares which mount roles are included in configuration backups.
type Backup struct {
	Paths []string `yaml:"paths" json:"paths"`
}

// App is one application package loaded from app.yaml. Every App in a Catalog
// is a built-in package shipped read-only inside catalog/apps; custom Docker
// applications are deployed as instances instead of being added to the store.
type App struct {
	ID          string            `yaml:"id" json:"id"`
	Name        string            `yaml:"name" json:"name"`
	Version     string            `yaml:"version" json:"version"`
	Category    string            `yaml:"category" json:"category"`
	Description string            `yaml:"description" json:"description"`
	Tags        []string          `yaml:"tags" json:"tags"`
	Source      string            `yaml:"source" json:"source,omitempty"`
	License     string            `yaml:"license" json:"license,omitempty"`
	Icon        string            `yaml:"icon" json:"icon"`
	Arch        []string          `yaml:"arch" json:"arch"`
	MinMemoryMB int               `yaml:"min_memory_mb" json:"minMemoryMb"`
	Requires    Requires          `yaml:"requires" json:"requires"`
	Ports       map[string]Port   `yaml:"ports" json:"ports"`
	Mounts      map[string]Mount  `yaml:"mounts" json:"mounts"`
	Env         map[string]EnvVar `yaml:"env" json:"env"`
	Risks       []Risk            `yaml:"risks" json:"risks"`
	Health      Health            `yaml:"health" json:"health"`
	Backup      Backup            `yaml:"backup" json:"backup"`
	Compose     string            `yaml:"compose" json:"compose"`

	// Origin is always "builtin" for catalog packages. It is kept in the JSON
	// contract so clients can distinguish catalog apps from deployed custom
	// instances at a glance; it is never read from app.yaml (yaml:"-").
	Origin string `yaml:"-" json:"origin"`
}

// IsCustom reports whether the application package is a user defined package.
// Catalog packages are always built-in; the helper exists for the deployment
// pipeline, which may render a generated custom package that is never stored.
func (a App) IsCustom() bool { return a.Origin == SourceCustom }

// Catalog is the validated, read-only set of built-in application packages.
type Catalog struct {
	Version   string
	Signature SignatureStatus
	LoadedAt  time.Time
	// Dir is the built-in catalog directory (read-only).
	Dir string
	// SearchPaths records the candidate directories that were probed, so the
	// API can explain a missing catalog instead of silently serving an empty
	// store. It is filled by the panel when it resolves the catalog location.
	SearchPaths []string
	// LoadError is set when the catalog could not be loaded and the panel fell
	// back to an empty catalog; it is surfaced by GET /api/v1/catalog/apps.
	LoadError string
	Apps      []App

	byID map[string]int
	mu   sync.RWMutex
}

// BuiltinSignature returns the status of the catalog shipped with the panel.
func BuiltinSignature() SignatureStatus {
	return SignatureStatus{
		Status:   SignatureBuiltin,
		Verified: false,
		Message:  "随面板版本发布的内置目录。",
	}
}

// VerifiedSignature returns the status of a remote catalog verified with keyID.
func VerifiedSignature(keyID, signedAt string) SignatureStatus {
	return SignatureStatus{
		Status:    SignatureVerified,
		Verified:  true,
		KeyID:     keyID,
		Algorithm: "Ed25519",
		SignedAt:  signedAt,
		Message:   "远程目录，已用面板内置公钥校验签名。",
	}
}

// WithDiagnostics attaches the probe list and load error used by the API to
// explain an empty catalog. It returns the same catalog for chaining.
func (c *Catalog) WithDiagnostics(searchPaths []string, loadError string) *Catalog {
	if c == nil {
		return c
	}
	c.SearchPaths = append([]string(nil), searchPaths...)
	c.LoadError = loadError
	return c
}

// Empty returns an empty but usable catalog. It lets the panel start even when
// the on-disk catalog directory is missing.
func Empty() *Catalog {
	return &Catalog{
		Version:   DefaultVersion,
		Signature: BuiltinSignature(),
		LoadedAt:  time.Now().UTC(),
		Apps:      []App{},
		byID:      map[string]int{},
	}
}

// List returns a copy of all applications sorted by id.
func (c *Catalog) List() []App {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]App, len(c.Apps))
	copy(out, c.Apps)
	return out
}

// App looks up one application by id.
func (c *Catalog) App(id string) (App, bool) {
	if c == nil {
		return App{}, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	index, ok := c.byID[id]
	if !ok {
		return App{}, false
	}
	return c.Apps[index], true
}

// Count returns the number of applications in the catalog.
func (c *Catalog) Count() int {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.Apps)
}

// AppDir returns the on-disk package directory of a built-in application.
// Unknown ids resolve to "".
func (c *Catalog) AppDir(id string) string {
	if c == nil {
		return ""
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	index, ok := c.byID[id]
	if !ok {
		return ""
	}
	if c.Dir == "" {
		return ""
	}
	return filepath.Join(c.Dir, "apps", c.Apps[index].ID)
}

// reindexLocked rebuilds the id index. Callers must hold c.mu.
func (c *Catalog) reindexLocked() {
	c.byID = make(map[string]int, len(c.Apps))
	for i := range c.Apps {
		c.byID[c.Apps[i].ID] = i
	}
}
