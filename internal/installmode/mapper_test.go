package installmode

import (
	"math/rand"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/quick"
)

func dockerSelf(mounts ...Mount) SelfInspect {
	return SelfInspect{OK: true, Container: &SelfContainer{Mounts: mounts}}
}

func TestPathMapperNativeIsIdentity(t *testing.T) {
	mapper := NewPathMapper(Detection{Mode: ModeNative}, "/", "/var/lib/1nas-tools", SelfInspect{})
	for _, input := range []string{"/var/lib/1nas-tools/appdata", "/etc/1nas-tools", "/srv/x"} {
		if got := mapper.ToHost(input); got != input {
			t.Fatalf("ToHost(%q) = %q, want identity", input, got)
		}
	}
	if mapper.Layout() != LayoutSamePath {
		t.Fatalf("native layout = %q", mapper.Layout())
	}
	if mapper.LegacyNotice() != "" {
		t.Fatalf("native legacy notice = %q", mapper.LegacyNotice())
	}
}

func TestPathMapperUnknownOnFailedInspect(t *testing.T) {
	mapper := NewPathMapper(Detection{Mode: ModeDocker}, "/host", "/data", SelfInspect{Reason: "boom"})
	if mapper.Layout() != LayoutUnknown {
		t.Fatalf("layout = %q, want unknown", mapper.Layout())
	}
	if got := mapper.ToHost("/data/appdata"); got != "/data/appdata" {
		t.Fatalf("ToHost() = %q, want identity", got)
	}
}

func TestPathMapperSamePath(t *testing.T) {
	self := dockerSelf(
		Mount{Type: "bind", Source: "/srv/data", Destination: "/srv/data", RW: true},
		Mount{Type: "bind", Source: "/", Destination: "/host", RW: false},
	)
	mapper := NewPathMapper(Detection{Mode: ModeDocker}, "/host", "/srv/data", self)
	if mapper.Layout() != LayoutSamePath {
		t.Fatalf("layout = %q, want same-path", mapper.Layout())
	}
	for _, input := range []string{"/srv/data", "/srv/data/appdata", "/srv/data/compose/abc"} {
		if got := mapper.ToHost(input); got != input {
			t.Fatalf("ToHost(%q) = %q, want identity", input, got)
		}
	}
	if got := mapper.LegacyNotice(); got != "" {
		t.Fatalf("legacy notice = %q", got)
	}
}

func TestPathMapperLegacyLongestPrefix(t *testing.T) {
	self := dockerSelf(
		Mount{Type: "bind", Source: "/srv/1nas/data", Destination: "/data", RW: true},
		Mount{Type: "bind", Source: "/srv/1nas/data/appdata", Destination: "/data/appdata", RW: true},
		Mount{Type: "bind", Source: "/srv/hostroot", Destination: "/data/other", RW: true},
	)
	mapper := NewPathMapper(Detection{Mode: ModeDocker}, "/host", "/data", self)
	if mapper.Layout() != LayoutLegacy {
		t.Fatalf("layout = %q, want legacy", mapper.Layout())
	}
	cases := map[string]string{
		"/data":           "/srv/1nas/data",
		"/data/appdata":   "/srv/1nas/data/appdata",
		"/data/tasks":     "/srv/1nas/data/tasks",
		"/data/other/sub": "/srv/hostroot/sub",
		"/elsewhere/file": "/elsewhere/file",
		"/host/var/log":   "/var/log",
	}
	for input, want := range cases {
		if got := mapper.ToHost(input); got != want {
			t.Fatalf("ToHost(%q) = %q, want %q", input, got, want)
		}
	}
	notice := mapper.LegacyNotice()
	for _, want := range []string{"1.", "2.", "3.", "4.", "DATA_DIR=/srv/1nas/data", "docker compose down"} {
		if !strings.Contains(notice, want) {
			t.Fatalf("legacy notice %q does not contain %q", notice, want)
		}
	}
}

func TestPathMapperLegacyMissingDataMount(t *testing.T) {
	mapper := NewPathMapper(Detection{Mode: ModeDocker}, "/host", "/data", dockerSelf(
		Mount{Type: "bind", Source: "/srv/hostroot", Destination: "/host", RW: false},
	))
	if mapper.Layout() != LayoutLegacy {
		t.Fatalf("layout = %q, want legacy", mapper.Layout())
	}
	notice := mapper.LegacyNotice()
	if !strings.Contains(notice, "数据随容器删除会丢失") {
		t.Fatalf("missing-mount notice lacks the data-loss warning: %q", notice)
	}
}

// mapperSample is one random mount table plus a path below one of its
// destinations. Destinations include a nested pair and a Same_Path entry.
type mapperSample struct {
	DataSource   string
	NestedSource string
	SameDest     string
	Target       string
	Reverse      bool
}

func randomSegment(rnd *rand.Rand) string {
	return []string{"srv", "1nas", "data", "面板", "a b", "mnt", "x"}[rnd.Intn(7)]
}

func (mapperSample) Generate(rnd *rand.Rand, size int) reflect.Value {
	base := "/" + randomSegment(rnd) + "/" + randomSegment(rnd)
	sameDest := "/" + randomSegment(rnd) + "/same"
	targets := []string{
		"/data",
		"/data/" + randomSegment(rnd),
		"/data/" + randomSegment(rnd) + "/" + randomSegment(rnd),
		"/data/appdata/" + randomSegment(rnd),
		sameDest,
		sameDest + "/" + randomSegment(rnd),
		"/unmounted/" + randomSegment(rnd),
	}
	return reflect.ValueOf(mapperSample{
		DataSource:   base + "/hostdata",
		NestedSource: base + "/appdata",
		SameDest:     sameDest,
		Target:       targets[rnd.Intn(len(targets))],
		Reverse:      rnd.Intn(2) == 0,
	})
}

// referenceToHost is an independent implementation of longest-prefix
// translation used to validate the mapper.
func referenceToHost(p string, mounts []Mount) string {
	p = filepath.Clean(p)
	best := ""
	bestSource := ""
	for _, mount := range mounts {
		destination := filepath.Clean(mount.Destination)
		if destination == "" || destination == "/" {
			continue
		}
		if p == destination || strings.HasPrefix(p, destination+string(filepath.Separator)) {
			if len(destination) > len(best) {
				best = destination
				bestSource = mount.Source
			}
		}
	}
	if best == "" {
		return p
	}
	return filepath.Clean(bestSource + strings.TrimPrefix(p, best))
}

// Feature: docker-and-native-linux-install, Property 3: Host_Path 换算
func TestPathMapperProperty(t *testing.T) {
	property := func(sample mapperSample) bool {
		mounts := []Mount{
			{Type: "bind", Source: sample.SameDest, Destination: sample.SameDest, RW: true},
			{Type: "bind", Source: sample.DataSource, Destination: "/data", RW: true},
			{Type: "bind", Source: sample.NestedSource, Destination: "/data/appdata", RW: true},
		}
		if sample.Reverse {
			for i, j := 0, len(mounts)-1; i < j; i, j = i+1, j-1 {
				mounts[i], mounts[j] = mounts[j], mounts[i]
			}
		}

		mapper := NewPathMapper(Detection{Mode: ModeDocker}, "/host", "/data", dockerSelf(mounts...))
		want := referenceToHost(sample.Target, mounts)
		if got := mapper.ToHost(sample.Target); got != want {
			t.Logf("ToHost(%q) = %q, want %q (mounts %+v)", sample.Target, got, want, mounts)
			return false
		}
		return true
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 200}); err != nil {
		t.Fatal(err)
	}
}
