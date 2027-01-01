// Package ui implements the svtui terminal interface using a tuig-style screen stack,
// Bubble Tea v2, Bubbles v2, and Lip Gloss v2.
package ui

import (
	"fmt"
	"image/color"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"charm.land/bubbles/v2/textinput"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nilpntr/svtui/internal/sveltos"
)

// Theme colors for dark or light terminals, modeled directly on tuig's palette.
var (
	cInk, cInk2, cInk3                         color.Color
	cAccent, cOK, cWarn, cCrit                 color.Color
	cDone                                      color.Color // paused / dry-run / purple accents
	cOn                                        color.Color // foreground text on badges
	cRule, cBar, cCursor, cPick                color.Color
	cAdd, cDel                                 color.Color
	cTintAccent, cTintDone, cTintOK, cTintWarn color.Color
	cSailLight, cSailMid, cSailCyan            color.Color // Sveltos 3-sail brand blues
)

var (
	boldStyle, dimStyle, mutedStyle, accentStyle, infoStyle, okStyle, warnStyle, errStyle, purpleStyle lipgloss.Style
	ruleStyle, barStyle, boxStyle, errBoxStyle, warnBoxStyle                                           lipgloss.Style
	cursorRowStyle, pickRowStyle, matchStyle, currentMatchStyle, addStyle, delStyle                    lipgloss.Style
)

func init() { setTheme(true) }

func setTheme(isDark bool) {
	lightDark := lipgloss.LightDark(isDark)
	hex := func(light, dark string) color.Color { return lightDark(lipgloss.Color(light), lipgloss.Color(dark)) }

	cInk, cInk2, cInk3 = lipgloss.NoColor{}, hex("#424a53", "#b1bac4"), hex("#656d76", "#8b949e")
	cAccent, cOK, cWarn, cCrit = hex("#0969da", "#58a6ff"), hex("#116329", "#3fb950"), hex("#7d4e00", "#d29922"), hex("#cf222e", "#ff7b72")
	cDone, cOn = hex("#8250df", "#bc8cff"), hex("#ffffff", "#0d1117")
	cRule, cBar, cCursor, cPick = hex("#d0d7de", "#30363d"), hex("#eaeef2", "#1c2128"), hex("#ddf4ff", "#1c2b3d"), hex("#fbefff", "#311d48")
	cAdd, cDel = hex("#dafbe1", "#10321f"), hex("#ffebe9", "#401619")
	cTintAccent, cTintDone = hex("#ddf4ff", "#16263b"), hex("#fbefff", "#261b3a")
	cTintOK, cTintWarn = hex("#dafbe1", "#12291e"), hex("#fff8c5", "#2d210d")
	cSailLight, cSailMid, cSailCyan = hex("#54aeff", "#79c0ff"), hex("#0969da", "#2f81f7"), hex("#0891b2", "#39c5cf")

	s := lipgloss.NewStyle
	boldStyle, dimStyle, mutedStyle = s().Bold(true).Foreground(cInk), s().Foreground(cInk3), s().Foreground(cInk2)
	accentStyle, infoStyle = s().Bold(true).Foreground(cAccent), s().Foreground(cAccent)
	okStyle, warnStyle, errStyle, purpleStyle = s().Foreground(cOK), s().Foreground(cWarn), s().Foreground(cCrit), s().Foreground(cDone)
	ruleStyle, barStyle = s().Foreground(cRule), s().Background(cBar).Foreground(cInk2)
	boxStyle = s().Border(lipgloss.RoundedBorder()).BorderForeground(cAccent).Padding(0, 2)
	errBoxStyle = s().Border(lipgloss.RoundedBorder()).BorderForeground(cCrit).Padding(0, 1)
	warnBoxStyle = s().Border(lipgloss.RoundedBorder()).BorderForeground(cWarn).Padding(0, 1)
	cursorRowStyle, pickRowStyle = s().Background(cCursor), s().Background(cPick)
	matchStyle, currentMatchStyle = s().Foreground(cOn).Background(cWarn), s().Bold(true).Foreground(cOn).Background(cAccent)
	addStyle, delStyle = s().Foreground(cOK).Background(cAdd), s().Foreground(cCrit).Background(cDel)
}

func inputStyles(isDark bool) textinput.Styles {
	s := textinput.DefaultStyles(isDark)
	s.Cursor.Blink = false
	s.Focused.Prompt, s.Focused.Placeholder = accentStyle, dimStyle
	s.Blurred.Text, s.Blurred.Placeholder = mutedStyle, dimStyle
	return s
}

// clean strips control characters, ANSI escape sequences, and invisible bidi format runes
// from untrusted Kubernetes strings before rendering.
func clean(s string) string {
	if strings.IndexByte(s, '\x1b') >= 0 {
		s = ansi.Strip(s)
	}
	var b strings.Builder
	done := 0
	for i := 0; i < len(s); {
		if c := s[i]; c >= ' ' && c < 0x7f || c == '\n' {
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		safe := string(unicode.ReplacementChar)
		switch {
		case r == '\t':
			safe = "    "
		case unicode.IsControl(r):
			safe = ""
		case r == utf8.RuneError && size == 1:
		case unicode.Is(unicode.Cf, r) && r != 0x200c && r != 0x200d:
		default:
			i += size
			continue
		}
		if done == 0 {
			b.Grow(len(s) + len(s)/8)
		}
		b.WriteString(s[done:i])
		b.WriteString(safe)
		i += size
		done = i
	}
	if done == 0 {
		return s
	}
	b.WriteString(s[done:])
	return b.String()
}

func flat(s string) string { return strings.ReplaceAll(clean(s), "\n", " ") }

func badge(text string, c color.Color) string {
	return lipgloss.NewStyle().Bold(true).Foreground(cOn).Background(c).Padding(0, 1).Render(text)
}

// fixedBadge renders a badge padded to a fixed inner width so list columns align vertically.
func fixedBadge(text string, innerW int, c color.Color) string {
	padTotal := max(innerW-cells(text), 0)
	left := padTotal / 2
	right := padTotal - left
	return badge(strings.Repeat(" ", left)+text+strings.Repeat(" ", right), c)
}

// softBadge renders a subtle tinted pill for list rows so errors and cursor selection pop.
// On the selected row it inherits the cursor background seamlessly (zero background holes).
func softBadge(bg lipgloss.Style, current bool, text string, innerW int, fg, tintBG color.Color) string {
	padTotal := max(innerW-cells(text), 0)
	left := padTotal / 2
	right := padTotal - left
	label := " " + strings.Repeat(" ", left) + text + strings.Repeat(" ", right) + " "
	st := lipgloss.NewStyle().Bold(true).Foreground(fg)
	if current {
		return st.Inherit(bg).Render(label)
	}
	return st.Background(tintBG).Render(label)
}

// sveltosBoatLines returns a crisp 2-line Sveltos sailboat in brand blues (width 8 cells).
func sveltosBoatLines() (top, bottom string) {
	l := lipgloss.NewStyle().Foreground(cSailLight)
	m := lipgloss.NewStyle().Bold(true).Foreground(cSailMid)
	c := lipgloss.NewStyle().Foreground(cSailCyan)
	top = " " + l.Render("╱") + m.Render("│╲") + c.Render("╮") + "   "
	bottom = c.Render("~") + m.Render("╰══╯") + c.Render("~") + "  "
	return top, bottom
}

// sveltosBoatInline returns a compact 1-line Sveltos 3-sail mark for short terminals.
func sveltosBoatInline() string {
	l := lipgloss.NewStyle().Foreground(cSailLight)
	m := lipgloss.NewStyle().Bold(true).Foreground(cSailMid)
	c := lipgloss.NewStyle().Foreground(cSailCyan)
	return on(barStyle, l, "◢") + on(barStyle, m, "◢") + on(barStyle, c, "◣")
}

func on(bg, s lipgloss.Style, text string) string { return s.Inherit(bg).Render(text) }

func fill(s string, width int) string {
	return s + barStyle.Render(strings.Repeat(" ", max(width-cells(s), 0)))
}

func paneTitle(text string, focused bool) string {
	style, mark := mutedStyle, "  "
	if focused {
		style, mark = accentStyle, "▌ "
	}
	return on(barStyle, style, mark+text)
}

func countWord(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	if strings.HasSuffix(noun, "y") && !strings.HasSuffix(noun, "ay") && !strings.HasSuffix(noun, "ey") && !strings.HasSuffix(noun, "oy") && !strings.HasSuffix(noun, "uy") {
		return fmt.Sprintf("%d %sies", n, noun[:len(noun)-1])
	}
	if strings.HasSuffix(noun, "s") || strings.HasSuffix(noun, "ch") || strings.HasSuffix(noun, "sh") {
		return fmt.Sprintf("%d %ses", n, noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// healthGlyph returns the status mark and style for a HealthLevel.
func healthGlyph(h sveltos.HealthLevel) (string, lipgloss.Style) {
	switch h {
	case sveltos.HealthHealthy:
		return "✓", okStyle
	case sveltos.HealthProgressing:
		return "●", warnStyle
	case sveltos.HealthWarning:
		return "▲", warnStyle
	case sveltos.HealthFailed:
		return "✗", errStyle
	case sveltos.HealthPaused:
		return "‖", purpleStyle
	default:
		return "○", dimStyle
	}
}

func healthColor(h sveltos.HealthLevel) color.Color {
	switch h {
	case sveltos.HealthHealthy:
		return cOK
	case sveltos.HealthProgressing, sveltos.HealthWarning:
		return cWarn
	case sveltos.HealthFailed:
		return cCrit
	case sveltos.HealthPaused:
		return cDone
	default:
		return cInk3
	}
}

func featureGlyph(st sveltos.FeatureStatus) (string, lipgloss.Style) {
	switch st {
	case sveltos.StatusProvisioned:
		return "✓", okStyle
	case sveltos.StatusProvisioning, sveltos.StatusRemoving, sveltos.StatusAgentRemoving:
		return "●", warnStyle
	case sveltos.StatusFailed, sveltos.StatusFailedNonRetriable:
		return "✗", errStyle
	case sveltos.StatusBlocked:
		return "⊘", purpleStyle
	case sveltos.StatusRemoved:
		return "─", dimStyle
	default:
		return "○", dimStyle
	}
}

func syncModeShort(sm sveltos.SyncMode) (string, lipgloss.Style) {
	switch sm {
	case sveltos.SyncModeContinuousWithDriftDetection:
		return "Drift", accentStyle
	case sveltos.SyncModeContinuous:
		return "Cont", mutedStyle
	case sveltos.SyncModeOneTime:
		return "Once", dimStyle
	case sveltos.SyncModeDryRun:
		return "DryRun", purpleStyle
	default:
		return string(sm), dimStyle
	}
}

// progressBar renders a compact rollout bar like "████░░ 2/3".
func progressBar(done, failed, total, width int) string {
	return progressBarOn(lipgloss.NewStyle(), done, failed, total, width)
}

// progressBarOn renders a compact rollout bar preserving row background bg (no dark holes on selected rows).
func progressBarOn(bg lipgloss.Style, done, failed, total, width int) string {
	if total <= 0 {
		return on(bg, dimStyle, pad("0/0", width+4))
	}
	if width < 4 {
		width = 6
	}
	okCells := done * width / total
	errCells := failed * width / total
	if failed > 0 && errCells == 0 {
		errCells = 1
	}
	if okCells+errCells > width {
		okCells = max(width-errCells, 0)
	}
	rest := max(width-okCells-errCells, 0)
	bar := on(bg, okStyle, strings.Repeat("█", okCells)) +
		on(bg, errStyle, strings.Repeat("█", errCells)) +
		on(bg, dimStyle, strings.Repeat("░", rest))
	return bar + on(bg, mutedStyle, fmt.Sprintf(" %d/%d", done, total))
}

func age(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := time.Since(t)
	if d < 0 {
		return "now"
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", max(int(d.Seconds()), 1))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	case d < 365*24*time.Hour:
		return t.Format("Jan")
	}
	return t.Format("2006")
}

func ago(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := time.Since(t)
	if d < time.Minute {
		return "just now"
	}
	if d < 30*24*time.Hour {
		return age(t) + " ago"
	}
	return t.Format("2 Jan 2006")
}

func simple(s string, i int) int {
	c := s[i]
	if c >= ' ' && c < 0x7f {
		return 1
	}
	// 2-byte UTF-8: middle dot U+00B7 (0xC2 0xB7).
	if c == 0xc2 && i+1 < len(s) && s[i+1] == 0xb7 {
		return 2
	}
	// 3-byte UTF-8 narrow 1-cell UI glyphs verified against ansi.StringWidth:
	// - U+2022 •, U+2026 …, U+2039 ‹, U+203A ›
	// - U+2190..U+2193 arrows (← ↑ → ↓)
	// - U+2500..U+259F box drawing & block elements (─ │ ╭ ╮ ╰ ╯ ▌ █ ░)
	// - U+25B2 ▲, U+25B8 ▸, U+25B6/25C0 excluded, U+25B6? no, ▶ is U+25B6 (0x96 0xB6) -> check test!
	// - U+25C8 ◈, U+25CB ○, U+25CF ●
	// - U+2713 ✓, U+2717 ✗
	// - U+2800..U+28FF braille spinners (⠋..⠏)
	if c == 0xe2 && i+2 < len(s) && s[i+2]&0xc0 == 0x80 {
		b1, b2 := s[i+1], s[i+2]
		switch {
		case b1 == 0x94 || b1 == 0x95 || (b1 == 0x96 && b2 <= 0x9f): // U+2500..U+259F
			return 3
		case b1 == 0x96 && (b2 == 0xb2 || b2 == 0xb8 || b2 == 0xb6): // ▲ ▸ ▶
			return 3
		case b1 == 0x97 && (b2 == 0x88 || b2 == 0x8b || b2 == 0x8f): // ◈ ○ ●
			return 3
		case b1 >= 0xa0 && b1 <= 0xa3: // U+2800..U+28FF (Braille)
			return 3
		case b1 == 0x80 && (b2 == 0x96 || b2 == 0xa2 || b2 == 0xa6 || b2 == 0xb9 || b2 == 0xba): // ‖ • … ‹ ›
			return 3
		case b1 == 0x86 && b2 >= 0x90 && b2 <= 0x93: // ← ↑ → ↓
			return 3
		case b1 == 0x9c && (b2 == 0x93 || b2 == 0x97): // ✓ ✗
			return 3
		}
	}
	return 0
}

func colorCode(s string, i int) int {
	if s[i] != '\x1b' || i+1 >= len(s) || s[i+1] != '[' {
		return 0
	}
	for j := i + 2; j < len(s); j++ {
		if c := s[j]; c == 'm' {
			return j + 1 - i
		} else if (c < '0' || c > '9') && c != ';' {
			return 0
		}
	}
	return 0
}

func cells(s string) int {
	n := 0
	for i := 0; i < len(s); {
		if size := simple(s, i); size > 0 {
			i += size
			n++
		} else if size := colorCode(s, i); size > 0 {
			i += size
		} else {
			return ansi.StringWidth(s)
		}
	}
	return n
}

func cut(s string, left, right int) string {
	s = ansi.Cut(s, left, right)
	if left == 0 {
		return s
	}
	return ansi.Truncate(s, right-left, "")
}

func window(s string, left, right int) string {
	start := len(s)
	for i, n := 0, 0; i < len(s); n++ {
		size := simple(s, i)
		if size == 0 {
			return cut(s, left, right)
		}
		if n == left {
			start = i
		}
		if n >= right {
			return s[start:i]
		}
		i += size
	}
	return s[start:]
}

func pad(s string, n int) string { return s + strings.Repeat(" ", max(n-cells(s), 0)) }

func tail(s string, width int) string {
	for ansi.StringWidth(s) > width {
		_, n := utf8.DecodeRuneInString(s)
		s = s[n:]
	}
	return s
}

func spread(left, right string, width int) string {
	room := width - cells(right)
	if cells(left) >= room {
		left = ansi.Truncate(left, max(room-1, 0), "…")
	}
	return pad(left, room) + right
}

// sectionHeader renders a visual divider header inside detail views.
func sectionHeader(title string, width int) string {
	label := accentStyle.Render("▸ " + title)
	rem := max(width-lipgloss.Width(label)-1, 0)
	return label + " " + ruleStyle.Render(strings.Repeat("─", rem))
}

// wrapText wraps plain text to maxW cells per line.
func wrapText(s string, maxW int) []string {
	s = clean(s)
	if maxW <= 4 {
		return strings.Split(s, "\n")
	}
	var out []string
	for _, para := range strings.Split(s, "\n") {
		if para == "" {
			out = append(out, "")
			continue
		}
		words := strings.Fields(para)
		if len(words) == 0 {
			out = append(out, "")
			continue
		}
		line := words[0]
		for _, w := range words[1:] {
			if cells(line)+1+cells(w) > maxW {
				out = append(out, line)
				line = w
			} else {
				line += " " + w
			}
		}
		out = append(out, line)
	}
	return out
}

// renderCard renders a rounded header card aligned to width with consistent horizontal padding
// (matching renderDiagnosticsBanner) and per-line truncation so borders never wrap or break.
func renderCard(borderColor color.Color, width int, lines []string) string {
	boxW := max(width, 24)
	innerW := max(boxW-4, 18) // 2 border cols + 2 horizontal padding cols
	clipped := make([]string, len(lines))
	for i, l := range lines {
		clipped[i] = ansi.Truncate(l, innerW, "…")
	}
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Padding(0, 1).
		Width(boxW).
		Render(strings.Join(clipped, "\n"))
}

// renderDiagnosticsBanner renders a prominent red/amber diagnostic box aligned to width.
func renderDiagnosticsBanner(diags []sveltos.Diagnostic, width int) string {
	if len(diags) == 0 {
		return ""
	}
	hasErr := false
	for _, d := range diags {
		if d.Severity == "ERROR" {
			hasErr = true
			break
		}
	}
	boxW := max(width, 24)
	innerW := max(boxW-4, 18) // 2 border cols + 2 horizontal padding cols
	var lines []string
	title := warnStyle.Bold(true).Render("▲ Attention Required")
	box := warnBoxStyle
	if hasErr {
		title = errStyle.Bold(true).Render("✗ Diagnostics & Failures")
		box = errBoxStyle
	}
	lines = append(lines, title)
	for _, d := range diags {
		var tag string
		switch d.Severity {
		case "ERROR":
			tag = errStyle.Bold(true).Render("ERR ")
		case "WARN":
			tag = warnStyle.Bold(true).Render("WARN")
		default:
			tag = infoStyle.Render("INFO")
		}
		head := fmt.Sprintf("%s %s · %s", tag, boldStyle.Render(flat(d.Source)), flat(d.Summary))
		lines = append(lines, ansi.Truncate(head, innerW, "…"))
		if d.Detail != "" && d.Detail != d.Summary {
			for _, wl := range wrapText(d.Detail, max(innerW-5, 12)) {
				lines = append(lines, "     "+mutedStyle.Render(wl))
			}
		}
	}
	return box.Width(boxW).Render(strings.Join(lines, "\n"))
}

// colorizeYAML adds clean syntax highlighting to YAML text for the pager.
func colorizeYAML(raw string) string {
	raw = clean(raw)
	lines := strings.Split(raw, "\n")
	out := make([]string, len(lines))
	for i, l := range lines {
		trimmed := strings.TrimSpace(l)
		if strings.HasPrefix(trimmed, "#") {
			out[i] = dimStyle.Render(l)
			continue
		}
		if idx := strings.Index(l, ":"); idx > 0 {
			prefix := l[:idx]
			rest := l[idx:]
			if !strings.Contains(strings.TrimSpace(prefix), " ") || strings.HasPrefix(strings.TrimSpace(prefix), "- ") {
				out[i] = accentStyle.Render(prefix) + mutedStyle.Render(rest)
				continue
			}
		}
		out[i] = l
	}
	return strings.Join(out, "\n")
}
