// Package version compares panel versions (semantic versions such as
// v0.2.0 or 0.2.0-rc.1) and catalog versions (YYYY.MM.N).
package version

import (
	"fmt"
	"strconv"
	"strings"
)

// Semver is a parsed semantic version. Build metadata is ignored.
type Semver struct {
	Major, Minor, Patch int
	Pre                 []string
}

// ParseSemver accepts an optional leading "v".
func ParseSemver(raw string) (Semver, error) {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	var pre string
	if i := strings.IndexByte(s, '-'); i >= 0 {
		s, pre = s[:i], s[i+1:]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return Semver{}, fmt.Errorf("版本号 %q 不是 X.Y.Z 格式", raw)
	}
	nums := make([]int, 3)
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return Semver{}, fmt.Errorf("版本号 %q 不合法", raw)
		}
		nums[i] = n
	}
	v := Semver{Major: nums[0], Minor: nums[1], Patch: nums[2]}
	if pre != "" {
		v.Pre = strings.Split(pre, ".")
	}
	return v, nil
}

// String renders the version without a leading "v".
func (v Semver) String() string {
	s := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	if len(v.Pre) > 0 {
		s += "-" + strings.Join(v.Pre, ".")
	}
	return s
}

// Prerelease reports whether the version carries a pre-release suffix.
func (v Semver) Prerelease() bool { return len(v.Pre) > 0 }

// Compare returns -1, 0 or 1 following semver precedence rules.
func (v Semver) Compare(o Semver) int {
	for _, d := range []int{v.Major - o.Major, v.Minor - o.Minor, v.Patch - o.Patch} {
		if d != 0 {
			return sign(d)
		}
	}
	switch {
	case len(v.Pre) == 0 && len(o.Pre) == 0:
		return 0
	case len(v.Pre) == 0:
		return 1
	case len(o.Pre) == 0:
		return -1
	}
	for i := 0; i < len(v.Pre) && i < len(o.Pre); i++ {
		a, b := v.Pre[i], o.Pre[i]
		an, aErr := strconv.Atoi(a)
		bn, bErr := strconv.Atoi(b)
		switch {
		case aErr == nil && bErr == nil:
			if an != bn {
				return sign(an - bn)
			}
		case aErr == nil:
			return -1
		case bErr == nil:
			return 1
		default:
			if c := strings.Compare(a, b); c != 0 {
				return c
			}
		}
	}
	return sign(len(v.Pre) - len(o.Pre))
}

// CompareSemver parses and compares two versions.
func CompareSemver(a, b string) (int, error) {
	va, err := ParseSemver(a)
	if err != nil {
		return 0, err
	}
	vb, err := ParseSemver(b)
	if err != nil {
		return 0, err
	}
	return va.Compare(vb), nil
}

// AtLeast reports whether current >= minimum. An empty minimum always passes.
func AtLeast(current, minimum string) (bool, error) {
	if strings.TrimSpace(minimum) == "" {
		return true, nil
	}
	c, err := CompareSemver(current, minimum)
	if err != nil {
		return false, err
	}
	return c >= 0, nil
}

// ParseCatalog parses a catalog version (dot separated non-negative numbers,
// for example 2026.12.3).
func ParseCatalog(raw string) ([]int, error) {
	parts := strings.Split(strings.TrimSpace(raw), ".")
	if len(parts) < 2 {
		return nil, fmt.Errorf("目录版本 %q 不合法", raw)
	}
	out := make([]int, len(parts))
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("目录版本 %q 不合法", raw)
		}
		out[i] = n
	}
	return out, nil
}

// CompareCatalog compares two catalog versions numerically.
func CompareCatalog(a, b string) (int, error) {
	pa, err := ParseCatalog(a)
	if err != nil {
		return 0, err
	}
	pb, err := ParseCatalog(b)
	if err != nil {
		return 0, err
	}
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			return sign(x - y), nil
		}
	}
	return 0, nil
}

// NextCatalog returns the next YYYY.MM.N version for the given year/month:
// N+1 when previous is from the same month, otherwise N = 0. The result is
// always greater than previous (a previous version from a later month keeps
// its prefix and increments N).
func NextCatalog(previous string, year, month int) (string, error) {
	candidate := fmt.Sprintf("%d.%d.0", year, month)
	if strings.TrimSpace(previous) == "" {
		return candidate, nil
	}
	parts, err := ParseCatalog(previous)
	if err != nil {
		return "", err
	}
	c, _ := CompareCatalog(candidate, previous)
	if c > 0 {
		return candidate, nil
	}
	seq := 0
	if len(parts) >= 3 {
		seq = parts[2]
	}
	return fmt.Sprintf("%d.%d.%d", parts[0], parts[1], seq+1), nil
}

func sign(n int) int {
	switch {
	case n < 0:
		return -1
	case n > 0:
		return 1
	}
	return 0
}
