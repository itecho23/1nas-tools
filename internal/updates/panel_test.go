package updates

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/itecho23/1nas-tools/internal/catalog/signing"
)

func signedRelease(t *testing.T, key signing.PrivateKey, release Release) map[string][]byte {
	t.Helper()
	body, _ := json.Marshal(release)
	sig, err := signing.Sign(body, key)
	if err != nil {
		t.Fatal(err)
	}
	return map[string][]byte{"panel/latest.json": body, "panel/latest.json.sig": sig}
}

func newChecker(t *testing.T, f *fixture, current string) *PanelChecker {
	t.Helper()
	checker, err := NewPanelChecker(PanelOptions{
		Version: current,
		Keys:    f.ring,
		Config: func(context.Context) Config {
			return Config{Enabled: true, Interval: time.Hour, Sources: f.sources}
		},
		MinInterval: time.Nanosecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return checker
}

func TestPanelCheckComparesVersions(t *testing.T) {
	cases := []struct {
		current, latest string
		available       bool
	}{
		{"0.1.0", "0.2.0", true},
		{"0.2.0", "0.2.0", false},
		{"0.3.0", "0.2.0", false},
		{"0.2.0-rc.1", "0.2.0", true},
		{"0.1.0-dev", "0.1.0", true},
	}
	for _, tc := range cases {
		t.Run(tc.current+"→"+tc.latest, func(t *testing.T) {
			f := newFixture(t)
			_, url := f.serve(t, signedRelease(t, f.key, Release{Version: tc.latest, NotesURL: "https://github.com/o/r/releases/tag/v" + tc.latest}))
			f.sources = []string{url}
			status, err := newChecker(t, f, tc.current).Check(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if status.Available != tc.available || status.Latest.Version != tc.latest || status.Latest.UpgradeCommand != DefaultUpgradeCommand {
				t.Fatalf("status = %+v latest=%+v", status, status.Latest)
			}
		})
	}
}

func TestPanelCheckRejectsUnsignedAndFallsBack(t *testing.T) {
	f := newFixture(t)
	forged := signedRelease(t, f.key, Release{Version: "9.9.9", NotesURL: "https://evil.example"})
	forged["panel/latest.json"] = []byte(`{"version":"9.9.9","notesUrl":"https://evil.example/phish"}`)
	_, badURL := f.serve(t, forged)
	_, goodURL := f.serve(t, signedRelease(t, f.key, Release{Version: "0.2.0", NotesURL: "javascript:alert(1)"}))
	f.sources = []string{badURL, goodURL}
	status, err := newChecker(t, f, "0.1.0").Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status.Latest.Version != "0.2.0" || status.Latest.NotesURL != "" || len(status.Attempts) != 1 || !strings.Contains(status.Attempts[0].Error, "签名") {
		t.Fatalf("status = %+v latest=%+v", status, status.Latest)
	}

	f.sources = []string{badURL}
	status, err = newChecker(t, f, "0.1.0").Check(context.Background())
	if err == nil || status.Available || status.LastError == "" {
		t.Fatalf("forged release must be rejected: %+v %v", status, err)
	}
}
