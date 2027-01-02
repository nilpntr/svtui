package ui

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nilpntr/svtui/internal/sveltos"
)

type pickerKind int

const (
	pickNamespace pickerKind = iota
	pickContext
	pickCluster
)

type pickerItem struct {
	filterText string
	current    bool
	render     func(width int, selected bool) string
	onSelect   func() tea.Msg
	onPin      func() tea.Msg
}

type pickerOverlay struct {
	kind     pickerKind
	title    string
	input    textinput.Model
	all      []pickerItem
	filtered []pickerItem
	cursor   int
	offset   int
	width    int
	height   int
}

func newPickerBase(isDark bool, kind pickerKind, title, placeholder string, items []pickerItem) *pickerOverlay {
	in := textinput.New()
	in.Prompt = "/ "
	in.Placeholder = placeholder
	in.SetStyles(inputStyles(isDark))

	p := &pickerOverlay{
		kind:     kind,
		title:    title,
		input:    in,
		all:      items,
		filtered: slices.Clone(items),
	}
	for i, it := range p.filtered {
		if it.current {
			p.cursor = i
			break
		}
	}
	return p
}

func newNamespacePicker(isDark bool, infos []sveltos.NamespaceInfo, current string) *pickerOverlay {
	// Ensure <all namespaces> is always first.
	entries := slices.Clone(infos)
	if len(entries) == 0 || entries[0].Name != "" {
		var all sveltos.NamespaceInfo
		for _, info := range entries {
			all.Profiles += info.Profiles
			all.Summaries += info.Summaries
			all.Clusters += info.Clusters
			all.Errors += info.Errors
		}
		entries = append([]sveltos.NamespaceInfo{all}, entries...)
	}

	items := make([]pickerItem, 0, len(entries))
	for _, info := range entries {
		info := info
		isCurrent := info.Name == current
		name := "<all namespaces>"
		filterText := "all namespaces *"
		if info.Name != "" {
			name = flat(info.Name)
			filterText = name
		}
		items = append(items, pickerItem{
			filterText: filterText,
			current:    isCurrent,
			render: func(width int, selected bool) string {
				bg := lipgloss.NewStyle()
				if selected {
					bg = cursorRowStyle
				}
				mark := bg.Render("  ")
				if selected {
					mark = on(bg, accentStyle, "▌ ")
				}
				curDot := bg.Render("  ")
				if isCurrent {
					curDot = on(bg, okStyle, "● ")
				}
				left := mark + curDot
				labelStyle := boldStyle.Bold(selected || isCurrent)
				if info.Name == "" {
					labelStyle = accentStyle.Bold(selected || isCurrent)
				}

				counts := on(bg, mutedStyle, fmt.Sprintf("%2d prof · %2d sum · %2d cl", info.Profiles, info.Summaries, info.Clusters))
				errSlot := bg.Render("       ")
				if info.Errors > 0 {
					errSlot = fixedBadge(fmt.Sprintf("%d err", info.Errors), 5, cCrit)
				}
				right := counts + bg.Render(" ") + errSlot
				room := max(width-cells(left)-cells(right)-1, 6)
				label := on(bg, labelStyle, ansi.Truncate(name, room, "…"))
				gap := max(width-cells(left)-cells(label)-cells(right), 1)
				return left + label + bg.Render(strings.Repeat(" ", gap)) + right
			},
			onSelect: func() tea.Msg {
				return setNamespaceMsg{ns: info.Name}
			},
		})
	}
	return newPickerBase(isDark, pickNamespace, "Switch Namespace", "filter namespaces…", items)
}

func newContextPicker(isDark bool, ctxs []sveltos.ContextInfo, defaultCtx string) *pickerOverlay {
	items := make([]pickerItem, 0, len(ctxs))
	for _, c := range ctxs {
		c := c
		name := flat(c.Name)
		server := flat(c.Server)
		ns := flat(c.Namespace)
		isDefault := defaultCtx != "" && c.Name == defaultCtx
		filterText := strings.Join([]string{name, flat(c.Cluster), server, ns}, " ")
		items = append(items, pickerItem{
			filterText: filterText,
			current:    c.Current,
			render: func(width int, selected bool) string {
				bg := lipgloss.NewStyle()
				if selected {
					bg = cursorRowStyle
				}
				mark := bg.Render("  ")
				if selected {
					mark = on(bg, accentStyle, "▌ ")
				}
				curDot := bg.Render("  ")
				if c.Current {
					curDot = on(bg, okStyle, "● ")
				}
				left := mark + curDot

				var rightParts []string
				if isDefault {
					rightParts = append(rightParts, softBadge(bg, selected, "default", 7, cWarn, cTintWarn))
				}
				if ns != "" {
					rightParts = append(rightParts, on(bg, infoStyle, "ns:"+ns))
				}
				if server != "" {
					maxSrv := max(width/3, 18)
					rightParts = append(rightParts, on(bg, dimStyle, ansi.Truncate(server, maxSrv, "…")))
				}
				right := strings.Join(rightParts, bg.Render("  "))
				room := max(width-cells(left)-cells(right)-1, 8)
				label := on(bg, boldStyle.Bold(selected || c.Current), ansi.Truncate(name, room, "…"))
				gap := max(width-cells(left)-cells(label)-cells(right), 1)
				return ansi.Truncate(left+label+bg.Render(strings.Repeat(" ", gap))+right, width, "")
			},
			onSelect: func() tea.Msg {
				return switchContextMsg{name: c.Name}
			},
			onPin: func() tea.Msg {
				if isDefault {
					return setDefaultCtxMsg{name: ""}
				}
				return setDefaultCtxMsg{name: c.Name}
			},
		})
	}
	return newPickerBase(isDark, pickContext, "Switch Kubeconfig Context", "filter contexts…", items)
}

func newClusterPicker(isDark bool, clusters []sveltos.ManagedCluster, currentKey string) *pickerOverlay {
	sorted := slices.Clone(clusters)
	slices.SortStableFunc(sorted, func(a, b sveltos.ManagedCluster) int {
		return strings.Compare(a.Short(), b.Short())
	})

	items := make([]pickerItem, 0, len(sorted)+1)
	allCur := currentKey == ""
	items = append(items, pickerItem{
		filterText: "all clusters *",
		current:    allCur,
		render: func(width int, selected bool) string {
			bg := lipgloss.NewStyle()
			if selected {
				bg = cursorRowStyle
			}
			mark := bg.Render("  ")
			if selected {
				mark = on(bg, accentStyle, "▌ ")
			}
			curDot := bg.Render("  ")
			if allCur {
				curDot = on(bg, okStyle, "● ")
			}
			left := mark + curDot
			right := on(bg, dimStyle, countWord(len(sorted), "cluster"))
			room := max(width-cells(left)-cells(right)-1, 8)
			label := on(bg, accentStyle.Bold(selected || allCur), ansi.Truncate("<all clusters>", room, "…"))
			gap := max(width-cells(left)-cells(label)-cells(right), 1)
			return ansi.Truncate(left+label+bg.Render(strings.Repeat(" ", gap))+right, width, "")
		},
		onSelect: func() tea.Msg {
			return setClusterFiltMsg{}
		},
	})

	for _, c := range sorted {
		c := c
		ckey := c.Key()
		short := flat(c.Short())
		ver := flat(c.Version)
		isCurrent := ckey == currentKey
		lvl, _ := sveltos.ClusterHealth(c)
		glyph, gStyle := healthGlyph(lvl)

		statusText, stStyle := "Ready", okStyle
		switch {
		case strings.EqualFold(c.ConnectionStatus, "Down"):
			statusText, stStyle = "Down", errStyle
		case c.Paused:
			statusText, stStyle = "Paused", purpleStyle
		case !c.Ready:
			statusText, stStyle = "NotReady", warnStyle
		}
		modeWord := "PUSH"
		if c.PullMode {
			modeWord = "PULL"
		}
		filterText := strings.Join([]string{short, flat(c.ClusterType), ver, statusText, modeWord}, " ")

		items = append(items, pickerItem{
			filterText: filterText,
			current:    isCurrent,
			render: func(width int, selected bool) string {
				bg := lipgloss.NewStyle()
				if selected {
					bg = cursorRowStyle
				}
				mark := bg.Render("  ")
				if selected {
					mark = on(bg, accentStyle, "▌ ")
				}
				curDot := bg.Render("  ")
				if isCurrent {
					curDot = on(bg, okStyle, "● ")
				}
				left := mark + curDot + on(bg, gStyle, pad(glyph, 2))

				modeBadge := softBadge(bg, selected, "PUSH", 4, cAccent, cTintAccent)
				if c.PullMode {
					modeBadge = softBadge(bg, selected, "PULL", 4, cDone, cTintDone)
				}
				rightParts := []string{on(bg, stStyle, pad(statusText, 8)), modeBadge}
				if ver != "" {
					rightParts = append(rightParts, on(bg, dimStyle, pad(ver, 8)))
				}
				right := strings.Join(rightParts, bg.Render(" "))
				room := max(width-cells(left)-cells(right)-1, 8)
				label := on(bg, boldStyle.Bold(selected || isCurrent), ansi.Truncate(short, room, "…"))
				gap := max(width-cells(left)-cells(label)-cells(right), 1)
				return ansi.Truncate(left+label+bg.Render(strings.Repeat(" ", gap))+right, width, "")
			},
			onSelect: func() tea.Msg {
				return setClusterFiltMsg{key: ckey, label: short}
			},
		})
	}
	return newPickerBase(isDark, pickCluster, "Scope to Managed Cluster", "filter clusters…", items)
}

func (p *pickerOverlay) Init() tea.Cmd {
	return p.input.Focus()
}

func (p *pickerOverlay) setSize(width, height int) {
	p.width = width
	p.height = height
}

func (p *pickerOverlay) Update(msg tea.Msg) (cmd tea.Cmd, done bool, result tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch msg.String() {
		case "esc":
			return nil, true, nil
		case "enter":
			if len(p.filtered) == 0 || p.cursor < 0 || p.cursor >= len(p.filtered) {
				return nil, false, nil
			}
			fn := p.filtered[p.cursor].onSelect
			return nil, true, fn
		case "ctrl+s":
			if len(p.filtered) == 0 || p.cursor < 0 || p.cursor >= len(p.filtered) {
				return nil, false, nil
			}
			if fn := p.filtered[p.cursor].onPin; fn != nil {
				return nil, true, fn
			}
			return nil, false, nil
		case "down", "ctrl+j", "ctrl+n", "tab":
			p.move(1)
			return nil, false, nil
		case "up", "ctrl+k", "ctrl+p", "shift+tab":
			p.move(-1)
			return nil, false, nil
		case "pgdown", "ctrl+d":
			p.moveClamp(5)
			return nil, false, nil
		case "pgup", "ctrl+u":
			p.moveClamp(-5)
			return nil, false, nil
		}
		before := p.input.Value()
		p.input, cmd = p.input.Update(msg)
		if p.input.Value() != before {
			p.applyFilter()
		}
		return cmd, false, nil

	case tea.PasteMsg:
		before := p.input.Value()
		p.input, cmd = p.input.Update(msg)
		if p.input.Value() != before {
			p.applyFilter()
		}
		return cmd, false, nil
	}

	p.input, cmd = p.input.Update(msg)
	return cmd, false, nil
}

func (p *pickerOverlay) move(delta int) {
	n := len(p.filtered)
	if n == 0 {
		return
	}
	p.cursor = ((p.cursor+delta)%n + n) % n
}

func (p *pickerOverlay) moveClamp(delta int) {
	n := len(p.filtered)
	if n == 0 {
		return
	}
	p.cursor = min(max(p.cursor+delta, 0), n-1)
}

func (p *pickerOverlay) applyFilter() {
	q := strings.TrimSpace(p.input.Value())
	if q == "" {
		p.filtered = slices.Clone(p.all)
		p.cursor = 0
		for i, it := range p.filtered {
			if it.current {
				p.cursor = i
				break
			}
		}
		p.offset = 0
		return
	}

	type scored struct {
		item  pickerItem
		score int
	}
	var matches []scored
	for _, it := range p.all {
		if sc, ok := fuzzyScore(it.filterText, q); ok {
			matches = append(matches, scored{item: it, score: sc})
		}
	}
	slices.SortStableFunc(matches, func(a, b scored) int {
		return b.score - a.score
	})
	p.filtered = make([]pickerItem, len(matches))
	for i, m := range matches {
		p.filtered[i] = m.item
	}
	p.cursor = 0
	p.offset = 0
}

// fuzzyScore returns a match score and true if all runes of query appear in haystack in order.
func fuzzyScore(haystack, query string) (int, bool) {
	h := strings.ToLower(haystack)
	q := strings.ToLower(query)
	if q == "" {
		return 0, true
	}
	if h == q {
		return 1000, true
	}
	if strings.HasPrefix(h, q) {
		return 800 - len(h), true
	}
	if idx := strings.Index(h, q); idx >= 0 {
		return 600 - idx, true
	}

	hr := []rune(h)
	qr := []rune(q)
	hi, score, streak := 0, 0, 0
	for _, r := range qr {
		found := false
		for hi < len(hr) {
			if hr[hi] == r {
				found = true
				score += 10 + streak*5
				if hi == 0 || !unicode.IsLetter(hr[hi-1]) && !unicode.IsDigit(hr[hi-1]) {
					score += 15
				}
				streak++
				hi++
				break
			}
			streak = 0
			hi++
		}
		if !found {
			return 0, false
		}
	}
	return score - len(hr), true
}

func (p *pickerOverlay) View() string {
	boxW := 74
	if p.width > 0 {
		boxW = min(max(p.width-6, 40), 82)
		if boxW > p.width-2 {
			boxW = max(p.width-2, 24)
		}
	}
	innerW := max(boxW-boxStyle.GetHorizontalFrameSize(), 20)
	p.input.SetWidth(max(innerW-lipgloss.Width(p.input.Prompt)-1, 10))

	maxRows := 12
	if p.height > 0 {
		maxRows = min(maxRows, max(p.height-boxStyle.GetVerticalFrameSize()-6, 3))
	}

	if p.cursor < p.offset {
		p.offset = p.cursor
	}
	if p.cursor >= p.offset+maxRows {
		p.offset = p.cursor - maxRows + 1
	}
	if p.offset < 0 {
		p.offset = 0
	}

	countText := fmt.Sprintf("%d/%d", len(p.filtered), len(p.all))
	header := spread(accentStyle.Render(p.title), dimStyle.Render(countText), innerW)
	sep := ruleStyle.Render(strings.Repeat("─", innerW))

	var body []string
	body = append(body, header, p.input.View(), sep)

	if len(p.filtered) == 0 {
		body = append(body, dimStyle.Render("  No matching entries"))
	} else {
		end := min(p.offset+maxRows, len(p.filtered))
		for i := p.offset; i < end; i++ {
			row := p.filtered[i].render(innerW, i == p.cursor)
			body = append(body, pad(row, innerW))
		}
		if len(p.filtered) > maxRows {
			hint := fmt.Sprintf("showing %d–%d of %d", p.offset+1, end, len(p.filtered))
			body = append(body, dimStyle.Render(hint))
		}
	}

	body = append(body, sep)
	hintText := "↑↓ / ctrl+j,k move · enter select · esc cancel"
	if p.kind == pickContext {
		hintText = "↑↓ / ctrl+j,k move · enter select · ctrl+s pin default · esc cancel"
	}
	footer := dimStyle.Render(hintText)
	body = append(body, ansi.Truncate(footer, innerW, "…"))

	return boxStyle.Render(strings.Join(body, "\n"))
}
