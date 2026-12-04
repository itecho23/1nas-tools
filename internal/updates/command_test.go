package updates

import (
	"strings"
	"testing"
	"testing/quick"

	"github.com/itecho23/1nas-tools/internal/installmode"
)

// Feature: docker-and-native-linux-install, Property 7: 按部署方式选取更新命令
//
// The command for a mode comes from upgradeCommands[mode] when that value is
// non-empty after trimming, otherwise from the compiled-in default for the
// same mode. Values for the other mode never apply.
func TestProperty7SelectUpgradeCommand(t *testing.T) {
	check := func(dockerMode bool, hasDocker, hasNative bool, dockerCmd, nativeCmd string) bool {
		mode := installmode.ModeNative
		if dockerMode {
			mode = installmode.ModeDocker
		}
		commands := map[string]string{}
		if hasDocker {
			commands[string(installmode.ModeDocker)] = dockerCmd
		}
		if hasNative {
			commands[string(installmode.ModeNative)] = nativeCmd
		}
		release := &Release{UpgradeCommands: commands}

		want := DefaultUpgradeCommands[mode]
		if cmd := strings.TrimSpace(commands[string(mode)]); cmd != "" {
			want = cmd
		}
		return SelectUpgradeCommand(release, mode) == want
	}
	if err := quick.Check(check, &quick.Config{MaxCount: 200}); err != nil {
		t.Fatal(err)
	}
}
