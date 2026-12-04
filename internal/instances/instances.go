// Package instances persists deployed application instances, their port
// mappings, mounts and encrypted secrets.
package instances

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/itecho23/1nas-tools/internal/model"
)

const timeLayout = time.RFC3339Nano

var (
	// ErrNotFound is returned when an instance does not exist.
	ErrNotFound = errors.New("instances: 实例不存在")
	// ErrNameConflict is returned when the instance name is already taken.
	ErrNameConflict = errors.New("instances: 实例名称已存在")
)

// Options configures the instance repository.
type Options struct {
	Now       func() time.Time
	SecretKey []byte
}

// Service is the instance repository.
type Service struct {
	db     *sql.DB
	now    func() time.Time
	cipher *Cipher
}

// Detail is one instance with its ports, mounts and secret key names. Secret
// values are never returned.
type Detail struct {
	model.Instance
	Ports      []model.InstancePort  `json:"ports,omitempty"`
	Mounts     []model.InstanceMount `json:"mounts,omitempty"`
	SecretKeys []string              `json:"secretKeys,omitempty"`
}

// CreateParams describes a successfully deployed instance.
type CreateParams struct {
	ID              string
	AppID           string
	TemplateVersion string
	Name            string
	SuiteID         string
	Status          string
	DesiredJSON     string
	ComposeDir      string
	Ports           []model.InstancePort
	Mounts          []model.InstanceMount
	Secrets         map[string]string
}

// UpdateParams describes the runtime configuration replaced by
// UpdateRuntimeConfig. Secrets holds only the variables whose value changes.
type UpdateParams struct {
	Ports       []model.InstancePort
	Mounts      []model.InstanceMount
	Secrets     map[string]string
	DesiredJSON string
	// TemplateVersion replaces the recorded package version when non-empty
	// (app updates).
	TemplateVersion string
}

// New creates the instance repository.
func New(db *sql.DB, opts Options) (*Service, error) {
	if db == nil {
		return nil, errors.New("instances: 需要 database 句柄")
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	secretCipher, err := NewCipher(opts.SecretKey)
	if err != nil {
		return nil, err
	}
	return &Service{db: db, now: now, cipher: secretCipher}, nil
}

// Create writes the instance, its ports, mounts and encrypted secrets in one
// transaction. Only successful deployments call Create.
func (s *Service) Create(ctx context.Context, params CreateParams) (*Detail, error) {
	params.ID = strings.TrimSpace(params.ID)
	params.Name = strings.TrimSpace(params.Name)
	if params.ID == "" || params.Name == "" {
		return nil, errors.New("instances: 实例 ID 和名称不能为空")
	}
	status := params.Status
	if status == "" {
		status = model.InstanceStatusRunning
	}
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("instances: 开始事务失败: %w", err)
	}
	_, err = tx.ExecContext(ctx,
		"INSERT INTO instances (id, app_id, template_version, name, suite_id, status, desired_json, compose_dir, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		params.ID, params.AppID, params.TemplateVersion, params.Name, params.SuiteID, status, params.DesiredJSON, params.ComposeDir, now.Format(timeLayout), now.Format(timeLayout))
	if err != nil {
		_ = tx.Rollback()
		if isUniqueConstraint(err) {
			return nil, ErrNameConflict
		}
		return nil, fmt.Errorf("instances: 创建实例失败: %w", err)
	}
	for _, port := range params.Ports {
		protocol := strings.ToLower(strings.TrimSpace(port.Protocol))
		if protocol == "" {
			protocol = "tcp"
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO instance_ports (instance_id, name, host_port, container_port, protocol, bind_ip) VALUES (?, ?, ?, ?, ?, ?)",
			params.ID, port.Name, port.HostPort, port.ContainerPort, protocol, port.BindIP); err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("instances: 写入实例端口失败: %w", err)
		}
	}
	for _, mount := range params.Mounts {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO instance_mounts (instance_id, role, host_path, target, mode, hardlink_group) VALUES (?, ?, ?, ?, ?, ?)",
			params.ID, mount.Role, mount.HostPath, mount.Target, mount.Mode, mount.HardlinkGroup); err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("instances: 写入实例挂载失败: %w", err)
		}
	}
	for key, value := range params.Secrets {
		encrypted, err := s.cipher.Encrypt(value)
		if err != nil {
			_ = tx.Rollback()
			return nil, err
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO secrets (instance_id, key, value_enc, created_at) VALUES (?, ?, ?, ?)",
			params.ID, key, encrypted, now.Format(timeLayout)); err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("instances: 写入实例密钥失败: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("instances: 提交实例失败: %w", err)
	}
	return s.Get(ctx, params.ID)
}

func isUniqueConstraint(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "unique constraint") || strings.Contains(message, "constraint failed")
}

// Get loads one instance with related rows.
func (s *Service) Get(ctx context.Context, id string) (*Detail, error) {
	row := s.db.QueryRowContext(ctx,
		"SELECT id, app_id, template_version, name, suite_id, status, desired_json, compose_dir, created_at FROM instances WHERE id = ?", id)
	detail, err := scanInstance(row)
	if err != nil {
		return nil, err
	}
	if detail.Ports, err = s.ports(ctx, id); err != nil {
		return nil, err
	}
	if detail.Mounts, err = s.mounts(ctx, id); err != nil {
		return nil, err
	}
	if detail.SecretKeys, err = s.secretKeys(ctx, id); err != nil {
		return nil, err
	}
	return detail, nil
}

func scanInstance(row interface{ Scan(dest ...any) error }) (*Detail, error) {
	var detail Detail
	var created string
	err := row.Scan(&detail.ID, &detail.AppID, &detail.TemplateVersion, &detail.Name, &detail.SuiteID,
		&detail.Status, &detail.DesiredJSON, &detail.ComposeDir, &created)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("instances: 读取实例失败: %w", err)
	}
	detail.CreatedAt = parseTime(created)
	return &detail, nil
}

func (s *Service) ports(ctx context.Context, id string) ([]model.InstancePort, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT instance_id, name, host_port, container_port, protocol, bind_ip FROM instance_ports WHERE instance_id = ? ORDER BY name ASC", id)
	if err != nil {
		return nil, fmt.Errorf("instances: 读取实例端口失败: %w", err)
	}
	defer rows.Close()
	ports := make([]model.InstancePort, 0, 4)
	for rows.Next() {
		var port model.InstancePort
		if err := rows.Scan(&port.InstanceID, &port.Name, &port.HostPort, &port.ContainerPort, &port.Protocol, &port.BindIP); err != nil {
			return nil, fmt.Errorf("instances: 扫描实例端口失败: %w", err)
		}
		ports = append(ports, port)
	}
	return ports, rows.Err()
}

func (s *Service) mounts(ctx context.Context, id string) ([]model.InstanceMount, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT instance_id, role, host_path, target, mode, hardlink_group FROM instance_mounts WHERE instance_id = ? ORDER BY role ASC", id)
	if err != nil {
		return nil, fmt.Errorf("instances: 读取实例挂载失败: %w", err)
	}
	defer rows.Close()
	mounts := make([]model.InstanceMount, 0, 4)
	for rows.Next() {
		var mount model.InstanceMount
		if err := rows.Scan(&mount.InstanceID, &mount.Role, &mount.HostPath, &mount.Target, &mount.Mode, &mount.HardlinkGroup); err != nil {
			return nil, fmt.Errorf("instances: 扫描实例挂载失败: %w", err)
		}
		mounts = append(mounts, mount)
	}
	return mounts, rows.Err()
}

func (s *Service) secretKeys(ctx context.Context, id string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT key FROM secrets WHERE instance_id = ? ORDER BY key ASC", id)
	if err != nil {
		return nil, fmt.Errorf("instances: 读取实例密钥失败: %w", err)
	}
	defer rows.Close()
	keys := make([]string, 0, 2)
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, fmt.Errorf("instances: 扫描实例密钥失败: %w", err)
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

// Secrets decrypts the stored secrets of an instance. Values are only used by
// the deployment pipeline (rendering compose files); they are never returned
// by the API.
func (s *Service) Secrets(ctx context.Context, id string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT key, value_enc FROM secrets WHERE instance_id = ? ORDER BY key ASC", id)
	if err != nil {
		return nil, fmt.Errorf("instances: 读取实例密钥失败: %w", err)
	}
	defer rows.Close()
	secrets := map[string]string{}
	for rows.Next() {
		var key, encrypted string
		if err := rows.Scan(&key, &encrypted); err != nil {
			return nil, fmt.Errorf("instances: 扫描实例密钥失败: %w", err)
		}
		value, err := s.cipher.Decrypt(encrypted)
		if err != nil {
			return nil, fmt.Errorf("instances: 解密实例密钥 %s 失败: %w", key, err)
		}
		secrets[key] = value
	}
	return secrets, rows.Err()
}

// UpdateRuntimeConfig replaces the ports, mounts and secrets of an existing
// instance in one transaction. Secrets that are already stored keep their
// ciphertext unless a new plaintext is supplied.
func (s *Service) UpdateRuntimeConfig(ctx context.Context, id string, params UpdateParams) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("instances: 实例 ID 不能为空")
	}
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("instances: 开始事务失败: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "UPDATE instances SET updated_at = ? WHERE id = ?", now.Format(timeLayout), id); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("instances: 更新实例失败: %w", err)
	}
	if version := strings.TrimSpace(params.TemplateVersion); version != "" {
		if _, err := tx.ExecContext(ctx, "UPDATE instances SET template_version = ? WHERE id = ?", version, id); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("instances: 更新模板版本失败: %w", err)
		}
	}
	for _, query := range []string{
		"DELETE FROM instance_ports WHERE instance_id = ?",
		"DELETE FROM instance_mounts WHERE instance_id = ?",
	} {
		if _, err := tx.ExecContext(ctx, query, id); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("instances: 清理实例端口/挂载失败: %w", err)
		}
	}
	for _, port := range params.Ports {
		protocol := strings.ToLower(strings.TrimSpace(port.Protocol))
		if protocol == "" {
			protocol = "tcp"
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO instance_ports (instance_id, name, host_port, container_port, protocol, bind_ip) VALUES (?, ?, ?, ?, ?, ?)",
			id, port.Name, port.HostPort, port.ContainerPort, protocol, port.BindIP); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("instances: 写入实例端口失败: %w", err)
		}
	}
	for _, mount := range params.Mounts {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO instance_mounts (instance_id, role, host_path, target, mode, hardlink_group) VALUES (?, ?, ?, ?, ?, ?)",
			id, mount.Role, mount.HostPath, mount.Target, mount.Mode, mount.HardlinkGroup); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("instances: 写入实例挂载失败: %w", err)
		}
	}
	for key, value := range params.Secrets {
		encrypted, err := s.cipher.Encrypt(value)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO secrets (instance_id, key, value_enc, created_at) VALUES (?, ?, ?, ?) ON CONFLICT(instance_id, key) DO UPDATE SET value_enc = excluded.value_enc, created_at = excluded.created_at",
			id, key, encrypted, now.Format(timeLayout)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("instances: 更新实例密钥失败: %w", err)
		}
	}
	if params.DesiredJSON != "" {
		if _, err := tx.ExecContext(ctx, "UPDATE instances SET desired_json = ? WHERE id = ?", params.DesiredJSON, id); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("instances: 更新实例期望状态失败: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("instances: 提交实例更新失败: %w", err)
	}
	return nil
}

// List returns all instances in creation order.
func (s *Service) List(ctx context.Context) ([]Detail, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT id, app_id, template_version, name, suite_id, status, desired_json, compose_dir, created_at FROM instances ORDER BY seq ASC")
	if err != nil {
		return nil, fmt.Errorf("instances: 查询实例失败: %w", err)
	}
	defer rows.Close()
	details := make([]Detail, 0, 8)
	for rows.Next() {
		detail, err := scanInstance(rows)
		if err != nil {
			return nil, err
		}
		details = append(details, *detail)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	for i := range details {
		id := details[i].ID
		if details[i].Ports, err = s.ports(ctx, id); err != nil {
			return nil, err
		}
		if details[i].Mounts, err = s.mounts(ctx, id); err != nil {
			return nil, err
		}
	}
	return details, nil
}

// ExistsByName reports whether an instance name is already used.
func (s *Service) ExistsByName(ctx context.Context, name string) (bool, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(1) FROM instances WHERE name = ?", strings.TrimSpace(name)).Scan(&count); err != nil {
		return false, fmt.Errorf("instances: 查询实例名称失败: %w", err)
	}
	return count > 0, nil
}

// UpdateStatus changes the lifecycle status of an instance.
func (s *Service) UpdateStatus(ctx context.Context, id, status string) error {
	result, err := s.db.ExecContext(ctx, "UPDATE instances SET status = ?, updated_at = ? WHERE id = ?",
		status, s.now().UTC().Format(timeLayout), id)
	if err != nil {
		return fmt.Errorf("instances: 更新实例状态失败: %w", err)
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// ListPorts returns the host port bindings of every active instance. It feeds
// the port allocator so a queued deployment cannot claim a port twice.
func (s *Service) ListPorts(ctx context.Context) ([]model.InstancePort, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT instance_id, name, host_port, container_port, protocol, bind_ip FROM instance_ports ORDER BY host_port ASC")
	if err != nil {
		return nil, fmt.Errorf("instances: 查询实例端口失败: %w", err)
	}
	defer rows.Close()
	ports := make([]model.InstancePort, 0, 16)
	for rows.Next() {
		var port model.InstancePort
		if err := rows.Scan(&port.InstanceID, &port.Name, &port.HostPort, &port.ContainerPort, &port.Protocol, &port.BindIP); err != nil {
			return nil, fmt.Errorf("instances: 扫描实例端口失败: %w", err)
		}
		ports = append(ports, port)
	}
	return ports, rows.Err()
}

func parseTime(raw string) time.Time {
	t, err := time.Parse(timeLayout, raw)
	if err == nil {
		return t
	}
	t, _ = time.Parse(time.RFC3339, raw)
	return t
}
