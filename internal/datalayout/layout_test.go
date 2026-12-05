package datalayout

import (
	"math/rand"
	"path/filepath"
	"reflect"
	"testing"
	"testing/quick"
)

// baseSegments covers spaces, Chinese characters and plain names so the
// property also exercises paths that need no quoting but do have non-ASCII
// bytes.
var baseSegments = []string{"data", "1nas tools", "面板数据", "srv", "备份", "a b", "x"}

func randomBase(rnd *rand.Rand) string {
	parts := make([]string, rnd.Intn(4)+1)
	for i := range parts {
		parts[i] = baseSegments[rnd.Intn(len(baseSegments))]
	}
	return "/" + filepath.Join(parts...)
}

// Feature: docker-and-native-linux-install, Property 2: Data_Layout 名称固定
//
// For every absolute data directory, each helper must resolve to that
// directory plus the fixed relative name, i.e. filepath.Rel(dataDir, result)
// equals the constant.
func TestLayoutNamesFixed(t *testing.T) {
	const instanceID = "inst_demo01"
	relRemote := filepath.FromSlash(CatalogRemote)
	relBuiltin := filepath.FromSlash(CatalogBuiltin)

	property := func(base string) bool {
		cases := []struct {
			got  string
			want string
		}{
			{DBPath(base), DB},
			{SecretKeyPath(base), SecretKey},
			{CatalogRemoteDir(base), relRemote},
			{CatalogBuiltinDir(base), relBuiltin},
			{ComposeRoot(base), Compose},
			{ComposeDir(base, instanceID), filepath.Join(Compose, instanceID)},
			{TasksDir(base), Tasks},
			{BackupsDir(base), Backups},
			{AppDataDir(base), AppData},
			{UpdatesDir(base), Updates},
		}
		for _, c := range cases {
			if !filepath.IsAbs(c.got) {
				t.Logf("helper result is not absolute: %q (base %q)", c.got, base)
				return false
			}
			rel, err := filepath.Rel(base, c.got)
			if err != nil {
				t.Logf("Rel(%q, %q): %v", base, c.got, err)
				return false
			}
			if rel != c.want {
				t.Logf("Rel(%q, %q) = %q, want %q", base, c.got, rel, c.want)
				return false
			}
		}
		return true
	}

	config := &quick.Config{
		MaxCount: 200,
		Values: func(values []reflect.Value, rnd *rand.Rand) {
			values[0] = reflect.ValueOf(randomBase(rnd))
		},
	}
	if err := quick.Check(property, config); err != nil {
		t.Fatal(err)
	}
}

// TestLayoutConstants pins the literal names on disk.
func TestLayoutConstants(t *testing.T) {
	want := map[string]string{
		"DB":             "panel.db",
		"SecretKey":      "secret.key",
		"CatalogRemote":  "catalog/remote",
		"CatalogBuiltin": "catalog/builtin",
		"Compose":        "compose",
		"Tasks":          "tasks",
		"Backups":        "backups",
		"AppData":        "appdata",
		"Updates":        "updates",
	}
	got := map[string]string{
		"DB":             DB,
		"SecretKey":      SecretKey,
		"CatalogRemote":  CatalogRemote,
		"CatalogBuiltin": CatalogBuiltin,
		"Compose":        Compose,
		"Tasks":          Tasks,
		"Backups":        Backups,
		"AppData":        AppData,
		"Updates":        Updates,
	}
	for name, value := range want {
		if got[name] != value {
			t.Errorf("%s = %q, want %q", name, got[name], value)
		}
	}
}

func TestResolveAppDataDirAvoidsDoubleNesting(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"/var/lib/1nas-tools", "/var/lib/1nas-tools/appdata"},
		{"/var/lib/1nas-tools/appdata", "/var/lib/1nas-tools/appdata"},
		{"/var/lib/1nas-tools/appdata/", "/var/lib/1nas-tools/appdata"},
		{"/volume1/1nas", "/volume1/1nas/appdata"},
		{"/appdata", "/appdata"},
	}
	for _, tc := range cases {
		if got := ResolveAppDataDir(tc.in); got != tc.want {
			t.Errorf("ResolveAppDataDir(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
