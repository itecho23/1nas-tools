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
	tty   bool
}

func newCLITheme(w io.Writer) cliTheme {
	tty := isInteractiveWriter(w)
	if os.Getenv("NO_COLOR") != "" {
		return cliTheme{color: false, tty: tty}
	}
	if fc := strings.TrimSpace(os.Getenv("FORCE_COLOR")); fc != "" && fc != "0" {
		return cliTheme{color: true, tty: tty}
	}
	if cf := strings.TrimSpace(os.Getenv("CLICOLOR_FORCE")); cf != "" && cf != "0" {
		return cliTheme{color: true, tty: tty}
	}
	if strings.EqualFold(os.Getenv("TERM"), "dumb") {
		return cliTheme{color: false, tty: false}
	}
	return cliTheme{color: tty, tty: tty}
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

func (t cliTheme) canClearScreen() bool {
	return t.tty && !strings.EqualFold(os.Getenv("TERM"), "dumb") && os.Getenv("NAS_TOOLS_NO_CLEAR") == ""
}

// clearScreen resets the terminal viewport so each wizard step or deploy screen
// renders cleanly from the top with the 1NAS-TOOLS logo anchored above.
func (t cliTheme) clearScreen(w io.Writer) {
	if !t.canClearScreen() {
		return
	}
	fmt.Fprint(w, "\x1b[2J\x1b[H")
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

// printWizardStepBar renders a crisp step progression strip below the logo.
// activeStep is 1-based; completed steps show ✓, active shows ●, upcoming show ○.
func (t cliTheme) printWizardStepBar(w io.Writer, steps []string, activeStep int) {
	parts := make([]string, 0, len(steps))
	for i, name := range steps {
		idx := i + 1
		switch {
		case idx < activeStep:
			parts = append(parts, t.green(fmt.Sprintf("✓ %d.%s", idx, name)))
		case idx == activeStep:
			parts = append(parts, t.boldCyan(fmt.Sprintf("● %d.%s", idx, name)))
		default:
			parts = append(parts, t.dim(fmt.Sprintf("○ %d.%s", idx, name)))
		}
	}
	fmt.Fprintf(w, "\n  %s\n", strings.Join(parts, t.dim("  ›  ")))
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
	mirrorViaPattern        = regexp.MustCompile(`^(?:通过|已通过)\s+([^\s]+)\s+拉取`)
	spinnerFrames           = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
)

type deployLogSink interface {
	Log(level, line string)
}

// cliDeployProgress renders a compact, distraction-free stepped deployment
// progress view. In a TTY, each step updates a single live line in place and
// collapses cleanly to `✓ [i/N] <title>` on completion; warnings/errors always
// remain visible.
type cliDeployProgress struct {
	mu           sync.Mutex
	w            io.Writer
	t            cliTheme
	tty          bool
	curStep      int
	curTotal     int
	curTitle     string
	curDetail    string
	mirrorHost   string
	inlineActive bool
	spinIdx      int
	layers       map[string]string
}

func newDeployProgress(w io.Writer) *cliDeployProgress {
	t := newCLITheme(w)
	return &cliDeployProgress{
		w:      w,
		t:      t,
		tty:    t.tty,
		layers: map[string]string{},
	}
}

func (p *cliDeployProgress) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.breakInlineLocked()
	return p.w.Write(b)
}

func (p *cliDeployProgress) OnStep(step, total int, title string, done bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !done {
		p.breakInlineLocked()
		p.curStep = step
		p.curTotal = total
		p.curTitle = title
		p.curDetail = ""
		p.mirrorHost = ""
		p.layers = map[string]string{}
		if p.tty {
			p.renderActiveStepLocked()
		} else {
			fmt.Fprintf(p.w, "  %s %s ...\n", p.t.dim(fmt.Sprintf("[%d/%d]", step, total)), title)
		}
		return
	}

	stepTag := p.t.dim(fmt.Sprintf("[%d/%d]", step, total))
	note := ""
	if err == nil && p.mirrorHost != "" {
		note = " " + p.t.dim("(镜像加速: "+p.mirrorHost+")")
	}

	if err != nil {
		if p.tty && p.inlineActive {
			fmt.Fprintf(p.w, "\r\x1b[2K  %s %s %s\n", p.t.boldRed("✗"), stepTag, p.t.red(title))
			p.inlineActive = false
		} else {
			fmt.Fprintf(p.w, "  %s %s %s\n", p.t.boldRed("✗"), stepTag, p.t.red(title))
		}
		return
	}

	if p.tty && p.inlineActive {
		fmt.Fprintf(p.w, "\r\x1b[2K  %s %s %s%s\n", p.t.boldGreen("✓"), stepTag, title, note)
		p.inlineActive = false
	} else {
		fmt.Fprintf(p.w, "  %s %s %s%s\n", p.t.boldGreen("✓"), stepTag, title, note)
	}
	p.layers = map[string]string{}
	p.curDetail = ""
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

	// Record mirror host cleanly without printing 5 separate mirror lines.
	if m := mirrorViaPattern.FindStringSubmatch(line); len(m) == 2 {
		p.mirrorHost = m[1]
		p.curDetail = "通过 " + m[1]
		if p.tty && p.curStep > 0 {
			p.renderActiveStepLocked()
		}
		return
	}
	if strings.HasPrefix(line, "Docker Hub 不可达") {
		p.curDetail = "切换国内镜像加速"
		if p.tty && p.curStep > 0 {
			p.renderActiveStepLocked()
		}
		return
	}

	// Aggregate Docker pull layer lines into the active step's single live line.
	if id, state, ok := parseDockerLayerLine(line); ok {
		p.layers[id] = state
		p.curDetail = p.formatLayerDetailLocked()
		if p.tty && p.curStep > 0 {
			p.renderActiveStepLocked()
		}
		return
	}

	// Warnings & errors are always surfaced cleanly.
	switch strings.ToLower(level) {
	case "warn", "warning":
		p.breakInlineLocked()
		fmt.Fprintf(p.w, "        %s %s\n", p.t.yellow("⚠"), line)
		if p.tty && p.curStep > 0 {
			p.renderActiveStepLocked()
		}
		return
	case "error":
		p.breakInlineLocked()
		fmt.Fprintf(p.w, "        %s %s\n", p.t.boldRed("✗"), p.t.red(line))
		return
	}

	// Update live step detail with concise status (compose up / docker pull).
	detail := summarizeDeployLogLine(line)
	if detail == "" {
		return
	}
	p.curDetail = detail
	if p.tty && p.curStep > 0 {
		p.renderActiveStepLocked()
	}
}

func (p *cliDeployProgress) renderActiveStepLocked() {
	frame := spinnerFrames[p.spinIdx%len(spinnerFrames)]
	p.spinIdx++
	detail := ""
	if p.curDetail != "" {
		detail = " " + p.t.dim("· "+p.curDetail)
	}
	fmt.Fprintf(p.w, "\r\x1b[2K  %s %s %s%s",
		p.t.boldCyan(frame),
		p.t.dim(fmt.Sprintf("[%d/%d]", p.curStep, p.curTotal)),
		p.curTitle,
		detail,
	)
	p.inlineActive = true
}

func (p *cliDeployProgress) breakInlineLocked() {
	if p.tty && p.inlineActive {
		fmt.Fprint(p.w, "\r\x1b[2K")
		p.inlineActive = false
	}
}

func (p *cliDeployProgress) formatLayerDetailLocked() string {
	total := len(p.layers)
	done := p.countLayersLocked("done")
	extracting := p.countLayersLocked("extracting")
	downloading := p.countLayersLocked("downloading")

	prefix := ""
	if p.mirrorHost != "" {
		prefix = p.mirrorHost + " · "
	}
	var active []string
	if downloading > 0 {
		active = append(active, fmt.Sprintf("下载 %d", downloading))
	}
	if extracting > 0 {
		active = append(active, fmt.Sprintf("解压 %d", extracting))
	}
	if len(active) > 0 {
		return fmt.Sprintf("%s%d/%d 层 (%s)", prefix, done, total, strings.Join(active, "/"))
	}
	return fmt.Sprintf("%s%d/%d 层", prefix, done, total)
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

func summarizeDeployLogLine(line string) string {
	if rest, ok := strings.CutPrefix(line, "Status: Downloaded newer image for "); ok {
		return "已下载 " + rest
	}
	if rest, ok := strings.CutPrefix(line, "Status: Image is up to date for "); ok {
		return "已是最新 " + rest
	}
	if strings.Contains(line, ": Pulling from ") {
		return "拉取镜像层..."
	}
	// Compose lifecycle lines: Network/Container Creating/Created/Starting/Started/Waiting/Healthy
	if strings.HasPrefix(line, "Container ") || strings.HasPrefix(line, "Network ") || strings.HasPrefix(line, "Volume ") {
		return line
	}
	return ""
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
