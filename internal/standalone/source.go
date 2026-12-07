// Package standalone renders and runs single Docker Compose applications from
// the 1NAS-TOOLS catalog without starting the panel daemon, HTTP server, or
// SQLite database.
package standalone

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/itecho23/1nas-tools/internal/catalog"
)

// Source loads catalog metadata and compose templates from either an embedded
// fs.FS or an explicit on-disk catalog directory.
type Source struct {
	FS  fs.FS
	Dir string
}

// Load reads and validates the catalog.
func (s Source) Load() (*catalog.Catalog, error) {
	if dir := strings.TrimSpace(s.Dir); dir != "" {
		return catalog.LoadDir(dir)
	}
	if s.FS == nil {
		return nil, fmt.Errorf("standalone: 未配置应用目录来源")
	}
	return catalog.LoadFS(s.FS)
}

// ReadTemplate reads the compose template bytes for app.
func (s Source) ReadTemplate(app *catalog.App) ([]byte, error) {
	if app == nil {
		return nil, fmt.Errorf("standalone: 应用不能为空")
	}
	if dir := strings.TrimSpace(s.Dir); dir != "" {
		ref := strings.TrimSpace(app.Compose)
		if ref == "" {
			return nil, fmt.Errorf("standalone: 应用 %s 未声明 compose 模板", app.ID)
		}
		cleaned := filepath.Clean(ref)
		if filepath.IsAbs(cleaned) || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("standalone: 模板路径不合法: %q", ref)
		}
		return os.ReadFile(filepath.Join(dir, "apps", app.ID, cleaned))
	}
	return catalog.ReadComposeTemplateFS(s.FS, app)
}

// FilterOptions specifies criteria for listing standalone-deployable apps.
type FilterOptions struct {
	Category string
	Search   string
	Arch     string
}

// CategorySummary aggregates app counts and sample IDs for one category.
type CategorySummary struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Count   int      `json:"count"`
	Samples []string `json:"samples"`
}

// NormalizeArch normalizes common CPU architecture aliases and expands "auto"
// to runtime.GOARCH.
func NormalizeArch(arch string) string {
	switch strings.ToLower(strings.TrimSpace(arch)) {
	case "":
		return ""
	case "auto", "host", "current":
		return runtime.GOARCH
	case "x86_64", "x64":
		return "amd64"
	case "aarch64":
		return "arm64"
	case "armv7", "armv7l", "armhf":
		return "arm"
	default:
		return strings.ToLower(strings.TrimSpace(arch))
	}
}

// FilterApps returns catalog apps filtered by optional category and
// case-insensitive search term across ID, name, description, category, and tags.
func FilterApps(cat *catalog.Catalog, category, search string) []catalog.App {
	return FilterAppsWithOptions(cat, FilterOptions{
		Category: category,
		Search:   search,
	})
}

// FilterAppsWithOptions filters catalog apps by optional category (ID or
// Chinese label), multi-keyword search, and target CPU architecture.
func FilterAppsWithOptions(cat *catalog.Catalog, opts FilterOptions) []catalog.App {
	if cat == nil {
		return nil
	}
	wantCat := strings.ToLower(strings.TrimSpace(opts.Category))
	wantArch := NormalizeArch(opts.Arch)
	tokens := strings.Fields(strings.ToLower(strings.TrimSpace(opts.Search)))

	all := cat.List()
	out := make([]catalog.App, 0, len(all))
	for _, app := range all {
		if wantCat != "" && !matchesCategory(app.Category, wantCat) {
			continue
		}
		if wantArch != "" && !supportsArch(app.Arch, wantArch) {
			continue
		}
		if len(tokens) > 0 && !matchesAllTokens(app, tokens) {
			continue
		}
		out = append(out, app)
	}
	return out
}

// SummarizeCategories returns ordered category counts (optionally filtered by
// CPU architecture) with up to 5 sample app IDs per category.
func SummarizeCategories(cat *catalog.Catalog, arch string) []CategorySummary {
	if cat == nil {
		return nil
	}
	apps := FilterAppsWithOptions(cat, FilterOptions{Arch: arch})
	byCat := map[string][]string{}
	for _, app := range apps {
		byCat[app.Category] = append(byCat[app.Category], app.ID)
	}

	var out []CategorySummary
	seen := map[string]bool{}
	appendCat := func(id string) {
		ids := byCat[id]
		if len(ids) == 0 {
			return
		}
		sort.Strings(ids)
		samples := ids
		if len(samples) > 5 {
			samples = samples[:5]
		}
		out = append(out, CategorySummary{
			ID:      id,
			Name:    catalog.CategoryChineseName(id),
			Count:   len(ids),
			Samples: samples,
		})
	}
	for _, id := range catalog.Categories() {
		appendCat(id)
		seen[id] = true
	}
	var extras []string
	for id := range byCat {
		if !seen[id] {
			extras = append(extras, id)
		}
	}
	sort.Strings(extras)
	for _, id := range extras {
		appendCat(id)
	}
	return out
}

// SuggestApps returns up to limit closest catalog apps for a mistyped or
// approximate app ID / display name (e.g. "code-server" -> "vscode").
func SuggestApps(cat *catalog.Catalog, query string, limit int) []catalog.App {
	if cat == nil || limit <= 0 {
		return nil
	}
	raw := strings.ToLower(strings.TrimSpace(query))
	if raw == "" {
		return nil
	}
	normQuery := compactIdent(raw)

	type scored struct {
		app   catalog.App
		score int
	}
	var matches []scored
	for _, app := range cat.List() {
		id := strings.ToLower(app.ID)
		name := strings.ToLower(app.Name)
		normID := compactIdent(id)
		normName := compactIdent(name)

		score := 0
		switch {
		case id == raw || normID == normQuery || name == raw || normName == normQuery:
			score = 100
		case strings.HasPrefix(id, raw) || strings.HasPrefix(name, raw) || (normQuery != "" && strings.HasPrefix(normID, normQuery)):
			score = 85
		case strings.Contains(id, raw) || strings.Contains(name, raw) || (normQuery != "" && (strings.Contains(normID, normQuery) || strings.Contains(normName, normQuery))):
			score = 72
		default:
			for _, tag := range app.Tags {
				t := strings.ToLower(tag)
				if t == raw {
					score = 78
					break
				}
				if strings.Contains(t, raw) {
					score = maxInt(score, 62)
				}
			}
			if score == 0 && len(raw) >= 3 {
				maxDist := 2
				if len(raw) >= 8 {
					maxDist = 3
				}
				if d := editDistance(id, raw); d <= maxDist {
					score = 55 - d*8
				} else if normQuery != "" && len(normQuery) >= 3 {
					if d := editDistance(normID, normQuery); d <= maxDist {
						score = 52 - d*8
					}
				}
			}
			if score == 0 && len([]rune(raw)) >= 2 && strings.Contains(strings.ToLower(app.Description), raw) {
				score = 35
			}
		}
		if score > 0 {
			matches = append(matches, scored{app: app, score: score})
		}
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].app.ID < matches[j].app.ID
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}
	out := make([]catalog.App, len(matches))
	for i, m := range matches {
		out[i] = m.app
	}
	return out
}

// FormatNotFoundError builds a user-friendly not-found error with closest app
// ID suggestions when available.
func FormatNotFoundError(cat *catalog.Catalog, appID string) error {
	suggestions := SuggestApps(cat, appID, 4)
	if len(suggestions) == 0 {
		return fmt.Errorf("未找到应用 %q（运行 `1nas-tools app list` 查看全部应用，或 `1nas-tools app list --categories` 按分类浏览）", appID)
	}
	parts := make([]string, 0, len(suggestions))
	for _, s := range suggestions {
		parts = append(parts, fmt.Sprintf("%s (%s)", s.ID, s.Name))
	}
	return fmt.Errorf("未找到应用 %q。你可能想找：%s；或运行 `1nas-tools app list --search %s` 搜索", appID, strings.Join(parts, "、"), appID)
}

func matchesCategory(appCat, wantCat string) bool {
	if strings.ToLower(appCat) == wantCat {
		return true
	}
	cn := strings.ToLower(catalog.CategoryChineseName(appCat))
	return cn == wantCat || strings.Contains(cn, wantCat)
}

func supportsArch(arches []string, wantArch string) bool {
	if len(arches) == 0 {
		return true
	}
	for _, a := range arches {
		if NormalizeArch(a) == wantArch {
			return true
		}
	}
	return false
}

func matchesAllTokens(app catalog.App, tokens []string) bool {
	haystack := strings.ToLower(strings.Join([]string{
		app.ID,
		app.Name,
		app.Description,
		app.Category,
		catalog.CategoryChineseName(app.Category),
		strings.Join(app.Tags, " "),
	}, " "))
	for _, tok := range tokens {
		if !strings.Contains(haystack, tok) {
			return false
		}
	}
	return true
}

func compactIdent(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func editDistance(a, b string) int {
	ra := []rune(a)
	rb := []rune(b)
	na, nb := len(ra), len(rb)
	if na == 0 {
		return nb
	}
	if nb == 0 {
		return na
	}
	prev := make([]int, nb+1)
	curr := make([]int, nb+1)
	for j := 0; j <= nb; j++ {
		prev[j] = j
	}
	for i := 1; i <= na; i++ {
		curr[0] = i
		for j := 1; j <= nb; j++ {
			cost := 0
			if ra[i-1] != rb[j-1] {
				cost = 1
			}
			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost
			m := del
			if ins < m {
				m = ins
			}
			if sub < m {
				m = sub
			}
			curr[j] = m
		}
		prev, curr = curr, prev
	}
	return prev[nb]
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
