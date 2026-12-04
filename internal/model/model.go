// Package model contains the persistent domain types shared by the panel
// packages.
package model

import "time"

// User is a panel administrator.
type User struct {
	ID           int64     `json:"id"`
	Username     string    `json:"username"`
	PasswordHash string    `json:"-"`
	CreatedAt    time.Time `json:"createdAt"`
}

// Session is a server side login session. ID is the SHA-256 of the cookie
// token; the raw token is never persisted.
type Session struct {
	ID        string    `json:"-"`
	UserID    int64     `json:"userId"`
	CSRF      string    `json:"csrfToken"`
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt"`
	IP        string    `json:"ip,omitempty"`
	UserAgent string    `json:"userAgent,omitempty"`
}

// AuditEvent records a security relevant action.
type AuditEvent struct {
	ID     int64     `json:"id"`
	TS     time.Time `json:"ts"`
	UserID *int64    `json:"userId,omitempty"`
	IP     string    `json:"ip"`
	Action string    `json:"action"`
	Target string    `json:"target,omitempty"`
	Result string    `json:"result"`
	Detail string    `json:"detail,omitempty"`
}

// HostSnapshot stores one probe of the host capabilities.
type HostSnapshot struct {
	ID               int64     `json:"id"`
	CapabilitiesJSON string    `json:"-"`
	CreatedAt        time.Time `json:"createdAt"`
}

// Instance status values.
const (
	InstanceStatusPending     = "pending"
	InstanceStatusDeploying   = "deploying"
	InstanceStatusRunning     = "running"
	InstanceStatusStopped     = "stopped"
	InstanceStatusFailed      = "failed"
	InstanceStatusUninstalled = "uninstalled"
)

// Instance is one deployed application instance. DesiredJSON keeps the last
// rendered deployment plan so drift detection can compare it with the live
// container.
type Instance struct {
	ID              string    "json:\"id\""
	AppID           string    "json:\"appId\""
	TemplateVersion string    "json:\"templateVersion\""
	Name            string    "json:\"name\""
	SuiteID         string    "json:\"suiteId,omitempty\""
	Status          string    "json:\"status\""
	DesiredJSON     string    "json:\"-\""
	ComposeDir      string    "json:\"composeDir,omitempty\""
	CreatedAt       time.Time "json:\"createdAt\""
}

// InstancePort is one host-to-container port mapping owned by an instance.
type InstancePort struct {
	InstanceID    string "json:\"instanceId\""
	Name          string "json:\"name\""
	HostPort      int    "json:\"hostPort\""
	ContainerPort int    "json:\"containerPort\""
	Protocol      string "json:\"protocol\""
	BindIP        string "json:\"bindIp,omitempty\""
}

// InstanceMount is one bind mount or named volume owned by an instance.
type InstanceMount struct {
	InstanceID    string "json:\"instanceId\""
	Role          string "json:\"role\""
	HostPath      string "json:\"hostPath,omitempty\""
	Target        string "json:\"target\""
	Mode          string "json:\"mode\""
	HardlinkGroup string "json:\"hardlinkGroup,omitempty\""
}

// Secret is one encrypted instance secret. ValueEnc is never returned by the
// API after creation.
type Secret struct {
	ID         int64     "json:\"id\""
	InstanceID string    "json:\"instanceId\""
	Key        string    "json:\"key\""
	ValueEnc   string    "json:\"-\""
	CreatedAt  time.Time "json:\"createdAt\""
}

// PortMapping is one resolved port in a deployment plan.
type PortMapping struct {
	Name          string "json:\"name\""
	HostPort      int    "json:\"hostPort\""
	ContainerPort int    "json:\"containerPort\""
	Protocol      string "json:\"protocol\""
	BindIP        string "json:\"bindIp,omitempty\""
	URL           string "json:\"url,omitempty\""
}

// MountMapping is one resolved mount in a deployment plan.
type MountMapping struct {
	Name     string "json:\"name\""
	Type     string "json:\"type\""
	HostPath string "json:\"hostPath,omitempty\""
	Target   string "json:\"target\""
	Mode     string "json:\"mode\""
}

// Task status values. A task is persisted before it runs and survives a panel
// restart: tasks that were running when the process stopped become
// TaskStatusInterrupted.
const (
	TaskStatusQueued      = "queued"
	TaskStatusRunning     = "running"
	TaskStatusSucceeded   = "succeeded"
	TaskStatusFailed      = "failed"
	TaskStatusCanceled    = "canceled"
	TaskStatusInterrupted = "interrupted"
)

// Task step states.
const (
	TaskStepPending     = "pending"
	TaskStepRunning     = "running"
	TaskStepSucceeded   = "succeeded"
	TaskStepFailed      = "failed"
	TaskStepSkipped     = "skipped"
	TaskStepCanceled    = "canceled"
	TaskStepInterrupted = "interrupted"
)

// Task types created by the panel.
const (
	TaskTypeDeploy               = "deploy"
	TaskTypeInstanceAction       = "instance_action"
	TaskTypeInstanceConfigUpdate = "instance_config_update"
	TaskTypeInstanceUpdate       = "instance_update"
	TaskTypeInstanceBackup       = "instance_backup"
	TaskTypeInstanceRestore      = "instance_restore"
)

// Task is one asynchronous operation (deployment, instance action, ...).
type Task struct {
	ID             string     "json:\"id\""
	Type           string     "json:\"type\""
	TargetType     string     "json:\"targetType,omitempty\""
	TargetID       string     "json:\"targetId,omitempty\""
	Status         string     "json:\"status\""
	Step           string     "json:\"step,omitempty\""
	Progress       int        "json:\"progress\""
	ErrorCode      string     "json:\"errorCode,omitempty\""
	ErrorMessage   string     "json:\"errorMessage,omitempty\""
	PayloadJSON    string     "json:\"-\""
	IdempotencyKey string     "json:\"-\""
	CreatedAt      time.Time  "json:\"createdAt\""
	StartedAt      *time.Time "json:\"startedAt,omitempty\""
	FinishedAt     *time.Time "json:\"finishedAt,omitempty\""
	Steps          []TaskStep "json:\"steps,omitempty\""
}

// TaskStep is one named phase of a task.
type TaskStep struct {
	Step       string     "json:\"step\""
	State      string     "json:\"state\""
	StartedAt  *time.Time "json:\"startedAt,omitempty\""
	FinishedAt *time.Time "json:\"finishedAt,omitempty\""
	Detail     string     "json:\"detail,omitempty\""
}

// TaskLog is one redacted log line of a task.
type TaskLog struct {
	Seq    int64     "json:\"seq\""
	TS     time.Time "json:\"ts\""
	Level  string    "json:\"level\""
	Line   string    "json:\"line\""
	TaskID string    "json:\"-\""
}
