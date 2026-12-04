package selfupdate

import (
	"fmt"
	"net/url"
	"os"
	"strings"
)

// EnvReleaseMirrors overrides DefaultReleaseMirrors (comma/space separated
// HTTPS proxy prefixes or release mirror roots). Setting it to "off" or "none"
// disables the built-in public GitHub release mirrors.
const EnvReleaseMirrors = "PANEL_RELEASE_MIRRORS"

// DefaultReleaseMirrors lists public GitHub Release HTTPS proxy prefixes used
// as automatic fallbacks when direct GitHub downloads fail, stall, or are too
// slow. Every downloaded artifact is verified against the built-in Ed25519
// public key and signed SHA-256 digest before use, so mirrors cannot forge
// updates.
var DefaultReleaseMirrors = []string{
	"https://ghfast.top/",
	"https://gh-proxy.com/",
	"https://ghproxy.net/",
	"https://ghproxy.homeboyc.cn/",
	"https://github.akams.cn/",
}

// DownloadCandidate is one concrete HTTPS URL to attempt for a release file.
type DownloadCandidate struct {
	Label string // short human-readable source name (e.g. "GitHub 直连", "ghfast.top")
	Key   string // stable mirror key for stickiness across SHA256SUMS / .sig / archive
	URL   string
}

// ReleaseMirrorsFromEnv returns the built-in mirror list, or the override from
// PANEL_RELEASE_MIRRORS. "off" / "none" / "disabled" returns an empty slice.
func ReleaseMirrorsFromEnv() []string {
	raw := strings.TrimSpace(os.Getenv(EnvReleaseMirrors))
	if raw == "" {
		return append([]string(nil), DefaultReleaseMirrors...)
	}
	switch strings.ToLower(raw) {
	case "off", "none", "false", "0", "disabled":
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, field := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\n' || r == '\t'
	}) {
		normalized, ok := normalizeHTTPSMirror(field)
		if !ok || seen[normalized] {
			continue
		}
		seen[normalized] = true
		out = append(out, normalized)
	}
	return out
}

// BuildDownloadCandidates produces the ordered list of HTTPS download URLs for
// originURL:
//  1. User-configured download mirrors (tried first because the administrator
//     explicitly set them for GitHub acceleration or a private release mirror).
//  2. The original signed URL itself (direct download).
//  3. Built-in GitHub Release proxy mirrors (only when originURL is on
//     github.com).
//  4. User-configured publication root mirrors that also host
//     releases/download/<tag>/<file> (only for GitHub release download URLs).
func BuildDownloadCandidates(originURL string, userDownloadMirrors, userPublicationMirrors, builtinMirrors []string) []DownloadCandidate {
	origin := strings.TrimSpace(originURL)
	if origin == "" {
		return nil
	}
	parsedOrigin, err := url.Parse(origin)
	if err != nil || parsedOrigin.Scheme != "https" || parsedOrigin.Host == "" {
		return nil
	}

	isGitHub := strings.EqualFold(parsedOrigin.Hostname(), "github.com")
	releaseTail := githubReleaseDownloadTail(parsedOrigin)

	var candidates []DownloadCandidate
	seenURL := map[string]bool{}
	add := func(label, key, candidateURL string) {
		if candidateURL == "" || seenURL[candidateURL] {
			return
		}
		if err := requireHTTPS(candidateURL); err != nil {
			return
		}
		seenURL[candidateURL] = true
		candidates = append(candidates, DownloadCandidate{
			Label: label,
			Key:   key,
			URL:   candidateURL,
		})
	}

	// 1. User-configured download mirrors (highest priority when explicitly set).
	for _, raw := range userDownloadMirrors {
		mirrorURL, ok := normalizeHTTPSMirror(raw)
		if !ok {
			continue
		}
		target := rewriteWithDownloadMirror(mirrorURL, origin, releaseTail)
		if target == "" {
			continue
		}
		add(mirrorLabel(mirrorURL), "user-dl:"+mirrorURL, target)
	}

	// 2. Original URL (direct).
	directLabel := parsedOrigin.Hostname()
	if isGitHub {
		directLabel = "GitHub 直连"
	}
	add(directLabel, "direct", origin)

	// 3. Built-in public GitHub proxy prefixes (only for github.com origins).
	if isGitHub {
		for _, raw := range builtinMirrors {
			mirrorURL, ok := normalizeHTTPSMirror(raw)
			if !ok {
				continue
			}
			target := rewriteWithDownloadMirror(mirrorURL, origin, releaseTail)
			if target == "" {
				continue
			}
			add(mirrorLabel(mirrorURL), "builtin:"+mirrorURL, target)
		}
	}

	// 4. User publication roots (e.g. https://mirror.example.com/1nas-tools/)
	// that mirror releases under <root>releases/download/<tag>/<file>.
	if releaseTail != "" {
		for _, raw := range userPublicationMirrors {
			mirrorURL, ok := normalizeHTTPSMirror(raw)
			if !ok {
				continue
			}
			target := mirrorURL + "releases/download/" + releaseTail
			add(mirrorLabel(mirrorURL), "pub:"+mirrorURL, target)
		}
	}

	return candidates
}

// preferCandidateKey returns a copy of candidates with the matching Key moved
// to the front (used so archive download reuses the mirror that just served
// SHA256SUMS cleanly).
func preferCandidateKey(candidates []DownloadCandidate, key string) []DownloadCandidate {
	if key == "" || len(candidates) <= 1 {
		return candidates
	}
	idx := -1
	for i, c := range candidates {
		if c.Key == key {
			idx = i
			break
		}
	}
	if idx <= 0 {
		return candidates
	}
	out := make([]DownloadCandidate, 0, len(candidates))
	out = append(out, candidates[idx])
	out = append(out, candidates[:idx]...)
	out = append(out, candidates[idx+1:]...)
	return out
}

// rewriteWithDownloadMirror transforms originURL using a user or built-in
// mirror entry:
//   - If mirror ends with "/releases/" (self-hosted release mirror, same format
//     as install.sh --mirror) and originURL is a GitHub release download URL,
//     produce "<mirror>download/<tag>/<file>".
//   - Otherwise treat mirror as a ghproxy-style URL prefix:
//     "<mirror><originURL>".
func rewriteWithDownloadMirror(mirrorURL, originURL, releaseTail string) string {
	if releaseTail != "" && strings.HasSuffix(mirrorURL, "/releases/") {
		return mirrorURL + "download/" + releaseTail
	}
	return mirrorURL + originURL
}

// githubReleaseDownloadTail returns "<tag>/<file>" when u is
// https://github.com/<owner>/<repo>/releases/download/<tag>/<file>.
func githubReleaseDownloadTail(u *url.URL) string {
	if u == nil || !strings.EqualFold(u.Hostname(), "github.com") {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	// Expected: owner / repo / releases / download / tag / file
	if len(parts) < 6 || parts[2] != "releases" || parts[3] != "download" {
		return ""
	}
	tail := strings.Join(parts[4:], "/")
	if tail == "" || strings.Contains(tail, "..") {
		return ""
	}
	return tail
}

func normalizeHTTPSMirror(raw string) (string, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", false
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return "", false
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", false
	}
	if !strings.HasSuffix(parsed.Path, "/") {
		parsed.Path += "/"
	}
	return parsed.String(), true
}

func mirrorLabel(mirrorURL string) string {
	parsed, err := url.Parse(mirrorURL)
	if err != nil || parsed.Hostname() == "" {
		return mirrorURL
	}
	return parsed.Hostname()
}

// formatBytesHuman formats byte counts cleanly for progress display.
func formatBytesHuman(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	value := float64(n)
	suffix := []string{"KB", "MB", "GB"}
	i := -1
	for value >= unit && i < len(suffix)-1 {
		value /= unit
		i++
	}
	return fmt.Sprintf("%.1f %s", value, suffix[i])
}
