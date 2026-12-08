package main

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
)

// cliTheme renders consistent brand headers, rounded section rails, semantic
// badges, and colors for `1nas-tools app`. Color is automatically enabled only
// when writing to an interactive terminal (unless overridden by FORCE_COLOR /
// CLICOLOR_FORCE or disabled via NO_COLOR / TERM=dumb).
type cliTheme struct {
	color bool
}

func newCLITheme(w io.Writer) cliTheme {
	if os.Getenv("NO_COLOR") != "" {
		return cliTheme{color: false}
	}
	if fc := strings.TrimSpace(os.Getenv("FORCE_COLOR")); fc != "" && fc != "0" {
		return cliTheme{color: true}
	}
	if cf := strings.TrimSpace(os.Getenv("CLICOLOR_FORCE")); cf != "" && cf != "0" {
		return cliTheme{color: true}
	}
	if strings.EqualFold(os.Getenv("TERM"), "dumb") {
		return cliTheme{color: false}
	}
	return cliTheme{color: isInteractiveWriter(w)}
}

func isInteractiveWriter(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil || (info.Mode()&os.ModeCharDevice) == 0 {
		return false
	}
	if devNull, err := os.Stat(os.DevNull); err == nil && os.SameFile(info, devNull) {
		return false
	}
	return true
}

func (t cliTheme) wrap(code, text string) string {
	if !t.color || text == "" {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

func (t cliTheme) bold(s string) string      { return t.wrap("1", s) }
func (t cliTheme) dim(s string) string       { return t.wrap("2", s) }
func (t cliTheme) cyan(s string) string      { return t.wrap("36", s) }
func (t cliTheme) boldCyan(s string) string  { return t.wrap("1;36", s) }
func (t cliTheme) blue(s string) string      { return t.wrap("34", s) }
func (t cliTheme) boldBlue(s string) string  { return t.wrap("1;34", s) }
func (t cliTheme) green(s string) string     { return t.wrap("32", s) }
func (t cliTheme) boldGreen(s string) string { return t.wrap("1;32", s) }
func (t cliTheme) yellow(s string) string    { return t.wrap("33", s) }
func (t cliTheme) boldYellow(s string) string {
	return t.wrap("1;33", s)
}
func (t cliTheme) red(s string) string     { return t.wrap("31", s) }
func (t cliTheme) boldRed(s string) string { return t.wrap("1;31", s) }
func (t cliTheme) border(s string) string  { return t.dim(s) }

func (t cliTheme) badgeInfo(s string) string { return t.cyan("[" + s + "]") }
func (t cliTheme) badgeOK(s string) string   { return t.green("[" + s + "]") }
func (t cliTheme) badgeWarn(s string) string { return t.yellow("[" + s + "]") }
func (t cliTheme) badgeErr(s string) string  { return t.boldRed("[" + s + "]") }
func (t cliTheme) keyCap(s string) string    { return t.boldCyan("[" + s + "]") }

// printBrandBanner renders the 1NAS-TOOLS ASCII logo and concise tagline.
func printBrandBanner(w io.Writer, subtitle string) {
	t := newCLITheme(w)
	type logoRow struct {
		left  string
		dash  string
		right string
	}
	rows := []logoRow{
		{left: "  ▄█  █▄  █  ▄▀▄  ▄▀▀", dash: "     ", right: " ▀█▀  ▄▀▄  ▄▀▄  █    ▄▀▀"},
		{left: "   █  █ ▀▄█  █▀█  ▀▀▄", dash: "  ━━ ", right: "  █   █ █  █ █  █    ▀▀▄"},
		{left: "  ▄█▄ █   █  █ █  ▄▄▀", dash: "     ", right: "  █   ▀▄▀  ▀▄▀  █▄▄  ▄▄▀"},
	}
	fmt.Fprintln(w)
	for _, r := range rows {
		fmt.Fprintf(w, "%s%s%s\n", t.boldCyan(r.left), t.dim(r.dash), t.boldBlue(r.right))
	}
	meta := "1NAS-TOOLS"
	if v := strings.TrimSpace(version); v != "" {
		meta += " v" + v
	}
	if strings.TrimSpace(subtitle) != "" {
		meta += " · " + strings.TrimSpace(subtitle)
	}
	fmt.Fprintf(w, "  %s\n", t.dim(meta))
}

const cardRuleWidth = 62

// cardTop prints an open-right rounded card header: `╭─ <title> ─────────`.
func (t cliTheme) cardTop(w io.Writer, title string) {
	prefix := "╭─ "
	suffix := " "
	used := 3 + displayWidth(title) + 1
	fill := cardRuleWidth - used
	if fill < 4 {
		fill = 4
	}
	fmt.Fprintf(w, "%s%s%s\n",
		t.border(prefix),
		t.bold(title),
		t.border(suffix+strings.Repeat("─", fill)),
	)
}

// cardTopOK prints a green-accented card header for completed actions.
func (t cliTheme) cardTopOK(w io.Writer, title string) {
	prefix := "╭─ "
	mark := "✓ "
	suffix := " "
	used := 3 + 2 + displayWidth(title) + 1
	fill := cardRuleWidth - used
	if fill < 4 {
		fill = 4
	}
	fmt.Fprintf(w, "%s%s%s%s\n",
		t.green(prefix),
		t.boldGreen(mark+title),
		t.green(suffix),
		t.border(strings.Repeat("─", fill)),
	)
}

// cardDivider prints a horizontal divider inside a card, optionally labeled.
func (t cliTheme) cardDivider(w io.Writer, label string) {
	if strings.TrimSpace(label) == "" {
		fmt.Fprintln(w, t.border("├"+strings.Repeat("─", cardRuleWidth-1)))
		return
	}
	used := 3 + displayWidth(label) + 1
	fill := cardRuleWidth - used
	if fill < 4 {
		fill = 4
	}
	fmt.Fprintf(w, "%s%s%s\n",
		t.border("├─ "),
		t.dim(label),
		t.border(" "+strings.Repeat("─", fill)),
	)
}

// cardBottom prints the closing bottom rail of a card.
func (t cliTheme) cardBottom(w io.Writer) {
	fmt.Fprintln(w, t.border("╰"+strings.Repeat("─", cardRuleWidth-1)))
}

// cardLine prints one line prefixed with the subtle left rail `│ `.
func (t cliTheme) cardLine(w io.Writer, format string, args ...any) {
	fmt.Fprintf(w, "%s%s\n", t.border("│ "), fmt.Sprintf(format, args...))
}

// subSectionHeader prints a lightweight section title inside interactive sub-menus.
func (t cliTheme) subSectionHeader(w io.Writer, title string) {
	used := 3 + displayWidth(title) + 1
	fill := 44 - used
	if fill < 4 {
		fill = 4
	}
	fmt.Fprintf(w, "\n%s%s%s\n",
		t.border("┌─ "),
		t.boldCyan(title),
		t.border(" "+strings.Repeat("─", fill)),
	)
}

func (t cliTheme) promptMark() string {
	return t.boldCyan("❯ ")
}

func (t cliTheme) stepPrefix() string {
	return t.boldCyan("▸ ")
}

func (t cliTheme) treeBranch(isLast bool) string {
	if isLast {
		return t.dim("└─ ")
	}
	return t.dim("├─ ")
}

// displayWidth estimates terminal cell width for ASCII and common CJK runes.
func displayWidth(s string) int {
	width := 0
	for _, r := range s {
		if isWideRune(r) {
			width += 2
		} else {
			width++
		}
	}
	return width
}

func isWideRune(r rune) bool {
	return (r >= 0x1100 && r <= 0x115F) ||
		(r >= 0x2E80 && r <= 0xA4CF && r != 0x303F) ||
		(r >= 0xAC00 && r <= 0xD7A3) ||
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0xFE10 && r <= 0xFE6F) ||
		(r >= 0xFF00 && r <= 0xFF60) ||
		(r >= 0xFFE0 && r <= 0xFFE6)
}

// padRightDisplay pads s with spaces so its estimated terminal cell width is at
// least targetWidth (properly handling CJK double-width characters).
func padRightDisplay(s string, targetWidth int) string {
	w := displayWidth(s)
	if w >= targetWidth {
		return s
	}
	return s + strings.Repeat(" ", targetWidth-w)
}

var (
	dockerLayerColonPattern = regexp.MustCompile(`^([0-9a-f]{6,12}):\s*(.+)$`)
	dockerLayerSpacePattern = regexp.MustCompile(`^([0-9a-f]{6,12})\s+(Pulling fs layer|Waiting|Downloading|Verifying Checksum|Download complete|Extracting|Pull complete|Already exists)\b(.*)$`)
	spinnerFrames           = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
)

type deployLogSink interface {
	Log(level, line string)
}

// cliDeployProgress renders structured multi-step deployment progress and
// collapses noisy Docker pull layer spam into a single sleek status line.
type cliDeployProgress struct {
	mu           sync.Mutex
	w            io.Writer
	t            cliTheme
	tty          bool
	inlineStep   bool
	inlineStatus bool
	stepHadLogs  bool
	spinIdx      int
	layers       map[string]string
}

func newDeployProgress(w io.Writer) *cliDeployProgress {
	return &cliDeployProgress{
		w:      w,
		t:      newCLITheme(w),
		tty:    isInteractiveWriter(w),
		layers: map[string]string{},
	}
}

func (p *cliDeployProgress) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.clearInlineLocked()
	return p.w.Write(b)
}

func (p *cliDeployProgress) OnStep(step, total int, title string, done bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !done {
		p.clearInlineLocked()
		p.layers = map[string]string{}
		p.stepHadLogs = false
		label := fmt.Sprintf("  %s %s ...", p.t.dim(fmt.Sprintf("[%d/%d]", step, total)), title)
		if p.tty {
			fmt.Fprint(p.w, label)
			p.inlineStep = true
		} else {
			fmt.Fprintln(p.w, label)
		}
		return
	}

	// Step finished: finalize any aggregated layer status cleanly.
	if len(p.layers) > 0 {
		totalLayers := len(p.layers)
		doneLayers := p.countLayersLocked("done")
		p.clearInlineLocked()
		if err == nil {
			fmt.Fprintf(p.w, "        %s %s\n", p.t.dim("│"), p.t.green(fmt.Sprintf("✓ 镜像层就绪 (%d/%d 层)", doneLayers, totalLayers)))
			p.stepHadLogs = true
		}
		p.layers = map[string]string{}
	}

	if err != nil {
		if p.inlineStep && p.tty {
			fmt.Fprintf(p.w, "\r\x1b[2K  %s %s %s\n", p.t.boldRed("✗"), p.t.dim(fmt.Sprintf("[%d/%d]", step, total)), p.t.red(title))
			p.inlineStep = false
		} else {
			p.clearInlineLocked()
			fmt.Fprintf(p.w, "  %s %s %s\n", p.t.boldRed("✗"), p.t.dim(fmt.Sprintf("[%d/%d]", step, total)), p.t.red(title))
		}
		return
	}

	if p.inlineStep && !p.stepHadLogs && p.tty {
		fmt.Fprintf(p.w, "\r\x1b[2K  %s %s %s\n", p.t.boldGreen("✓"), p.t.dim(fmt.Sprintf("[%d/%d]", step, total)), title)
		p.inlineStep = false
	} else {
		p.clearInlineLocked()
		fmt.Fprintf(p.w, "  %s %s %s\n", p.t.boldGreen("✓"), p.t.dim(fmt.Sprintf("[%d/%d]", step, total)), title)
	}
}

func (p *cliDeployProgress) Log(level, raw string) {
	if strings.EqualFold(level, "debug") {
		return
	}
	line := strings.TrimSpace(raw)
	if line == "" {
		return
	}
	// Strip noisy Docker internal housekeeping lines.
	if strings.HasPrefix(line, "Untagged:") ||
		strings.HasPrefix(line, "Deleted:") ||
		strings.HasPrefix(line, "Digest: sha256:") {
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	// Aggregate Docker pull layer lines instead of flooding the terminal.
	if id, state, ok := parseDockerLayerLine(line); ok {
		p.ensureStepNewlineLocked()
		p.layers[id] = state
		p.stepHadLogs = true
		if p.tty {
			p.renderLayerInlineLocked()
		}
		return
	}

	p.ensureStepNewlineLocked()
	p.clearInlineLocked()
	p.stepHadLogs = true

	rail := "        " + p.t.dim("│") + " "
	switch strings.ToLower(level) {
	case "warn", "warning":
		fmt.Fprintf(p.w, "%s%s %s\n", rail, p.t.yellow("⚠"), line)
		return
	case "error":
		fmt.Fprintf(p.w, "%s%s %s\n", rail, p.t.boldRed("✗"), p.t.red(line))
		return
	}

	if rest, ok := strings.CutPrefix(line, "Status: Downloaded newer image for "); ok {
		fmt.Fprintf(p.w, "%s%s %s\n", rail, p.t.green("✓"), "已下载镜像 "+p.t.cyan(rest))
		return
	}
	if rest, ok := strings.CutPrefix(line, "Status: Image is up to date for "); ok {
		fmt.Fprintf(p.w, "%s%s %s\n", rail, p.t.green("✓"), "本地镜像已是最新 "+p.t.cyan(rest))
		return
	}
	if strings.Contains(line, ": Pulling from ") {
		fmt.Fprintf(p.w, "%s%s %s\n", rail, p.t.cyan("•"), p.t.dim("拉取 "+line))
		return
	}
	fmt.Fprintf(p.w, "%s%s %s\n", rail, p.t.dim("•"), p.t.dim(line))
}

func (p *cliDeployProgress) ensureStepNewlineLocked() {
	if p.inlineStep {
		fmt.Fprintln(p.w)
		p.inlineStep = false
	}
}

func (p *cliDeployProgress) clearInlineLocked() {
	if p.inlineStatus && p.tty {
		fmt.Fprint(p.w, "\r\x1b[2K")
		p.inlineStatus = false
	}
}

func (p *cliDeployProgress) renderLayerInlineLocked() {
	frame := spinnerFrames[p.spinIdx%len(spinnerFrames)]
	p.spinIdx++
	total := len(p.layers)
	done := p.countLayersLocked("done")
	extracting := p.countLayersLocked("extracting")
	downloading := p.countLayersLocked("downloading")
	waiting := total - done - extracting - downloading

	var details []string
	if downloading > 0 {
		details = append(details, fmt.Sprintf("下载中 %d", downloading))
	}
	if extracting > 0 {
		details = append(details, fmt.Sprintf("解压中 %d", extracting))
	}
	if waiting > 0 {
		details = append(details, fmt.Sprintf("等待 %d", waiting))
	}
	suffix := ""
	if len(details) > 0 {
		suffix = " " + p.t.dim("（"+strings.Join(details, " · ")+"）")
	}
	fmt.Fprintf(p.w, "\r\x1b[2K        %s %s 拉取镜像层: %s/%d 已完成%s",
		p.t.dim("│"),
		p.t.boldCyan(frame),
		p.t.boldGreen(fmt.Sprintf("%d", done)),
		total,
		suffix,
	)
	p.inlineStatus = true
}

func (p *cliDeployProgress) countLayersLocked(state string) int {
	n := 0
	for _, s := range p.layers {
		if s == state {
			n++
		}
	}
	return n
}

func parseDockerLayerLine(line string) (id string, state string, ok bool) {
	var status string
	if m := dockerLayerColonPattern.FindStringSubmatch(line); len(m) == 3 {
		id, status = m[1], strings.TrimSpace(m[2])
	} else if m := dockerLayerSpacePattern.FindStringSubmatch(line); len(m) >= 3 {
		id, status = m[1], strings.TrimSpace(m[2])
	} else {
		return "", "", false
	}
	lower := strings.ToLower(status)
	switch {
	case strings.HasPrefix(lower, "pull complete"), strings.HasPrefix(lower, "already exists"):
		return id, "done", true
	case strings.HasPrefix(lower, "extracting"):
		return id, "extracting", true
	case strings.HasPrefix(lower, "downloading"), strings.HasPrefix(lower, "download complete"), strings.HasPrefix(lower, "verifying checksum"):
		return id, "downloading", true
	case strings.HasPrefix(lower, "pulling fs layer"), strings.HasPrefix(lower, "waiting"):
		return id, "pulling", true
	default:
		return "", "", false
	}
}
