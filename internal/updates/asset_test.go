package updates

import (
	"fmt"
	"strings"
	"testing"
	"testing/quick"
)

// Feature: docker-and-native-linux-install, Property 6: 安装包选择
//
// SelectAsset must return exactly assets["linux_<arch>"] and only when the
// asset is valid: an https URL and a complete lowercase SHA-256 digest. An
// asset stored under any other key is never selected.
func TestProperty6SelectAsset(t *testing.T) {
	check := func(present, secureURL bool, shaKind uint8, arch string, seed uint64) bool {
		target := "linux_" + arch
		asset := Asset{Name: "1nas-tools.tar.gz", Size: int64(seed)}
		if secureURL {
			asset.URL = fmt.Sprintf("https://example.com/%016x.tar.gz", seed)
		} else {
			asset.URL = fmt.Sprintf("http://example.com/%016x.tar.gz", seed)
		}
		digest := fmt.Sprintf("%016x%016x%016x%016x", seed, seed^1, seed^2, seed^3)
		switch shaKind % 4 {
		case 0:
			asset.SHA256 = "deadbeef"
		case 1:
			asset.SHA256 = digest
		case 2:
			asset.SHA256 = strings.ToUpper(digest)
		case 3:
			asset.SHA256 = digest + "0"
		}

		// A decoy under a different key must never be selected.
		assets := map[string]Asset{
			target + "_decoy": {Name: "other", URL: "https://example.com/other.tar.gz", SHA256: strings.Repeat("a", 64)},
		}
		if present {
			assets[target] = asset
		}
		release := &Release{Assets: assets}

		got := SelectAsset(release, "linux", arch)
		want := present && secureURL && shaKind%4 == 1
		if !want {
			return got == nil
		}
		return got != nil && got.URL == asset.URL && got.SHA256 == asset.SHA256 && got.Name == asset.Name
	}
	if err := quick.Check(check, &quick.Config{MaxCount: 200}); err != nil {
		t.Fatal(err)
	}
}
