package instances

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/store"
)

func newTestService(t *testing.T) (*Service, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	service, err := New(st.DB(), Options{SecretKey: []byte("test-secret-key-material")})
	if err != nil {
		t.Fatalf("instances.New: %v", err)
	}
	return service, st
}

func TestCreateAndGetInstance(t *testing.T) {
	service, st := newTestService(t)
	detail, err := service.Create(context.Background(), CreateParams{
		ID:              "inst_test1",
		AppID:           "qbittorrent",
		TemplateVersion: "4.6.7",
		Name:            "qb-main",
		Status:          model.InstanceStatusRunning,
		DesiredJSON:     "{}",
		ComposeDir:      "/data/compose/inst_test1",
		Ports: []model.InstancePort{
			{InstanceID: "inst_test1", Name: "web", HostPort: 8080, ContainerPort: 8080, Protocol: "tcp", BindIP: "127.0.0.1"},
		},
		Mounts: []model.InstanceMount{
			{InstanceID: "inst_test1", Role: "config", HostPath: "/appdata/qbittorrent", Target: "/config", Mode: "rw"},
			{InstanceID: "inst_test1", Role: "downloads", HostPath: "/media/downloads", Target: "/downloads", Mode: "rw", HardlinkGroup: "media"},
		},
		Secrets: map[string]string{"WEBUI_PASSWORD": "super-secret-value"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if detail.ID != "inst_test1" || detail.Name != "qb-main" || detail.Status != model.InstanceStatusRunning {
		t.Fatalf("detail = %+v", detail)
	}
	if len(detail.Ports) != 1 || detail.Ports[0].HostPort != 8080 {
		t.Fatalf("ports = %+v", detail.Ports)
	}
	if len(detail.Mounts) != 2 || detail.Mounts[1].HardlinkGroup != "media" {
		t.Fatalf("mounts = %+v", detail.Mounts)
	}
	if len(detail.SecretKeys) != 1 || detail.SecretKeys[0] != "WEBUI_PASSWORD" {
		t.Fatalf("secret keys = %+v", detail.SecretKeys)
	}
	var stored string
	if err := st.DB().QueryRow("SELECT value_enc FROM secrets WHERE instance_id = ? AND key = ?", "inst_test1", "WEBUI_PASSWORD").Scan(&stored); err != nil {
		t.Fatalf("read secret: %v", err)
	}
	if stored == "super-secret-value" || strings.Contains(stored, "super-secret-value") {
		t.Fatalf("secret stored in plaintext: %q", stored)
	}
	decrypted, err := service.cipher.Decrypt(stored)
	if err != nil || decrypted != "super-secret-value" {
		t.Fatalf("decrypt = %q, %v", decrypted, err)
	}

	list, err := service.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 || len(list[0].Ports) != 1 {
		t.Fatalf("list = %+v", list)
	}
	exists, err := service.ExistsByName(context.Background(), "qb-main")
	if err != nil || !exists {
		t.Fatalf("ExistsByName = %t, %v", exists, err)
	}
	if err := service.UpdateStatus(context.Background(), "inst_test1", model.InstanceStatusStopped); err != nil {
		t.Fatalf("UpdateStatus: %v", err)
	}
	after, _ := service.Get(context.Background(), "inst_test1")
	if after.Status != model.InstanceStatusStopped {
		t.Fatalf("status = %s", after.Status)
	}
	if _, err := service.Get(context.Background(), "inst_missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing error = %v", err)
	}
}

func TestCreateDuplicateName(t *testing.T) {
	service, _ := newTestService(t)
	params := CreateParams{ID: "inst_a", AppID: "qbittorrent", Name: "duplicate", Status: model.InstanceStatusRunning}
	if _, err := service.Create(context.Background(), params); err != nil {
		t.Fatalf("first Create: %v", err)
	}
	params.ID = "inst_b"
	if _, err := service.Create(context.Background(), params); !errors.Is(err, ErrNameConflict) {
		t.Fatalf("duplicate error = %v", err)
	}
}

func TestCipherRoundTripAndBadPayload(t *testing.T) {
	cipher, err := NewCipher([]byte("another-key"))
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	encrypted, err := cipher.Encrypt("hello world")
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	plain, err := cipher.Decrypt(encrypted)
	if err != nil || plain != "hello world" {
		t.Fatalf("Decrypt = %q, %v", plain, err)
	}
	if _, err := cipher.Decrypt("not-base64!"); err == nil {
		t.Fatal("expected error for invalid ciphertext")
	}
}

func TestListPorts(t *testing.T) {
	service, _ := newTestService(t)
	_, err := service.Create(context.Background(), CreateParams{
		ID: "inst_ports", AppID: "qbittorrent", Name: "ports-test", Status: model.InstanceStatusRunning,
		Ports: []model.InstancePort{
			{InstanceID: "inst_ports", Name: "web", HostPort: 18080, ContainerPort: 8080, Protocol: "tcp", BindIP: "0.0.0.0"},
			{InstanceID: "inst_ports", Name: "dht", HostPort: 18681, ContainerPort: 6881, Protocol: "udp", BindIP: "0.0.0.0"},
		},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	ports, err := service.ListPorts(context.Background())
	if err != nil {
		t.Fatalf("ListPorts: %v", err)
	}
	if len(ports) != 2 {
		t.Fatalf("ports = %+v", ports)
	}
}
