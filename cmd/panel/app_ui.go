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
// CLICOLOR_FORCE or disabled via NO_COLOR / TERM=dumb). When a 256-color or
// truecolor terminal is detected, a refined macOS-inspired slate/sky/emerald
// palette with paired high-contrast pill badges is used.
type cliTheme struct {
	color    bool
	color256 bool
	tty      bool
}

func newCLITheme(w io.Writer) cliTheme {
	tty := isInteractiveWriter(w)
	if os.Getenv("NO_COLOR") != "" {
		return cliTheme{color: false, color256: false, tty: tty}
	}
	if fc := strings.TrimSpace(os.Getenv("FORCE_COLOR")); fc != "" && fc != "0" {
		return cliTheme{color: true, color256: supports256Color(true), tty: tty}
	}
	if cf := strings.TrimSpace(os.Getenv("CLICOLOR_FORCE")); cf != "" && cf != "0" {
		return cliTheme{color: true, color256: supports256Color(true), tty: tty}
	}
	if strings.EqualFold(os.Getenv("TERM"), "dumb") {
		return cliTheme{color: false, color256: false, tty: false}
	}
	return cliTheme{color: tty, color256: tty && supports256Color(false), tty: tty}
}

func supports256Color(forced bool) bool {
	ct := strings.ToLower(strings.TrimSpace(os.Getenv("COLORTERM")))
	if strings.Contains(ct, "truecolor") || strings.Contains(ct, "24bit") {
		return true
	}
	term := strings.ToLower(strings.TrimSpace(os.Getenv("TERM")))
	for _, marker := range []string{"256color", "xterm", "tmux", "screen", "kitty", "alacritty", "wezterm", "iterm", "vt100"} {
		if strings.Contains(term, marker) {
			return true
		}
	}
	return forced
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

func (t cliTheme) wrap256(code256, code16, text string) string {
	if !t.color || text == "" {
		return text
	}
	if t.color256 {
		return "\x1b[" + code256 + "m" + text + "\x1b[0m"
	}
	return "\x1b[" + code16 + "m" + text + "\x1b[0m"
}

func (t cliTheme) bold(s string) string { return t.wrap("1", s) }
func (t cliTheme) dim(s string) string  { return t.wrap256("38;5;245", "2", s) }
func (t cliTheme) cyan(s string) string { return t.wrap256("38;5;75", "36", s) }
func (t cliTheme) boldCyan(s string) string {
	return t.wrap256("1;38;5;39", "1;36", s)
}
func (t cliTheme) brandMid(s string) string {
	return t.wrap256("1;38;5;75", "1;36", s)
}
func (t cliTheme) boldBlue(s string) string {
	return t.wrap256("1;38;5;111", "1;34", s)
}
func (t cliTheme) green(s string) string { return t.wrap256("38;5;78", "32", s) }
func (t cliTheme) boldGreen(s string) string {
	return t.wrap256("1;38;5;78", "1;32", s)
}
func (t cliTheme) yellow(s string) string { return t.wrap256("38;5;214", "33", s) }
func (t cliTheme) boldYellow(s string) string {
	return t.wrap256("1;38;5;214", "1;33", s)
}
func (t cliTheme) red(s string) string     { return t.wrap256("38;5;203", "31", s) }
func (t cliTheme) boldRed(s string) string { return t.wrap256("1;38;5;203", "1;31", s) }
func (t cliTheme) border(s string) string  { return t.wrap256("38;5;240", "2", s) }
func (t cliTheme) url(s string) string     { return t.wrap256("4;38;5;75", "4;36", s) }

// Semantic badges: crisp paired high-contrast pills on 256-color terminals,
// clean bracketed tags in plain/16-color output.
func (t cliTheme) badgeInfo(s string) string {
	if t.color && t.color256 {
		return "\x1b[48;5;24;38;5;195m " + s + " \x1b[0m"
	}
	return t.cyan("[" + s + "]")
}

func (t cliTheme) badgeOK(s string) string {
	if t.color && t.color256 {
		return "\x1b[48;5;22;38;5;157m " + s + " \x1b[0m"
	}
	return t.green("[" + s + "]")
}

func (t cliTheme) badgeWarn(s string) string {
	if t.color && t.color256 {
		return "\x1b[48;5;94;38;5;229m " + s + " \x1b[0m"
	}
	return t.yellow("[" + s + "]")
}

func (t cliTheme) badgeErr(s string) string {
	if t.color && t.color256 {
		return "\x1b[1;48;5;88;38;5;224m " + s + " \x1b[0m"
	}
	return t.boldRed("[" + s + "]")
}

func (t cliTheme) badgeMuted(s string) string {
	if t.color && t.color256 {
		return "\x1b[48;5;238;38;5;250m " + s + " \x1b[0m"
	}
	return t.dim("[" + s + "]")
}

func (t cliTheme) keyCap(s string) string {
	if t.color && t.color256 {
		return "\x1b[1;38;5;39m[" + s + "]\x1b[0m"
	}
	return t.boldCyan("[" + s + "]")
}

func (t cliTheme) keyLegend(key, label string, accent string) string {
	var k string
	switch accent {
	case "green":
		k = t.boldGreen("[" + key + "]")
	case "red":
		k = t.boldRed("[" + key + "]")
	case "cyan":
		k = t.boldCyan("[" + key + "]")
	default:
		k = t.dim("[" + key + "]")
	}
	if accent == "dim" {
		return k + " " + t.dim(label)
	}
	return k + " " + label
}

const (
	uiMargin      = "  "
	cardRuleWidth = 64
	cardBodyWidth = 58
)

// printBrandBanner renders the 1NAS-TOOLS ASCII logo with a smooth sky-to-indigo
// gradient and a clean subtitle anchored on the unified 2-space grid.
func printBrandBanner(w io.Writer, subtitle string) {
	t := newCLITheme(w)
	type logoRow struct {
		left  string
		dash  string
		mid   string
		right string
	}
	rows := []logoRow{
		{left: "▄█  █▄  █  ▄▀▄  ▄▀▀", dash: "     ", mid: " ▀█▀  ▄▀▄", right: "  ▄▀▄  █    ▄▀▀"},
		{left: " █  █ ▀▄█  █▀█  ▀▀▄", dash: "  ━━ ", mid: "  █   █ █", right: "  █ █  █    ▀▀▄"},
		{left: "▄█▄ █   █  █ █  ▄▄▀", dash: "     ", mid: "  █   ▀▄▀", right: "  ▀▄▀  █▄▄  ▄▄▀"},
	}
	fmt.Fprintln(w)
	for _, r := range rows {
		fmt.Fprintf(w, "%s%s%s%s%s\n",
			uiMargin,
			t.boldCyan(r.left),
			t.border(r.dash),
			t.brandMid(r.mid),
			t.boldBlue(r.right),
		)
	}
	meta := t.bold("1NAS-TOOLS")
	if v := strings.TrimSpace(version); v != "" {
		meta += " " + t.dim("v"+v)
	}
	if strings.TrimSpace(subtitle) != "" {
		meta += t.dim("  ·  " + strings.TrimSpace(subtitle))
	}
	fmt.Fprintf(w, "%s%s\n", uiMargin, meta)
}

// printWizardStepBar renders a refined horizontal progress stepper below the
// logo: completed steps use green ✓ + solid `━━`, active step uses glowing ●,
// upcoming steps use subtle slate ○ + thin `──`.
func (t cliTheme) printWizardStepBar(w io.Writer, steps []string, activeStep int) {
	var b strings.Builder
	for i, name := range steps {
		idx := i + 1
		if i > 0 {
			if idx <= activeStep {
				b.WriteString(t.green(" ━━ "))
			} else {
				b.WriteString(t.border(" ── "))
			}
		}
		switch {
		case idx < activeStep:
			b.WriteString(t.green(fmt.Sprintf("✓ %d.%s", idx, name)))
		case idx == activeStep:
			b.WriteString(t.boldCyan(fmt.Sprintf("● %d.%s", idx, name)))
		default:
			b.WriteString(t.dim(fmt.Sprintf("○ %d.%s", idx, name)))
		}
	}
	fmt.Fprintf(w, "\n%s%s\n", uiMargin, b.String())
}

// cardTop prints a 2-space-aligned open-right rounded card header.
func (t cliTheme) cardTop(w io.Writer, title string) {
	used := 3 + displayWidth(title) + 1
	fill := cardRuleWidth - used
	if fill < 4 {
		fill = 4
	}
	fmt.Fprintf(w, "%s%s%s%s\n",
		uiMargin,
		t.border("╭─ "),
		t.bold(title),
		t.border(" "+strings.Repeat("─", fill)),
	)
}

// cardTopOK prints a green-accented card header for completed actions.
func (t cliTheme) cardTopOK(w io.Writer, title string) {
	used := 3 + 2 + displayWidth(title) + 1
	fill := cardRuleWidth - used
	if fill < 4 {
		fill = 4
	}
	fmt.Fprintf(w, "%s%s%s%s%s\n",
		uiMargin,
		t.green("╭─ "),
		t.boldGreen("✓ "+title),
		t.green(" "),
		t.border(strings.Repeat("─", fill)),
	)
}

// cardDivider prints a horizontal divider inside a card, optionally labeled.
func (t cliTheme) cardDivider(w io.Writer, label string) {
	if strings.TrimSpace(label) == "" {
		fmt.Fprintf(w, "%s%s\n", uiMargin, t.border("├"+strings.Repeat("─", cardRuleWidth-1)))
		return
	}
	used := 3 + displayWidth(label) + 1
	fill := cardRuleWidth - used
	if fill < 4 {
		fill = 4
	}
	fmt.Fprintf(w, "%s%s%s%s\n",
		uiMargin,
		t.border("├─ "),
		t.dim(label),
		t.border(" "+strings.Repeat("─", fill)),
	)
}

// cardBottom prints the closing bottom rail of a card.
func (t cliTheme) cardBottom(w io.Writer) {
	fmt.Fprintf(w, "%s%s\n", uiMargin, t.border("╰"+strings.Repeat("─", cardRuleWidth-1)))
}

// cardLine prints one line prefixed with the aligned left rail `  │ `.
func (t cliTheme) cardLine(w io.Writer, format string, args ...any) {
	fmt.Fprintf(w, "%s%s%s\n", uiMargin, t.border("│ "), fmt.Sprintf(format, args...))
}

// cardWrappedText prints text wrapped nicely within maxWidth display cells.
func (t cliTheme) cardWrappedText(w io.Writer, prefix, contIndent, text string, style func(string) string, maxWidth int) {
	lines := wrapDisplayText(text, maxWidth)
	for i, ln := range lines {
		styled := ln
		if style != nil {
			styled = style(ln)
		}
		if i == 0 {
			t.cardLine(w, "%s%s", prefix, styled)
		} else {
			t.cardLine(w, "%s%s", contIndent, styled)
		}
	}
}

// subSectionHeader prints a lightweight aligned section title inside sub-menus.
func (t cliTheme) subSectionHeader(w io.Writer, title string) {
	used := 3 + displayWidth(title) + 1
	fill := 48 - used
	if fill < 4 {
		fill = 4
	}
	fmt.Fprintf(w, "\n%s%s%s%s\n",
		uiMargin,
		t.border("┌─ "),
		t.boldCyan(title),
		t.border(" "+strings.Repeat("─", fill)),
	)
}

func (t cliTheme) promptMark() string {
	return uiMargin + t.boldCyan("❯ ")
}

func (t cliTheme) stepPrefix() string {
	return uiMargin + t.boldCyan("▸ ")
}

func (t cliTheme) treeBranch(isLast bool) string {
	if isLast {
		return t.border("└─ ")
	}
	return t.border("├─ ")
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

// wrapDisplayText wraps mixed CJK/ASCII text to fit within maxCols terminal
// cells without splitting words awkwardly when spaces are available.
func wrapDisplayText(text string, maxCols int) []string {
	text = strings.TrimSpace(text)
	if text == "" || maxCols <= 8 {
		if text == "" {
			return nil
		}
		return []string{text}
	}
	var lines []string
	var cur []rune
	curW := 0
	lastSpaceIdx := -1

	for _, r := range text {
		if r == '\n' {
			lines = append(lines, strings.TrimRight(string(cur), " "))
			cur = cur[:0]
			curW = 0
			lastSpaceIdx = -1
			continue
		}
		rw := 1
		if isWideRune(r) {
			rw = 2
		}
		if curW+rw > maxCols && len(cur) > 0 {
			if lastSpaceIdx > 0 && !isWideRune(r) {
				lines = append(lines, strings.TrimRight(string(cur[:lastSpaceIdx]), " "))
				rest := strings.TrimLeft(string(cur[lastSpaceIdx+1:]), " ")
				cur = []rune(rest)
				curW = displayWidth(rest)
				lastSpaceIdx = -1
			} else {
				lines = append(lines, strings.TrimRight(string(cur), " "))
				cur = cur[:0]
				curW = 0
				lastSpaceIdx = -1
			}
		}
		if r == ' ' && len(cur) == 0 {
			continue
		}
		if r == ' ' {
			lastSpaceIdx = len(cur)
		}
		cur = append(cur, r)
		curW += rw
	}
	if len(cur) > 0 {
		lines = append(lines, strings.TrimRight(string(cur), " "))
	}
	return lines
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

// cliDeployProgress renders a card-framed, distraction-free stepped deployment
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

	rail := uiMargin + p.t.border("│ ")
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
			fmt.Fprintf(p.w, "%s%s %s ...\n", rail, p.t.dim(fmt.Sprintf("[%d/%d]", step, total)), title)
		}
		return
	}

	stepTag := p.t.dim(fmt.Sprintf("[%d/%d]", step, total))
	note := ""
	if err == nil && p.mirrorHost != "" {
		note = " " + p.t.badgeInfo("加速: "+p.mirrorHost)
	}

	if err != nil {
		if p.tty && p.inlineActive {
			fmt.Fprintf(p.w, "\r\x1b[2K%s%s %s %s\n", rail, p.t.boldRed("✗"), stepTag, p.t.red(title))
			p.inlineActive = false
		} else {
			fmt.Fprintf(p.w, "%s%s %s %s\n", rail, p.t.boldRed("✗"), stepTag, p.t.red(title))
		}
		return
	}

	if p.tty && p.inlineActive {
		fmt.Fprintf(p.w, "\r\x1b[2K%s%s %s %s%s\n", rail, p.t.boldGreen("✓"), stepTag, title, note)
		p.inlineActive = false
	} else {
		fmt.Fprintf(p.w, "%s%s %s %s%s\n", rail, p.t.boldGreen("✓"), stepTag, title, note)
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
	if strings.HasPrefix(line, "Untagged:") ||
		strings.HasPrefix(line, "Deleted:") ||
		strings.HasPrefix(line, "Digest: sha256:") {
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()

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

	if id, state, ok := parseDockerLayerLine(line); ok {
		p.layers[id] = state
		p.curDetail = p.formatLayerDetailLocked()
		if p.tty && p.curStep > 0 {
			p.renderActiveStepLocked()
		}
		return
	}

	rail := uiMargin + p.t.border("│ ") + "    "
	switch strings.ToLower(level) {
	case "warn", "warning":
		p.breakInlineLocked()
		fmt.Fprintf(p.w, "%s%s %s\n", rail, p.t.yellow("⚠"), line)
		if p.tty && p.curStep > 0 {
			p.renderActiveStepLocked()
		}
		return
	case "error":
		p.breakInlineLocked()
		fmt.Fprintf(p.w, "%s%s %s\n", rail, p.t.boldRed("✗"), p.t.red(line))
		return
	}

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
	rail := uiMargin + p.t.border("│ ")
	frame := spinnerFrames[p.spinIdx%len(spinnerFrames)]
	p.spinIdx++
	detail := ""
	if p.curDetail != "" {
		detail = " " + p.t.dim("· "+p.curDetail)
	}
	fmt.Fprintf(p.w, "\r\x1b[2K%s%s %s %s%s",
		rail,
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
