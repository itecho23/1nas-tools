package version

import "testing"

func TestCompareSemver(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.2.0", "0.1.9", 1},
		{"v0.2.0", "0.2.0", 0},
		{"0.2.0-rc.1", "0.2.0", -1},
		{"0.2.0-rc.2", "0.2.0-rc.10", -1},
		{"0.2.0-alpha", "0.2.0-beta", -1},
		{"0.2.0-1", "0.2.0-alpha", -1},
		{"0.1.0-dev", "0.1.0", -1},
		{"1.0.0", "0.99.99", 1},
		{"1.0.0+build.5", "1.0.0", 0},
	}
	for _, tc := range cases {
		got, err := CompareSemver(tc.a, tc.b)
		if err != nil || got != tc.want {
			t.Errorf("CompareSemver(%q, %q) = %d, %v; want %d", tc.a, tc.b, got, err, tc.want)
		}
	}
	if _, err := ParseSemver("1.2"); err == nil {
		t.Fatal("1.2 should be rejected")
	}
	if ok, _ := AtLeast("0.1.0-dev", ""); !ok {
		t.Fatal("empty minimum must pass")
	}
	if ok, _ := AtLeast("0.1.0", "0.2.0"); ok {
		t.Fatal("0.1.0 < 0.2.0")
	}
}

func TestCatalogVersions(t *testing.T) {
	if c, _ := CompareCatalog("2026.12.10", "2026.12.9"); c != 1 {
		t.Fatal("numeric comparison expected")
	}
	if c, _ := CompareCatalog("2026.12", "2026.12.0"); c != 0 {
		t.Fatal("missing segment counts as zero")
	}
	cases := []struct {
		previous    string
		year, month int
		want        string
	}{
		{"", 2026, 12, "2026.12.0"},
		{"2026.12.0", 2026, 12, "2026.12.1"},
		{"2026.12.4", 2027, 1, "2027.1.0"},
		{"2027.2.3", 2027, 1, "2027.2.4"},
	}
	for _, tc := range cases {
		got, err := NextCatalog(tc.previous, tc.year, tc.month)
		if err != nil || got != tc.want {
			t.Errorf("NextCatalog(%q) = %q, %v; want %q", tc.previous, got, err, tc.want)
		}
	}
}
