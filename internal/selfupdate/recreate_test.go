package selfupdate

import (
	"encoding/json"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"testing/quick"
)

// recreateCase is one randomly generated raw-rebuild scenario.
type recreateCase struct {
	Old      ContainerInspect
	OldImage ImageInspect
	NewImage ImageInspect
}

var recreateEnvKeys = []string{"PANEL_PORT", "PANEL_DATA_DIR", "TZ", "PANEL_BIND_ADDR", "CUSTOM"}

// Generate implements quick.Generator with realistic container configuration.
func (recreateCase) Generate(r *rand.Rand, size int) reflect.Value {
	keyCount := 1 + r.Intn(len(recreateEnvKeys))
	keys := append([]string(nil), recreateEnvKeys[:keyCount]...)

	oldDefaults := make([]string, 0, len(keys))
	newDefaults := make([]string, 0, len(keys))
	oldEnv := make([]string, 0, len(keys))
	for _, key := range keys {
		oldValue := "old-" + recreateRandWord(r)
		newValue := "new-" + recreateRandWord(r)
		oldDefaults = append(oldDefaults, key+"="+oldValue)
		newDefaults = append(newDefaults, key+"="+newValue)
		if r.Intn(2) == 0 {
			oldEnv = append(oldEnv, key+"="+oldValue) // untouched default
		} else {
			oldEnv = append(oldEnv, key+"=user-"+recreateRandWord(r)) // user override
		}
	}

	labels := map[string]string{
		"com.example.component": "panel",
		LabelUpdateID:           recreateRandWord(r),
	}
	if r.Intn(2) == 0 {
		labels[LabelComposeProject] = "1nas-tools"
		labels[LabelComposeService] = "panel"
		labels[LabelComposeWorkingDir] = "/srv/" + recreateRandWord(r)
	}

	networkCount := 1 + r.Intn(3)
	networks := map[string]ContainerNetwork{}
	for i := 0; i < networkCount; i++ {
		name := "net-" + recreateRandWord(r)
		network := ContainerNetwork{
			Aliases:   []string{recreateRandWord(r), recreateRandWord(r)},
			IPAddress: "10.0." + recreateRandDigits(r, 3) + ".2",
		}
		if r.Intn(2) == 0 {
			network.IPAMConfig = &NetworkIPAM{IPv4Address: "10.9.0." + recreateRandDigits(r, 2)}
		}
		networks[name] = network
	}

	hostConfig := map[string]any{
		"Binds":         []string{"/srv/data:/data", "/var/run/docker.sock:/var/run/docker.sock"},
		"RestartPolicy": map[string]any{"Name": []string{"always", "unless-stopped", "no"}[r.Intn(3)]},
		"PortBindings": map[string]any{
			"9080/tcp": []any{map[string]string{"HostIp": "0.0.0.0", "HostPort": "9080"}},
		},
		"SecurityOpt": []string{"no-new-privileges"},
		"ExtraHosts":  []string{"local:" + recreateRandDigits(r, 3)},
	}
	rawHost, err := json.Marshal(hostConfig)
	if err != nil {
		panic(err)
	}

	containerName := "/" + recreateRandWord(r)
	old := ContainerInspect{
		ID:    "sha256:" + recreateRandWord(r),
		Name:  containerName,
		Image: "sha256:old-image",
		Config: ContainerConfig{
			Hostname:     recreateRandWord(r),
			User:         []string{"", "1000:1000"}[r.Intn(2)],
			WorkingDir:   "/" + recreateRandWord(r),
			Cmd:          []string{"serve", recreateRandWord(r)},
			Entrypoint:   []string{"/entrypoint.sh"},
			Env:          oldEnv,
			Labels:       labels,
			ExposedPorts: map[string]struct{}{"9080/tcp": {}, "8080/tcp": {}},
			StopSignal:   "SIGTERM",
		},
		HostConfig:      rawHost,
		NetworkSettings: ContainerNetworkSettings{Networks: networks},
	}

	return reflect.ValueOf(recreateCase{
		Old: old,
		OldImage: ImageInspect{
			ID:           "sha256:old-image",
			RepoTags:     []string{"repo/1nas-tools:1.0.0"},
			Architecture: "amd64",
			Config:       ImageConfig{Env: oldDefaults},
		},
		NewImage: ImageInspect{
			ID:           "sha256:new-image-" + recreateRandWord(r),
			RepoTags:     []string{"repo/1nas-tools:2.0.0"},
			Architecture: "amd64",
			Config:       ImageConfig{Env: newDefaults},
		},
	})
}

var recreateWords = []string{"panel", "alpha", "beta", "gamma", "delta", "omega", "nas", "host", "data"}

func recreateRandWord(r *rand.Rand) string {
	return recreateWords[r.Intn(len(recreateWords))] + "-" + recreateRandDigits(r, 4)
}

func recreateRandDigits(r *rand.Rand, width int) string {
	var b strings.Builder
	for i := 0; i < width; i++ {
		b.WriteByte(byte('0' + r.Intn(10)))
	}
	return b.String()
}

func TestBuildRecreatePreservesConfig(t *testing.T) {
	if testing.Short() {
		t.Skip("property test skipped in -short mode")
	}
	// Feature: docker-and-native-linux-install, Property 10: Docker 重建保持容器配置
	check := func(c recreateCase) bool {
		request, err := BuildRecreate(c.Old, c.OldImage, c.NewImage)
		if err != nil {
			t.Logf("BuildRecreate: %v", err)
			return false
		}
		if request.Name != strings.TrimPrefix(c.Old.Name, "/") {
			t.Logf("name = %q, want %q", request.Name, c.Old.Name)
			return false
		}
		if want := c.NewImage.RepoTags[0]; request.Image != want {
			t.Logf("image = %q, want %q", request.Image, want)
			return false
		}
		if !recreateEnvMerged(request.Env, c.Old.Config.Env, c.OldImage.Config.Env, c.NewImage.Config.Env) {
			t.Logf("env = %#v", request.Env)
			return false
		}
		if !reflect.DeepEqual(request.Cmd, c.Old.Config.Cmd) ||
			!reflect.DeepEqual(request.Entrypoint, c.Old.Config.Entrypoint) ||
			request.User != c.Old.Config.User ||
			request.WorkingDir != c.Old.Config.WorkingDir ||
			request.Hostname != c.Old.Config.Hostname ||
			request.StopSignal != c.Old.Config.StopSignal ||
			!reflect.DeepEqual(request.ExposedPorts, c.Old.Config.ExposedPorts) {
			t.Logf("config fields changed: %+v", request.ContainerConfig)
			return false
		}
		if !reflect.DeepEqual(request.Labels, c.Old.Config.Labels) {
			t.Logf("labels = %#v, want %#v", request.Labels, c.Old.Config.Labels)
			return false
		}
		if !recreateSameJSON(t, request.HostConfig, c.Old.HostConfig) {
			return false
		}
		if !recreateSameNetworking(request.NetworkingConfig, c.Old.NetworkSettings) {
			t.Logf("networking = %#v", request.NetworkingConfig)
			return false
		}
		body, err := request.Body()
		if err != nil {
			t.Logf("Body: %v", err)
			return false
		}
		var decoded map[string]json.RawMessage
		if err := json.Unmarshal(body, &decoded); err != nil {
			t.Logf("decode body: %v", err)
			return false
		}
		var bodyImage string
		if err := json.Unmarshal(decoded["Image"], &bodyImage); err != nil || bodyImage != request.Image {
			t.Logf("body Image = %q (%v)", bodyImage, err)
			return false
		}
		if !bytesEqualJSON(body, "HostConfig", c.Old.HostConfig) {
			t.Logf("body HostConfig changed")
			return false
		}
		return true
	}
	if err := quick.Check(check, &quick.Config{MaxCount: 200}); err != nil {
		t.Fatal(err)
	}
}

func recreateEnvMerged(got, oldEnv, oldDefaults, newDefaults []string) bool {
	oldDefault := parseEnv(oldDefaults)
	newDefault := parseEnv(newDefaults)
	if len(got) != len(oldEnv) {
		return false
	}
	for i, entry := range oldEnv {
		key, value, ok := splitEnv(entry)
		want := entry
		if ok {
			if oldValue, has := oldDefault[key]; has && oldValue == value {
				if newValue, hasNew := newDefault[key]; hasNew {
					want = key + "=" + newValue
				}
			}
		}
		if got[i] != want {
			return false
		}
	}
	return true
}

func recreateSameJSON(t *testing.T, got, want json.RawMessage) bool {
	var gotValue, wantValue any
	if err := json.Unmarshal(got, &gotValue); err != nil {
		t.Logf("got HostConfig: %v", err)
		return false
	}
	if err := json.Unmarshal(want, &wantValue); err != nil {
		t.Logf("want HostConfig: %v", err)
		return false
	}
	if !reflect.DeepEqual(gotValue, wantValue) {
		t.Logf("HostConfig = %#v, want %#v", gotValue, wantValue)
		return false
	}
	return true
}

func bytesEqualJSON(body []byte, key string, want json.RawMessage) bool {
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(body, &decoded); err != nil {
		return false
	}
	var gotValue, wantValue any
	if err := json.Unmarshal(decoded[key], &gotValue); err != nil {
		return false
	}
	if err := json.Unmarshal(want, &wantValue); err != nil {
		return false
	}
	return reflect.DeepEqual(gotValue, wantValue)
}

func recreateSameNetworking(got *ContainerNetworkingConfig, want ContainerNetworkSettings) bool {
	if got == nil || len(want.Networks) == 0 {
		return (got == nil) == (len(want.Networks) == 0)
	}
	if len(got.EndpointsConfig) != len(want.Networks) {
		return false
	}
	for name, network := range want.Networks {
		endpoint, ok := got.EndpointsConfig[name]
		if !ok || !reflect.DeepEqual(endpoint.Aliases, network.Aliases) {
			return false
		}
		if network.IPAMConfig != nil {
			if !reflect.DeepEqual(endpoint.IPAMConfig, network.IPAMConfig) {
				return false
			}
		} else if network.IPAddress != "" {
			if endpoint.IPAMConfig == nil || endpoint.IPAMConfig.IPv4Address != network.IPAddress {
				return false
			}
		}
	}
	return true
}

func TestChooseRecreate(t *testing.T) {
	composeLabels := func() map[string]string {
		return map[string]string{
			LabelComposeProject:     "1nas-tools",
			LabelComposeService:     "panel",
			LabelComposeWorkingDir:  "/srv/panel",
			LabelComposeConfigFiles: "/srv/panel/docker-compose.yml",
		}
	}
	panelImage := "echo2341/1nas-tools:latest"
	composeWithVar := []byte("services:\n  panel:\n    image: ${PANEL_IMAGE:-" + panelImage + "}\n")
	composeFixed := []byte("services:\n  panel:\n    image: " + panelImage + "\n")

	t.Run("docker run deployment is raw", func(t *testing.T) {
		inspect := ContainerInspect{Config: ContainerConfig{Labels: map[string]string{"app": "panel"}}}
		if got := ChooseRecreate(inspect, nil); got != RecreateRaw {
			t.Fatalf("ChooseRecreate = %q, want raw", got)
		}
	})

	t.Run("compose file using PANEL_IMAGE is compose", func(t *testing.T) {
		inspect := ContainerInspect{Config: ContainerConfig{Labels: composeLabels()}}
		files := []ComposeFile{{Path: "/srv/panel/docker-compose.yml", Content: composeWithVar}}
		if got := ChooseRecreate(inspect, files); got != RecreateCompose {
			t.Fatalf("ChooseRecreate = %q, want compose", got)
		}
	})

	t.Run("compose file with fixed image is raw", func(t *testing.T) {
		inspect := ContainerInspect{Config: ContainerConfig{Labels: composeLabels()}}
		files := []ComposeFile{{Path: "/srv/panel/docker-compose.yml", Content: composeFixed}}
		if got := ChooseRecreate(inspect, files); got != RecreateRaw {
			t.Fatalf("ChooseRecreate = %q, want raw", got)
		}
	})

	t.Run("unreadable compose file is raw", func(t *testing.T) {
		inspect := ContainerInspect{Config: ContainerConfig{Labels: composeLabels()}}
		files := []ComposeFile{{Path: "/srv/panel/docker-compose.yml", Err: errComposeUnreadable}}
		if got := ChooseRecreate(inspect, files); got != RecreateRaw {
			t.Fatalf("ChooseRecreate = %q, want raw", got)
		}
	})
}

var errComposeUnreadable = errorString("compose file not readable")

type errorString string

func (e errorString) Error() string { return string(e) }

func TestTargetImageRef(t *testing.T) {
	cases := []struct {
		current, target, fallback, want string
	}{
		{"echo2341/1nas-tools:latest", "2.0.0", "ghcr.io/x/y:2.0.0", "echo2341/1nas-tools:2.0.0"},
		{"ghcr.io/itecho23/1nas-tools@sha256:abc", "2.0.0", "", "ghcr.io/itecho23/1nas-tools:2.0.0"},
		{"sha256:0123456789abcdef", "2.0.0", "ghcr.io/x/y:2.0.0", "ghcr.io/x/y:2.0.0"},
	}
	for _, tc := range cases {
		if got := TargetImageRef(tc.current, tc.target, tc.fallback); got != tc.want {
			t.Errorf("TargetImageRef(%q, %q, %q) = %q, want %q", tc.current, tc.target, tc.fallback, got, tc.want)
		}
	}
}

func TestVersionMatches(t *testing.T) {
	if !VersionMatches("v1.2.3", "1.2.3") || VersionMatches("1.2.4", "1.2.3") {
		t.Fatal("VersionMatches misbehaves")
	}
}
