package ui

import (
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type page struct {
	rows  []string
	width int
	stops []int // line indices of section headers for ] / [ jumping
}

func newPage() page { return page{} }

func (p *page) add(text string) {
	if text == "" {
		return
	}
	for _, l := range strings.Split(text, "\n") {
		p.rows = append(p.rows, l)
		p.width = max(p.width, cells(l))
	}
}

func (p *page) blank() {
	p.rows = append(p.rows, "")
}

func (p *page) section(title string, width int) {
	if len(p.rows) > 0 {
		p.blank()
	}
	p.stops = append(p.stops, len(p.rows))
	p.add(sectionHeader(title, width))
}

// pager is a tuig-style viewport that cuts, pads, and highlights search matches only on visible lines.
type pager struct {
	viewport.Model
	page      page
	found     map[string][]int
	searching bool
	searchIn  textinput.Model
	query     string
	matchIdx  int
	scroll    int
}

func newPager(isDark bool) pager {
	in := textinput.New()
	in.Prompt = "/"
	in.SetStyles(inputStyles(isDark))
	return pager{
		Model:    viewport.New(),
		searchIn: in,
	}
}

func (p *pager) show(pg page) {
	if len(pg.rows) != len(p.page.rows) || pg.width != p.page.width {
		blank := make([]string, max(len(pg.rows), 1))
		blank[0] = strings.Repeat(" ", pg.width)
		p.SetContentLines(blank)
	}
	p.found = nil
	p.page = pg
	if p.PastBottom() {
		p.GotoBottom()
	}
}

func (p *pager) Typing() bool { return p.searching }

func (p *pager) handleKey(msg tea.KeyPressMsg, count int) (tea.Cmd, bool) {
	if p.searching {
		switch msg.String() {
		case "esc":
			p.searching = false
			p.searchIn.Blur()
			return nil, true
		case "enter":
			p.searching = false
			p.searchIn.Blur()
			p.query = p.searchIn.Value()
			p.matchIdx = 0
			p.jumpMatch(0)
			return nil, true
		}
		var cmd tea.Cmd
		p.searchIn, cmd = p.searchIn.Update(msg)
		return cmd, true
	}

	switch msg.String() {
	case "/":
		p.searching = true
		p.searchIn.SetValue(p.query)
		return p.searchIn.Focus(), true
	case "n":
		p.jumpMatch(max(count, 1))
		return nil, true
	case "N":
		p.jumpMatch(-max(count, 1))
		return nil, true
	case "j", "down":
		p.ScrollDown(max(count, 1))
		return nil, true
	case "k", "up":
		p.ScrollUp(max(count, 1))
		return nil, true
	case "h", "left", "zh":
		p.ScrollLeft(max(count, 1) * 4)
		return nil, true
	case "l", "right", "zl":
		p.ScrollRight(max(count, 1) * 4)
		return nil, true
	case "ctrl+d":
		p.ScrollDown(scrollStep(&p.scroll, count, max(p.Height()/2, 1)))
		return nil, true
	case "ctrl+u":
		p.ScrollUp(scrollStep(&p.scroll, count, max(p.Height()/2, 1)))
		return nil, true
	case "ctrl+f", "pgdown":
		p.ScrollDown(max(count, 1) * max(p.Height(), 1))
		return nil, true
	case "ctrl+b", "pgup":
		p.ScrollUp(max(count, 1) * max(p.Height(), 1))
		return nil, true
	case "gg", "home":
		if count > 0 {
			p.SetYOffset(max(count-1, 0))
		} else {
			p.GotoTop()
		}
		return nil, true
	case "G", "end":
		if count > 0 {
			p.SetYOffset(max(count-1, 0))
		} else {
			p.GotoBottom()
		}
		return nil, true
	case "]":
		p.jumpStop(max(count, 1))
		return nil, true
	case "[":
		p.jumpStop(-max(count, 1))
		return nil, true
	case "esc":
		if p.query != "" {
			p.query = ""
			return nil, true
		}
	}
	return nil, false
}

func scrollStep(saved *int, count, half int) int {
	if count > 0 {
		*saved = count
	}
	if *saved > 0 {
		return *saved
	}
	return max(half, 1)
}

func (p *pager) jumpStop(delta int) {
	if len(p.page.stops) == 0 {
		return
	}
	y := p.YOffset()
	idx := 0
	if delta > 0 {
		idx = len(p.page.stops) - 1
		for i, s := range p.page.stops {
			if s > y {
				idx = min(i+delta-1, len(p.page.stops)-1)
				break
			}
		}
	} else {
		for i := len(p.page.stops) - 1; i >= 0; i-- {
			if p.page.stops[i] < y {
				idx = max(i+delta+1, 0)
				break
			}
		}
	}
	p.SetYOffset(p.page.stops[idx])
}

func (p *pager) hits(query string) []int {
	if query == "" {
		return nil
	}
	if h, ok := p.found[query]; ok {
		return h
	}
	var h []int
	for i, r := range p.page.rows {
		if strings.Contains(searchText(r, query), query) {
			h = append(h, i)
		}
	}
	if p.found == nil {
		p.found = map[string][]int{}
	}
	p.found[query] = h
	return h
}

func (p *pager) jumpMatch(delta int) {
	h := p.hits(p.query)
	if len(h) == 0 {
		return
	}
	p.matchIdx = ((p.matchIdx+delta)%len(h) + len(h)) % len(h)
	row := h[p.matchIdx]
	p.SetYOffset(max(row-p.Height()/4, 0))
}

func (p *pager) View() string {
	left, width := p.XOffset(), p.Width()
	if width <= 0 || p.Height() <= 0 {
		return ""
	}
	top := min(p.YOffset(), len(p.page.rows))
	end := min(top+p.Height(), len(p.page.rows))
	rows := p.page.rows[top:end]

	curRow := -1
	if p.query != "" {
		if h := p.hits(p.query); len(h) > 0 && p.matchIdx < len(h) {
			curRow = h[p.matchIdx]
		}
	}

	lines := make([]string, p.Height())
	for i, r := range rows {
		l := r
		if left > 0 || cells(l) > width {
			l = cut(l, left, left+width)
		}
		if p.query != "" {
			st := matchStyle
			if top+i == curRow {
				st = currentMatchStyle
			}
			l = markMatches(l, r, p.query, left, left+width, st)
		}
		lines[i] = pad(l, width)
	}
	for i := len(rows); i < len(lines); i++ {
		lines[i] = strings.Repeat(" ", width)
	}
	return strings.Join(lines, "\n")
}

func (p *pager) searchBar(width int) string {
	if p.searching {
		return fill(p.searchIn.View(), width)
	}
	if p.query != "" {
		h := p.hits(p.query)
		return fill(on(barStyle, accentStyle, "/"+p.query)+barStyle.Render(" · "+countWord(len(h), "match")), width)
	}
	return ""
}

func searchText(line, query string) string {
	if strings.IndexByte(line, '\x1b') >= 0 {
		line = ansi.Strip(line)
	}
	if strings.ToLower(query) == query {
		line = strings.ToLower(line)
	}
	return line
}

func markMatches(line, text, query string, left, right int, style lipgloss.Style) string {
	text = searchText(text, query)
	size := cells(query)
	if size == 0 {
		return line
	}
	var ranges []lipgloss.Range
	for at := 0; at < right; {
		j := strings.Index(text, query)
		if j < 0 {
			break
		}
		at += cells(text[:j])
		if from, to := max(at, left), min(at+size, right); from < to {
			ranges = append(ranges, lipgloss.NewRange(from-left, to-left, style))
		}
		at += size
		text = text[j+len(query):]
	}
	if len(ranges) == 0 {
		return line
	}
	return lipgloss.StyleRanges(line, ranges...)
}

var (
	keyPagerSearch = key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "search"))
	keyPagerNext   = key.NewBinding(key.WithKeys("n", "N"), key.WithHelp("n/N", "next/prev match"))
	keyPagerSec    = key.NewBinding(key.WithKeys("]", "["), key.WithHelp("]/[", "next/prev section"))
)
