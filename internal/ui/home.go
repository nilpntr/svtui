package ui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

var (
	keyNextTab = key.NewBinding(key.WithKeys("tab", "gt"), key.WithHelp("tab", "next tab"))
	keyPrevTab = key.NewBinding(key.WithKeys("shift+tab", "gT"), key.WithHelp("shift+tab", "prev tab"))
)

const moreLeft, moreRight = "‹", "›"

type home struct {
	env    *env
	tabs   []screen
	active int
	width  int
	height int
	peek   bool // shared preview state across list tabs
}

var (
	_ screen   = (*home)(nil)
	_ animator = (*home)(nil)
	_ revealer = (*home)(nil)
	_ syncable = (*home)(nil)
)

func newHome(e *env) *home {
	h := &home{
		env: e,
		tabs: []screen{
			newProfilesList(e),
			newSummariesList(e),
			newClustersList(e),
			newPromotionsList(e),
			newTopologyScreen(e),
			newReportsList(e),
		},
	}
	return h
}

func (h *home) Init() tea.Cmd {
	cmds := make([]tea.Cmd, len(h.tabs))
	for i, t := range h.tabs {
		cmds[i] = from(t, t.Init())
	}
	return tea.Batch(cmds...)
}

func (h *home) onSnapshot() {
	for i, t := range h.tabs {
		if ls, ok := t.(*listScreen); ok {
			if i == h.active {
				ls.onSnapshot()
			} else {
				ls.markDirty()
			}
			continue
		}
		if sy, ok := t.(syncable); ok {
			sy.onSnapshot()
		}
	}
}

func (h *home) animating() bool {
	if a, ok := h.tabs[h.active].(animator); ok {
		return a.animating()
	}
	return false
}

func (h *home) reveal() tea.Cmd {
	t := h.tabs[h.active]
	if ls, ok := t.(*listScreen); ok {
		ls.setPeek(h.peek)
		ls.SetSize(h.width, max(h.height-1, 0))
	}
	if r, ok := t.(revealer); ok {
		return from(t, r.reveal())
	}
	return nil
}

func (h *home) Update(msg tea.Msg) tea.Cmd {
	if envMsg, ok := msg.(envelope); ok {
		return from(envMsg.to, envMsg.to.Update(envMsg.msg))
	}

	tab := h.tabs[h.active]
	if k, ok := msg.(tea.KeyPressMsg); ok && !tab.Typing() {
		if ls, isList := tab.(*listScreen); isList {
			if key.Matches(k, keyPeek) || ls.closesPeek(k) {
				h.peek = key.Matches(k, keyPeek) && !ls.peek.on
				ls.setPeek(h.peek)
				ls.SetSize(h.width, max(h.height-1, 0))
				return nil
			}
		}
		if key.Matches(k, keyNextTab, keyPrevTab) {
			// As in vim, 2gt goes to the second tab (1-indexed), and 2gT goes two tabs back.
			switch n, all := h.env.count, len(h.tabs); {
			case key.Matches(k, keyPrevTab):
				return h.open(((h.active-max(n, 1))%all + all) % all)
			case n > 0:
				return h.open(min(n, all) - 1)
			default:
				return h.open((h.active + 1) % all)
			}
		}
	}

	if m, ok := msg.(tea.MouseClickMsg); ok && m.Y == 0 {
		if tab.Typing() || m.Button != tea.MouseLeft {
			return nil
		}
		names, first, last := h.shown()
		at := 0
		if first > 0 {
			at = lipgloss.Width(moreLeft) + 1
		}
		for i := first; i <= last; i++ {
			if at += lipgloss.Width(names[i]) + 1; m.X < at {
				if i == h.active {
					return nil
				}
				return h.open(i)
			}
		}
		return nil
	}

	if m, ok := msg.(tea.MouseMsg); ok {
		msg = below(m, 0, 1)
	}
	return from(tab, tab.Update(msg))
}

func (h *home) open(i int) tea.Cmd {
	if i < 0 || i >= len(h.tabs) {
		return nil
	}
	if prev, ok := h.tabs[h.active].(*listScreen); ok {
		prev.peek.focus = false
	}
	h.active = i
	t := h.tabs[i]
	if ls, ok := t.(*listScreen); ok {
		ls.ensureFresh()
		ls.setPeek(h.peek)
	}
	t.SetSize(h.width, max(h.height-1, 0))
	if r, ok := t.(revealer); ok {
		return from(t, r.reveal())
	}
	return nil
}

func (h *home) View() string {
	names, first, last := h.shown()
	line := strings.Join(names[first:last+1], " ")
	if first > 0 {
		line = mutedStyle.Render(moreLeft) + " " + line
	}
	if last < len(names)-1 {
		line += " " + mutedStyle.Render(moreRight)
	}
	if h.width > 0 {
		line = ansi.Truncate(line, h.width, "…")
	}
	return line + "\n" + h.tabs[h.active].View()
}

func (h *home) names() []string {
	names := make([]string, len(h.tabs))
	for i, t := range h.tabs {
		label := t.Title()
		var errBadge string
		if ls, ok := t.(*listScreen); ok {
			total, failed, warn := ls.badgeCounts()
			if h.env.loaded || total > 0 {
				label += fmt.Sprintf(" %d", total)
			}
			switch {
			case failed > 0:
				errBadge = badge(fmt.Sprintf("%d!", failed), cCrit)
			case ls.kind == listPromotions && warn > 0:
				errBadge = badge(fmt.Sprintf("%d wait", warn), cWarn)
			}
		}
		if i == h.active {
			names[i] = badge(label, cAccent)
		} else {
			names[i] = barStyle.Padding(0, 1).Render(label)
		}
		if errBadge != "" {
			names[i] += errBadge
		}
	}
	return names
}

func (h *home) shown() (names []string, first, last int) {
	names = h.names()
	fits := func(first, last int) bool {
		w := -1
		for _, n := range names[first : last+1] {
			w += cells(n) + 1
		}
		if first > 0 {
			w += cells(moreLeft) + 1
		}
		if last < len(names)-1 {
			w += cells(moreRight) + 1
		}
		return h.width == 0 || w <= h.width
	}
	first, last = 0, h.active
	for first < h.active && !fits(first, last) {
		first++
	}
	for last+1 < len(names) && fits(first, last+1) {
		last++
	}
	for first > 0 && fits(first-1, last) {
		first--
	}
	return names, first, last
}

func (h *home) SetSize(width, height int) {
	if width == h.width && height == h.height {
		return
	}
	h.width, h.height = width, height
	h.tabs[h.active].SetSize(width, max(height-1, 0))
}

func (h *home) Title() string  { return h.tabs[h.active].Title() }
func (h *home) Status() string { return h.tabs[h.active].Status() }
func (h *home) Typing() bool   { return h.tabs[h.active].Typing() }

func (h *home) Keys() []key.Binding {
	if h.Typing() {
		return h.tabs[h.active].Keys()
	}
	return append([]key.Binding{keyNextTab}, h.tabs[h.active].Keys()...)
}

func (h *home) Help() []key.Binding {
	return append([]key.Binding{keyNextTab, keyPrevTab}, h.tabs[h.active].Help()...)
}
