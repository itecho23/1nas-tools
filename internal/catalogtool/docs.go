package catalogtool

import (
	"fmt"
	"sort"
	"strings"

	"github.com/itecho23/1nas-tools/internal/catalog"
)

const (
	// DefaultRepo is the canonical GitHub repository slug used in generated links
	// and one-liner CLI install commands.
	DefaultRepo = "itecho23/1nas-tools"

	// ReadmeIndexStartMarker and ReadmeIndexEndMarker delimit the auto-generated
	// full-catalog quick index block inside README.md.
	ReadmeIndexStartMarker = "<!-- CATALOG_INDEX:START -->"
	ReadmeIndexEndMarker   = "<!-- CATALOG_INDEX:END -->"
)

var categoryLongNames = map[string]string{
	"media":        "影音娱乐",
	"downloads":    "下载工具",
	"network":      "网络与代理",
	"storage":      "存储网盘",
	"productivity": "效率办公",
	"monitoring":   "监控运维",
	"automation":   "AI 与自动化",
	"home":         "智能家居与生活",
	"security":     "安全与密钥",
	"tools":        "实用工具",
}

// CategoryLongName returns the descriptive Chinese heading for a category ID.
func CategoryLongName(id string) string {
	if name, ok := categoryLongNames[id]; ok {
		return name
	}
	return catalog.CategoryChineseName(id)
}

// PagesBaseURL builds the GitHub Pages URL for a repository slug ("owner/repo").
func PagesBaseURL(repo string) string {
	repo = strings.Trim(strings.TrimSpace(repo), "/")
	if repo == "" {
		repo = DefaultRepo
	}
	parts := strings.SplitN(repo, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "https://itecho23.github.io/1nas-tools/"
	}
	return fmt.Sprintf("https://%s.github.io/%s/", strings.ToLower(parts[0]), parts[1])
}

// RawAppScriptURL returns the raw GitHub URL for deploy/app.sh.
func RawAppScriptURL(repo string) string {
	repo = strings.Trim(strings.TrimSpace(repo), "/")
	if repo == "" {
		repo = DefaultRepo
	}
	return fmt.Sprintf("https://raw.githubusercontent.com/%s/main/deploy/app.sh", repo)
}

// GroupAppsByCategory groups all apps into ordered category buckets.
func GroupAppsByCategory(cat *catalog.Catalog) []CategoryGroup {
	if cat == nil {
		return nil
	}
	byCat := map[string][]catalog.App{}
	for _, app := range cat.List() {
		byCat[app.Category] = append(byCat[app.Category], app)
	}
	var groups []CategoryGroup
	seen := map[string]bool{}
	for _, id := range catalog.Categories() {
		apps := byCat[id]
		if len(apps) == 0 {
			continue
		}
		sort.Slice(apps, func(i, j int) bool { return apps[i].ID < apps[j].ID })
		groups = append(groups, CategoryGroup{
			ID:   id,
			Name: CategoryLongName(id),
			Apps: apps,
		})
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
		apps := byCat[id]
		sort.Slice(apps, func(i, j int) bool { return apps[i].ID < apps[j].ID })
		groups = append(groups, CategoryGroup{
			ID:   id,
			Name: CategoryLongName(id),
			Apps: apps,
		})
	}
	return groups
}

// CategoryGroup is one ordered category bucket of apps.
type CategoryGroup struct {
	ID   string
	Name string
	Apps []catalog.App
}

// RenderAppsMarkdown generates catalog/APPS.md listing every app in the catalog
// with icons, CLI IDs, ports, architecture/memory requirements, and descriptions.
func RenderAppsMarkdown(cat *catalog.Catalog, repo string) string {
	if repo == "" {
		repo = DefaultRepo
	}
	groups := GroupAppsByCategory(cat)
	pagesURL := PagesBaseURL(repo)
	appShURL := RawAppScriptURL(repo)

	var b strings.Builder
	fmt.Fprintf(&b, "# 1NAS-TOOLS 完整应用目录（%d 款）\n\n", cat.Count())
	fmt.Fprintf(&b, "> 目录版本：`%s` · 共 **%d 大分类、%d 款**开箱即用的 Docker Compose 应用。  \n", cat.Version, len(groups), cat.Count())
	fmt.Fprintf(&b, "> 想按关键词/架构交互式筛选并一键复制部署命令？可访问 [**在线应用目录（GitHub Pages）**](%s)；返回项目首页见 [**README.md**](../README.md)，模板规范与图标许可见 [**catalog/README.md**](README.md)。\n\n", pagesURL)

	b.WriteString("## 无面板一键部署用法\n\n")
	b.WriteString("下表第二列 **`CLI ID`** 即为无面板单应用 CLI 使用的 `<应用ID>`（标注 `⚠️` 的应用包含高权限声明，交互确认或加 `-y` 即可）：\n\n")
	b.WriteString("```bash\n")
	b.WriteString("# 查看应用端口、挂载目录、环境变量与权限风险\n")
	fmt.Fprintf(&b, "curl -fsSL %s | sh -s -- info <应用ID>\n\n", appShURL)
	b.WriteString("# 无需部署 1NAS-TOOLS 面板，直接独立启动单个应用（自动处理端口冲突与随机密钥）\n")
	fmt.Fprintf(&b, "curl -fsSL %s | sh -s -- up <应用ID> --dir /srv/<应用ID>\n\n", appShURL)
	b.WriteString("# 在终端中按本机架构或关键词筛选可安装应用\n")
	fmt.Fprintf(&b, "curl -fsSL %s | sh -s -- list --arch auto\n", appShURL)
	b.WriteString("```\n\n")

	b.WriteString("## 分类导航\n\n")
	navParts := make([]string, 0, len(groups))
	for _, g := range groups {
		navParts = append(navParts, fmt.Sprintf("[%s (%d)](#cat-%s)", g.Name, len(g.Apps), g.ID))
	}
	b.WriteString(strings.Join(navParts, " · "))
	b.WriteString("\n\n---\n\n")

	for _, g := range groups {
		fmt.Fprintf(&b, "<a id=\"cat-%s\"></a>\n\n", g.ID)
		fmt.Fprintf(&b, "## %s（`%s` · %d 款）\n\n", g.Name, g.ID, len(g.Apps))
		b.WriteString("| 应用 | CLI ID | 版本 | 默认端口 | 架构 / 内存 | 简介 |\n")
		b.WriteString("| --- | --- | --- | --- | --- | --- |\n")
		for _, app := range g.Apps {
			nameCell := formatAppNameCell(app)
			idCell := fmt.Sprintf("`%s`", app.ID)
			if len(app.Risks) > 0 {
				idCell += " ⚠️"
			}
			verCell := fmt.Sprintf("`%s`", escapeMDCell(app.Version))
			portCell := formatAppPorts(app.Ports)
			reqCell := formatArchAndMem(app.Arch, app.MinMemoryMB)
			descCell := escapeMDCell(app.Description)
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s |\n", nameCell, idCell, verCell, portCell, reqCell, descCell)
		}
		b.WriteString("\n")
	}

	b.WriteString("---\n\n")
	b.WriteString("> 本清单由 `go run ./cmd/catalogctl docs` 根据 `catalog/apps/*/app.yaml` 自动生成，请勿手工编辑。\n")
	return b.String()
}

// RenderReadmeIndexBlock generates the collapsible full-catalog index embedded
// inside README.md between ReadmeIndexStartMarker and ReadmeIndexEndMarker.
func RenderReadmeIndexBlock(cat *catalog.Catalog, repo string) string {
	if repo == "" {
		repo = DefaultRepo
	}
	groups := GroupAppsByCategory(cat)
	pagesURL := PagesBaseURL(repo)
	appShURL := RawAppScriptURL(repo)

	var b strings.Builder
	b.WriteString("<details>\n")
	fmt.Fprintf(&b, "<summary><b>展开查看全部 %d 款内置应用与无面板 CLI 安装 ID（支持页面 Ctrl+F 搜索）</b></summary>\n\n", cat.Count())
	fmt.Fprintf(&b, "> 复制括号内的 `CLI ID` 即可无面板一键部署：`curl -fsSL %s | sh -s -- up <CLI ID>`  \n", appShURL)
	fmt.Fprintf(&b, "> 查看含图标、端口、支持架构、内存要求与中文简介的完整清单：[**catalog/APPS.md**](catalog/APPS.md) · [**在线应用目录（支持筛选与复制命令）**](%s)\n\n", pagesURL)
	b.WriteString("| 分类 | 应用名称（`CLI ID`） |\n")
	b.WriteString("| --- | --- |\n")
	for _, g := range groups {
		items := make([]string, 0, len(g.Apps))
		for _, app := range g.Apps {
			items = append(items, fmt.Sprintf("%s (`%s`)", escapeMDCell(app.Name), app.ID))
		}
		fmt.Fprintf(&b, "| **%s**<br><sub>`%s` · %d 款</sub> | %s |\n", g.Name, g.ID, len(g.Apps), strings.Join(items, " · "))
	}
	b.WriteString("\n</details>\n")
	return b.String()
}

// UpdateMarkedBlock replaces the content strictly between startMarker and
// endMarker inside doc.
func UpdateMarkedBlock(doc, startMarker, endMarker, replacement string) (string, error) {
	startIdx := strings.Index(doc, startMarker)
	if startIdx < 0 {
		return "", fmt.Errorf("未找到起始标记 %s", startMarker)
	}
	afterStart := startIdx + len(startMarker)
	endIdx := strings.Index(doc[afterStart:], endMarker)
	if endIdx < 0 {
		return "", fmt.Errorf("未找到结束标记 %s", endMarker)
	}
	endAbs := afterStart + endIdx
	var b strings.Builder
	b.WriteString(doc[:afterStart])
	b.WriteString("\n")
	b.WriteString(strings.TrimRight(replacement, "\n"))
	b.WriteString("\n")
	b.WriteString(doc[endAbs:])
	return b.String(), nil
}

func formatAppNameCell(app catalog.App) string {
	icon := fmt.Sprintf(`<img src="apps/%s/icon.svg" width="20" height="20" align="absmiddle">`, app.ID)
	label := escapeMDCell(app.Name)
	src := strings.TrimSpace(app.Source)
	if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
		return fmt.Sprintf("%s [**%s**](%s)", icon, label, src)
	}
	return fmt.Sprintf("%s **%s**", icon, label)
}

func formatAppPorts(ports map[string]catalog.Port) string {
	if len(ports) == 0 {
		return "—"
	}
	keys := make([]string, 0, len(ports))
	for k := range ports {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var list []string
	for _, k := range keys {
		p := ports[k]
		if !p.Show && len(ports) > 1 {
			continue
		}
		n := p.Prefer
		if n <= 0 {
			n = p.Container
		}
		if n > 0 {
			list = append(list, fmt.Sprintf("`%d`", n))
		}
	}
	if len(list) == 0 {
		for _, k := range keys {
			p := ports[k]
			n := p.Prefer
			if n <= 0 {
				n = p.Container
			}
			if n > 0 {
				list = append(list, fmt.Sprintf("`%d`", n))
			}
		}
	}
	if len(list) == 0 {
		return "—"
	}
	return strings.Join(list, " ")
}

func formatArchAndMem(arch []string, minMemMB int) string {
	archStr := "通用"
	if len(arch) > 0 {
		archStr = strings.Join(arch, "/")
	}
	if minMemMB <= 0 {
		return archStr
	}
	if minMemMB >= 1024 && minMemMB%1024 == 0 {
		return fmt.Sprintf("%s · ≥%dG", archStr, minMemMB/1024)
	}
	return fmt.Sprintf("%s · ≥%dM", archStr, minMemMB)
}

func escapeMDCell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "|", `\|`)
	return strings.TrimSpace(s)
}
