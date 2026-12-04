package catalog

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// MaxIconBytes bounds custom icon uploads.
const MaxIconBytes = 64 * 1024

var (
	iconColorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	svgIDPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
)

// IconPalette is the fixed palette offered by the store UI; every colour keeps
// white glyphs readable in both light and dark themes.
var IconPalette = []string{"#2f6fed", "#5b7cfa", "#8b5cf6", "#c060a1", "#e2574c", "#e8862e", "#2f9e6e", "#0f9fa8", "#596174"}

// ValidateIconSVG checks that data is a self-contained SVG document that is
// safe to serve from the panel origin (no script, no event handlers, no
// external references, size limited).
func ValidateIconSVG(data []byte) error {
	if len(data) == 0 {
		return errors.New("图标内容为空")
	}
	if len(data) > MaxIconBytes {
		return fmt.Errorf("图标超过 %d 字节上限", MaxIconBytes)
	}
	text := strings.ToLower(string(data))
	if !strings.HasPrefix(strings.TrimSpace(text), "<svg") {
		return errors.New("图标必须是 SVG（以 <svg 开头）")
	}
	forbidden := []string{"<script", "<foreignobject", "javascript:", "onload=", "onerror=", "onclick=", "href=\"http", "href='http", "<!entity", "<?xml-stylesheet"}
	for _, token := range forbidden {
		if strings.Contains(text, token) {
			return fmt.Errorf("图标包含不允许的内容 %q", token)
		}
	}
	return nil
}

// IsColor reports whether value is a palette-safe #RRGGBB colour.
func IsColor(value string) bool { return iconColorPattern.MatchString(value) }

// FallbackColorForID deterministically maps an id to a palette colour.
func FallbackColorForID(id string) string {
	sum := 0
	for _, r := range id {
		sum = sum*31 + int(r)
	}
	if sum < 0 {
		sum = -sum
	}
	return IconPalette[sum%len(IconPalette)]
}

// FallbackIcon renders the default app icon: a squircle with the app initials.
func FallbackIcon(name, color string) []byte {
	if !iconColorPattern.MatchString(color) {
		color = IconPalette[0]
	}
	glyph := iconGlyph(name)
	return []byte(fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" role="img" aria-label="%s">
  <defs>
    <linearGradient id="bg" x1="0" y1="0" x2="1" y2="1">
      <stop offset="0" stop-color="%s"/>
      <stop offset="1" stop-color="%s"/>
    </linearGradient>
  </defs>
  <rect width="64" height="64" rx="14" fill="url(#bg)"/>
  <text x="32" y="41" text-anchor="middle" font-family="system-ui, -apple-system, 'PingFang SC', sans-serif" font-size="24" font-weight="600" fill="#ffffff">%s</text>
</svg>
`, escapeXML(name), lighten(color, 26), color, escapeXML(glyph)))
}

func iconGlyph(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "A"
	}
	runes := []rune(trimmed)
	first := runes[0]
	if first < 128 {
		if len(runes) > 1 && runes[1] < 128 {
			return strings.ToUpper(string(runes[0])) + strings.ToLower(string(runes[1]))
		}
		return strings.ToUpper(string(first))
	}
	return string(first)
}

func escapeXML(value string) string {
	replacer := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return replacer.Replace(value)
}

func lighten(hex string, amount int) string {
	var r, g, b int
	if _, err := fmt.Sscanf(strings.TrimPrefix(hex, "#"), "%02x%02x%02x", &r, &g, &b); err != nil {
		return hex
	}
	clamp := func(v int) int {
		v += amount
		if v > 255 {
			return 255
		}
		return v
	}
	return fmt.Sprintf("#%02x%02x%02x", clamp(r), clamp(g), clamp(b))
}
