package ui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nilpntr/svtui/internal/sveltos"
)

const (
	dagRow    = 4  // 3-row box plus 1 blank row below
	dagName   = 22 // max display cells for node name
	dagSub    = 14 // max display cells for node sublabel
	dagSpark  = 6  // cells between animated sparks on active edges
	dagReveal = 8  // frames for left-to-right reveal animation
	dagTracks = 6  // exact track crossing minimization threshold
)

const (
	dagUp uint8 = 1 << iota
	dagDown
	dagLeft
	dagRight
)

var (
	dagLines = []rune(" │││─╯╮┤─╰╭├─┴┬┼") // indexed by bitmask of leaving directions
	dagHeavy = []rune(" ┃┃┃━┛┓┫━┗┏┣━┻┳╋")
	dagSpin  = []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
	// Box drawing runes: TL, TR, BL, BR, H, V, outgoing tee.
	dagRound = []rune("╭╮╰╯─│├")
	dagThick = []rune("┏┓┗┛━┃┣")
)

// dagInk determines cell foreground style; when lines overlap, higher ink wins.
type dagInk uint8

const (
	dagInkDim dagInk = iota
	dagInkOK
	dagInkPurple
	dagInkWarn
	dagInkErr
	dagInkAccent
	dagInkSpark
)

func (k dagInk) style() lipgloss.Style {
	switch k {
	case dagInkOK:
		return okStyle
	case dagInkPurple:
		return purpleStyle
	case dagInkWarn:
		return warnStyle
	case dagInkErr:
		return errStyle
	case dagInkAccent:
		return accentStyle
	case dagInkSpark:
		return boldStyle
	}
	return dimStyle
}

func healthInk(h sveltos.HealthLevel) dagInk {
	switch h {
	case sveltos.HealthHealthy:
		return dagInkOK
	case sveltos.HealthProgressing, sveltos.HealthWarning:
		return dagInkWarn
	case sveltos.HealthFailed:
		return dagInkErr
	case sveltos.HealthPaused:
		return dagInkPurple
	default:
		return dagInkDim
	}
}

// dagNodeSpec describes one interactive node in a Sveltos workflow DAG.
type dagNodeSpec struct {
	ID, Name, Sublabel string
	Health             sveltos.HealthLevel
	Active             bool
	Open               func() screen
}

// dagEdgeSpec describes a directed dependency/flow edge between two nodes.
type dagEdgeSpec struct {
	From, To string
	Label    string
}

type dagGraph struct {
	nodes     []dagNode
	paths     []dagPath
	links     []uint8 // bitmask of line segments leaving each cell
	order     []int   // real node indices ordered column by column, top to bottom
	idIdx     map[string]int
	inCnt     map[string]int
	outCnt    map[string]int
	w, h      int
	glyphBuf  []rune
	inkBuf    []dagInk
	labelsBuf map[int]dagCellLabel
}

type dagNode struct {
	spec      dagNodeSpec
	name      string // sanitized display name
	sublabel  string // sanitized display sublabel
	idleLabel string // cached interior text when not selected and not active
	pass      bool   // true for pass-through routing dummy node
	layer     int
	slot      int
	x, y, w   int
	in, out   bool
}

type dagPath struct {
	from, to   int
	label      string
	cells      []int
	minY, maxY int
}

type dagTrack struct{ from, to []int }

type dagCellLabel struct {
	text string
	w    int
}

func newDagGraph(specs []dagNodeSpec, edges []dagEdgeSpec) *dagGraph {
	g := &dagGraph{
		inCnt:  map[string]int{},
		outCnt: map[string]int{},
	}
	if len(specs) == 0 {
		return g
	}

	// Deduplicate nodes by ID while preserving caller order.
	idToIdx := make(map[string]int, len(specs))
	unique := make([]dagNodeSpec, 0, len(specs))
	for _, s := range specs {
		if s.ID == "" {
			continue
		}
		if _, dup := idToIdx[s.ID]; dup {
			continue
		}
		idToIdx[s.ID] = len(unique)
		unique = append(unique, s)
	}
	if len(unique) == 0 {
		return g
	}

	// Build predecessor adjacency list (needs[to] = list of from indices).
	needs := make([][]int, len(unique))
	edgeLabels := map[[2]int]string{}
	for _, e := range edges {
		u, okU := idToIdx[e.From]
		v, okV := idToIdx[e.To]
		if !okU || !okV || u == v {
			continue
		}
		if !slices.Contains(needs[v], u) {
			needs[v] = append(needs[v], u)
			g.outCnt[e.From]++
			g.inCnt[e.To]++
		}
		if e.Label != "" {
			edgeLabels[[2]int{u, v}] = flat(e.Label)
		}
	}

	layers := dagLayers(needs)
	direct := dagDirect(needs)

	boxIdx := make([]int, len(unique))
	for i, s := range unique {
		boxIdx[i] = g.add(dagNode{
			spec:     s,
			name:     flat(s.Name),
			sublabel: flat(s.Sublabel),
			layer:    layers[i],
		})
	}

	// Insert shared pass-through dummy nodes for edges spanning multiple columns.
	var chains [][]int
	var chainLabels []string
	passes := map[[2]int]int{}
	for v := range unique {
		for _, u := range direct[v] {
			if layers[u] >= layers[v] {
				continue // skip cycle back-edges to keep layout strictly left-to-right
			}
			a, b := boxIdx[u], boxIdx[v]
			chain := []int{a}
			for l := layers[u] + 1; l < layers[v]; l++ {
				p, ok := passes[[2]int{a, l}]
				if !ok {
					p = g.add(dagNode{pass: true, layer: l})
					passes[[2]int{a, l}] = p
				}
				chain = append(chain, p)
			}
			chains = append(chains, append(chain, b))
			chainLabels = append(chainLabels, edgeLabels[[2]int{u, v}])
		}
	}

	g.place(chains, chainLabels)
	return g
}

func (g *dagGraph) add(n dagNode) int {
	g.nodes = append(g.nodes, n)
	return len(g.nodes) - 1
}

// dagLayers assigns each node to the longest path length from a root (cycle-safe).
func dagLayers(needs [][]int) []int {
	layers := make([]int, len(needs))
	state := make([]int8, len(needs)) // 1 while visiting, 2 when done
	var walk func(i int) int
	walk = func(i int) int {
		if state[i] == 0 {
			state[i] = 1
			for _, n := range needs[i] {
				if state[n] != 1 {
					layers[i] = max(layers[i], walk(n)+1)
				}
			}
			state[i] = 2
		}
		return layers[i]
	}
	for i := range needs {
		walk(i)
	}
	return layers
}

// dagDirect computes transitive reduction, dropping redundant edges implied by longer paths.
func dagDirect(needs [][]int) [][]int {
	above := make([]map[int]bool, len(needs))
	var walk func(i int) map[int]bool
	walk = func(i int) map[int]bool {
		if above[i] == nil {
			above[i] = map[int]bool{}
			set := map[int]bool{}
			for _, n := range needs[i] {
				set[n] = true
				for k := range walk(n) {
					set[k] = true
				}
			}
			above[i] = set
		}
		return above[i]
	}
	out := make([][]int, len(needs))
	for i, ns := range needs {
		for _, n := range ns {
			if !slices.ContainsFunc(ns, func(m int) bool { return m != n && walk(m)[n] }) {
				out[i] = append(out[i], n)
			}
		}
	}
	return out
}

func dagNodeWidth(n dagNode) int {
	nameW := min(ansi.StringWidth(n.name), dagName)
	w := 7 + nameW // borders, glyph, name, and padding spaces for spread
	if n.sublabel != "" {
		subW := min(ansi.StringWidth(n.sublabel), dagSub)
		w += 1 + subW
	}
	return max(w, 12)
}

func (g *dagGraph) place(chains [][]int, chainLabels []string) {
	type span struct{ from, to int }
	var spans []span
	seen := map[span]bool{}
	for _, c := range chains {
		for i := 1; i < len(c); i++ {
			if s := (span{c[i-1], c[i]}); !seen[s] {
				seen[s] = true
				spans = append(spans, s)
			}
		}
	}

	depth := 0
	for _, n := range g.nodes {
		depth = max(depth, n.layer)
	}
	cols := make([][]int, depth+1)
	for i, n := range g.nodes {
		cols[n.layer] = append(cols[n.layer], i)
	}
	preds := make([][]int, len(g.nodes))
	for _, s := range spans {
		preds[s.to] = append(preds[s.to], s.from)
		g.nodes[s.from].out, g.nodes[s.to].in = true, true
	}

	// Barycenter ordering within each column to minimize edge crossings.
	mean := func(i int) float64 {
		sum := 0
		for _, p := range preds[i] {
			sum += g.nodes[p].slot
		}
		return float64(sum) / float64(max(len(preds[i]), 1))
	}
	for _, col := range cols {
		slices.SortStableFunc(col, func(a, b int) int { return cmp.Compare(mean(a), mean(b)) })
		next := 0
		for _, i := range col {
			g.nodes[i].slot = max(int(mean(i)), next)
			next = g.nodes[i].slot + 1
		}
	}

	// Group inter-column edges into vertical tracks and minimize crossings per gap.
	tracks := make([][]dagTrack, depth)
	for l := range tracks {
		var targets []int
		from := map[int][]int{}
		for _, s := range spans {
			if g.nodes[s.from].layer == l {
				if from[s.to] == nil {
					targets = append(targets, s.to)
				}
				from[s.to] = append(from[s.to], s.from)
			}
		}
		var ts []dagTrack
		for _, t := range targets {
			src := slices.Sorted(slices.Values(from[t]))
			if i := slices.IndexFunc(ts, func(o dagTrack) bool { return slices.Equal(o.from, src) }); i >= 0 {
				ts[i].to = append(ts[i].to, t)
			} else {
				ts = append(ts, dagTrack{from: src, to: []int{t}})
			}
		}
		tracks[l] = g.arrange(ts)
	}

	colW := make([]int, depth+1)
	for _, n := range g.nodes {
		if !n.pass {
			colW[n.layer] = max(colW[n.layer], dagNodeWidth(n))
		}
	}
	for l := range colW {
		colW[l] = max(colW[l], 4)
	}

	colX := make([]int, depth+1)
	x := 2 // left margin
	for l := range colX {
		colX[l] = x
		x += colW[l]
		if l < depth {
			x += max(5, 2*len(tracks[l])+3)
		}
	}
	g.w = x + 2
	rows := 0
	for i := range g.nodes {
		n := &g.nodes[i]
		n.x, n.y, n.w = colX[n.layer], 1+n.slot*dagRow, colW[n.layer]
		rows = max(rows, n.slot+1)
	}
	g.h = 1 + rows*dagRow
	g.links = make([]uint8, g.w*g.h)

	port := func(i int) int { return g.nodes[i].y + 1 }
	segs := map[span][]int{}
	for l, ts := range tracks {
		s, e := colX[l]+colW[l], colX[l+1]-1
		for k, t := range ts {
			xt := s + 2 + 2*k
			lo, hi := port(t.from[0]), port(t.from[0])
			for _, i := range slices.Concat(t.from, t.to) {
				lo, hi = min(lo, port(i)), max(hi, port(i))
			}
			g.vline(xt, lo, hi)
			for _, u := range t.from {
				g.hline(port(u), s-1, xt)
			}
			for _, v := range t.to {
				g.hline(port(v), xt, e+1)
			}
			for _, u := range t.from {
				for _, v := range t.to {
					segs[span{u, v}] = g.route(port(u), port(v), s, xt, e)
				}
			}
		}
	}
	for _, n := range g.nodes {
		if n.pass {
			g.hline(n.y+1, n.x, n.x+n.w-1)
		}
	}
	for idx, c := range chains {
		var cells []int
		for i := 1; i < len(c); i++ {
			cells = append(cells, segs[span{c[i-1], c[i]}]...)
			if p := g.nodes[c[i]]; p.pass {
				for x := p.x + 1; x < p.x+p.w; x++ {
					cells = append(cells, (p.y+1)*g.w+x)
				}
			}
		}
		lbl := ""
		if idx < len(chainLabels) {
			lbl = chainLabels[idx]
		}
		minY, maxY := g.h, -1
		for _, cell := range cells {
			y := cell / g.w
			if y < minY {
				minY = y
			}
			if y > maxY {
				maxY = y
			}
		}
		g.paths = append(g.paths, dagPath{c[0], c[len(c)-1], lbl, cells, minY, maxY})
	}

	g.idIdx = make(map[string]int, len(g.nodes))
	for i, n := range g.nodes {
		if !n.pass {
			g.order = append(g.order, i)
			g.idIdx[n.spec.ID] = i
		}
	}
	slices.SortFunc(g.order, func(a, b int) int {
		return cmp.Or(cmp.Compare(g.nodes[a].layer, g.nodes[b].layer), cmp.Compare(g.nodes[a].slot, g.nodes[b].slot))
	})
}

// arrange orders vertical tracks in a gap to minimize crossings and unintended touches.
func (g *dagGraph) arrange(ts []dagTrack) []dagTrack {
	slot := func(i int) int { return g.nodes[i].slot }
	top := func(t dagTrack) int {
		y := slot(t.to[0])
		for _, v := range t.to {
			y = min(y, slot(v))
		}
		return y
	}
	slices.SortStableFunc(ts, func(a, b dagTrack) int { return cmp.Compare(top(a), top(b)) })
	if len(ts) < 2 || len(ts) > dagTracks {
		return ts
	}
	spans := make([][2]int, len(ts))
	for i, t := range ts {
		spans[i] = [2]int{slot(t.from[0]), slot(t.from[0])}
		for _, n := range slices.Concat(t.from, t.to) {
			spans[i] = [2]int{min(spans[i][0], slot(n)), max(spans[i][1], slot(n))}
		}
	}
	cost := func(a, b int) int {
		n := 0
		for _, u := range ts[b].from {
			if y := slot(u); y >= spans[a][0] && y <= spans[a][1] && !slices.Contains(ts[a].from, u) {
				n++
			}
		}
		for _, v := range ts[a].to {
			if y := slot(v); y >= spans[b][0] && y <= spans[b][1] {
				n++
			}
		}
		return n
	}
	var order, best []int
	least := -1
	used := make([]bool, len(ts))
	var walk func(sum int)
	walk = func(sum int) {
		if least >= 0 && sum >= least {
			return
		}
		if len(order) == len(ts) {
			best, least = slices.Clone(order), sum
			return
		}
		for i := range ts {
			if used[i] {
				continue
			}
			add := 0
			for _, d := range order {
				add += cost(d, i)
			}
			used[i], order = true, append(order, i)
			walk(sum + add)
			used[i], order = false, order[:len(order)-1]
		}
	}
	walk(0)
	out := make([]dagTrack, len(ts))
	for k, i := range best {
		out[k] = ts[i]
	}
	return out
}

func (g *dagGraph) hline(y, x1, x2 int) {
	if y < 0 || y >= g.h {
		return
	}
	for x := x1; x < x2; x++ {
		if x >= 0 && x+1 < g.w {
			g.links[y*g.w+x] |= dagRight
			g.links[y*g.w+x+1] |= dagLeft
		}
	}
}

func (g *dagGraph) vline(x, y1, y2 int) {
	if x < 0 || x >= g.w {
		return
	}
	for y := y1; y < y2; y++ {
		if y >= 0 && y+1 < g.h {
			g.links[y*g.w+x] |= dagDown
			g.links[(y+1)*g.w+x] |= dagUp
		}
	}
}

func (g *dagGraph) route(from, to, s, x, e int) []int {
	var cells []int
	for c := s; c <= x; c++ {
		cells = append(cells, from*g.w+c)
	}
	for y := from; y != to; {
		y += cmp.Compare(to, from)
		cells = append(cells, y*g.w+x)
	}
	for c := x + 1; c <= e+1; c++ {
		cells = append(cells, to*g.w+c)
	}
	return cells
}

func (g *dagGraph) findID(id string) int {
	if id == "" {
		return -1
	}
	if i, ok := g.idIdx[id]; ok {
		return i
	}
	return -1
}

func (g *dagGraph) view(selID string, frame, reveal, left, top, width, rows int) []string {
	if g.w == 0 || g.h == 0 || width <= 0 || rows <= 0 {
		return nil
	}
	endY := min(top+rows, g.h)
	if top >= endY {
		return nil
	}
	visH := endY - top
	visN := visH * g.w
	if cap(g.glyphBuf) < visN {
		g.glyphBuf = make([]rune, visN)
		g.inkBuf = make([]dagInk, visN)
	}
	glyph := g.glyphBuf[:visN]
	ink := g.inkBuf[:visN]
	base := top * g.w
	linksSlice := g.links[base : base+visN]
	for i, l := range linksSlice {
		glyph[i] = dagLines[l]
		ink[i] = dagInkDim
	}

	revealRight := g.w * min(reveal, dagReveal) / dagReveal
	right := min(left+width, revealRight)

	selIdx := g.findID(selID)
	if g.labelsBuf == nil {
		g.labelsBuf = make(map[int]dagCellLabel, 32)
	} else {
		clear(g.labelsBuf)
	}
	labels := g.labelsBuf
	for i := range g.nodes {
		n := &g.nodes[i]
		if n.pass || n.y+2 < top || n.y >= endY || n.x+n.w <= left || n.x >= right {
			continue
		}
		g.box(glyph, ink, labels, n, i == selIdx, frame, top, endY)
	}
	for _, p := range g.paths {
		if p.maxY < top || p.minY >= endY {
			continue
		}
		g.line(glyph, ink, p, selIdx, frame, base, base+visN)
	}

	out := make([]string, 0, visH)
	for vy := 0; vy < visH; vy++ {
		if right <= left {
			out = append(out, "")
			continue
		}
		rowOff := vy * g.w
		var b strings.Builder
		b.Grow(max((right-left)*2, 16))
		startX := 0
		if left > 0 {
			// If a label starts before left and crosses into [left, right), start from 0 and cut.
			startX = left
			for lx := max(0, left-dagName-dagSub-10); lx < left; lx++ {
				if l, ok := labels[rowOff+lx]; ok && lx+l.w > left {
					startX = 0
					break
				}
			}
		}
		for x := startX; x < right && x < g.w; {
			if l, ok := labels[rowOff+x]; ok {
				b.WriteString(l.text)
				x += l.w
				continue
			}
			k, segStart := ink[rowOff+x], x
			for x < right && x < g.w && ink[rowOff+x] == k {
				if _, ok := labels[rowOff+x]; ok {
					break
				}
				x++
			}
			b.WriteString(k.style().Render(string(glyph[rowOff+segStart : rowOff+x])))
		}
		if startX == left {
			out = append(out, b.String())
		} else {
			out = append(out, ansi.Cut(b.String(), left, right))
		}
	}
	return out
}

func (g *dagGraph) box(glyph []rune, ink []dagInk, labels map[int]dagCellLabel, n *dagNode, selected bool, frame, top, endY int) {
	parts, border := dagRound, healthInk(n.spec.Health)
	switch {
	case selected:
		parts, border = dagThick, dagInkAccent
	case n.spec.Active && border == dagInkDim:
		border = dagInkWarn
	}

	x2, y2 := n.x+n.w-1, n.y+2
	base := top * g.w
	limit := (endY - top) * g.w
	ring := make([]int, 0, 2*n.w+2)
	for x := n.x; x <= x2; x++ {
		ring = append(ring, n.y*g.w+x)
	}
	ring = append(ring, (n.y+1)*g.w+x2)
	for x := x2; x >= n.x; x-- {
		ring = append(ring, y2*g.w+x)
	}
	ring = append(ring, (n.y+1)*g.w+n.x)

	in, out := parts[5], parts[5]
	if n.in {
		in = '▶'
	}
	if n.out {
		out = parts[6]
	}
	for i, c := range ring {
		r := parts[4]
		switch {
		case i == 0:
			r = parts[0]
		case i == n.w-1:
			r = parts[1]
		case i == n.w:
			r = out
		case i == n.w+1:
			r = parts[3]
		case i == 2*n.w:
			r = parts[2]
		case i == 2*n.w+1:
			r = in
		}
		if vc := c - base; vc >= 0 && vc < limit {
			glyph[vc], ink[vc] = r, border
		}
	}

	// Animated clockwise chase around active node borders.
	if n.spec.Active && len(ring) > 0 {
		for k := range 3 {
			idx := ((frame-k)%len(ring) + len(ring)) % len(ring)
			if vc := ring[idx] - base; vc >= 0 && vc < limit {
				ink[vc] = dagInkSpark
			}
		}
	}

	if n.y+1 < top || n.y+1 >= endY {
		return
	}

	if !selected && !n.spec.Active && n.idleLabel != "" {
		labels[(n.y+1-top)*g.w+n.x+1] = dagCellLabel{text: n.idleLabel, w: n.w - 2}
		return
	}

	m, st := healthGlyph(n.spec.Health)
	if n.spec.Active {
		m = string(dagSpin[frame%len(dagSpin)])
		if n.spec.Health == sveltos.HealthUnknown {
			st = warnStyle
		}
	}

	nameSt := lipgloss.NewStyle()
	switch {
	case selected:
		nameSt = boldStyle
	case n.spec.Health == sveltos.HealthUnknown && !n.spec.Active:
		nameSt = dimStyle
	}

	nameText := ansi.Truncate(n.name, dagName, "…")
	subText := ansi.Truncate(n.sublabel, dagSub, "…")
	left := " " + st.Render(m) + " " + nameSt.Render(nameText)
	right := " "
	if subText != "" {
		right = mutedStyle.Render(subText) + " "
	}
	lbl := spread(left, right, n.w-2)
	if !selected && !n.spec.Active {
		n.idleLabel = lbl
	}
	labels[(n.y+1-top)*g.w+n.x+1] = dagCellLabel{
		text: lbl,
		w:    n.w - 2,
	}
}

func (g *dagGraph) line(glyph []rune, ink []dagInk, p dagPath, selIdx, frame, base, endCell int) {
	fromSpec := g.nodes[p.from].spec
	toSpec := g.nodes[p.to].spec

	k := healthInk(fromSpec.Health)
	if selIdx >= 0 && (p.from == selIdx || p.to == selIdx) {
		k = dagInkAccent
	}
	sparks := toSpec.Active
	last := len(p.cells) - 1
	for i, c := range p.cells {
		if c < base || c >= endCell {
			continue
		}
		vc := c - base
		kc := k
		if sparks && i%dagSpark == frame%dagSpark {
			kc = dagInkSpark
			if i < last { // preserve the entry arrow glyph
				glyph[vc] = dagHeavy[g.links[c]]
			}
		}
		if kc > ink[vc] {
			ink[vc] = kc
		}
	}
}

var (
	keyDagMove = key.NewBinding(key.WithKeys("h", "j", "k", "l", "left", "down", "up", "right"), key.WithHelp("h/j/k/l", "navigate"))
	keyDagPan  = key.NewBinding(key.WithKeys("H", "J", "K", "L"), key.WithHelp("H/J/K/L", "pan"))
	keyDagOpen = key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "open node"))
	keyDagJump = key.NewBinding(key.WithKeys("gg", "G"), key.WithHelp("gg/G", "first/last"))
)

// dagView renders and navigates an interactive Sugiyama DAG inside any screen.
type dagView struct {
	title  string
	nodes  []dagNodeSpec
	edges  []dagEdgeSpec
	g      *dagGraph
	selID  string
	frame  int
	reveal int
	x, y   int
	width  int
	height int
}

func newDagView(title string, nodes []dagNodeSpec, edges []dagEdgeSpec) *dagView {
	d := &dagView{
		title: title,
	}
	if frameEvery <= 0 {
		d.reveal = dagReveal
	}
	d.setData(nodes, edges)
	return d
}

func (d *dagView) setData(nodes []dagNodeSpec, edges []dagEdgeSpec) {
	d.nodes = nodes
	d.edges = edges
	d.g = newDagGraph(nodes, edges)
	if d.g.findID(d.selID) < 0 {
		if len(d.g.order) > 0 {
			d.selID = d.g.nodes[d.g.order[0]].spec.ID
		} else {
			d.selID = ""
		}
	}
	d.clampScroll()
}

func (d *dagView) setSize(width, height int) {
	d.width = width
	d.height = height
	d.clampScroll()
}

func (d *dagView) animating() bool {
	if d.g == nil || len(d.g.order) == 0 {
		return false
	}
	if d.reveal < dagReveal {
		return true
	}
	return slices.ContainsFunc(d.nodes, func(n dagNodeSpec) bool { return n.Active })
}

func (d *dagView) tick() {
	d.frame++
	if d.reveal < dagReveal {
		d.reveal++
	}
}

func (d *dagView) selectedNode() (dagNodeSpec, bool) {
	if d.g == nil {
		return dagNodeSpec{}, false
	}
	if idx := d.g.findID(d.selID); idx >= 0 {
		return d.g.nodes[idx].spec, true
	}
	return dagNodeSpec{}, false
}

func (d *dagView) graphRows() int {
	if d.height <= 3 {
		return max(d.height-1, 1)
	}
	return max(d.height-3, 1) // 1 title bar + 1 rule + 1 detail strip
}

func (d *dagView) clampScroll() {
	if d.g == nil {
		d.x, d.y = 0, 0
		return
	}
	w, h := max(d.width, 1), d.graphRows()
	d.x = min(max(d.x, 0), max(d.g.w-w, 0))
	d.y = min(max(d.y, 0), max(d.g.h-h, 0))
}

func (d *dagView) ensureVisible() {
	if d.g == nil {
		return
	}
	w, h := max(d.width, 1), d.graphRows()
	if i := d.g.findID(d.selID); i >= 0 {
		n := d.g.nodes[i]
		d.x = min(max(d.x, n.x+n.w+1-w), max(n.x-1, 0))
		d.y = min(max(d.y, n.y+4-h), max(n.y-1, 0))
	}
	d.clampScroll()
}

func (d *dagView) selectIdx(idx int) {
	if d.g == nil || idx < 0 || idx >= len(d.g.nodes) || d.g.nodes[idx].pass {
		return
	}
	d.selID = d.g.nodes[idx].spec.ID
	d.ensureVisible()
}

func (d *dagView) moveInColumn(delta int) {
	if d.g == nil || len(d.g.order) == 0 {
		return
	}
	at := d.g.findID(d.selID)
	if at < 0 {
		d.selectIdx(d.g.order[0])
		return
	}
	layer := d.g.nodes[at].layer
	var col []int
	pos := 0
	for _, i := range d.g.order {
		if d.g.nodes[i].layer == layer {
			if i == at {
				pos = len(col)
			}
			col = append(col, i)
		}
	}
	if len(col) == 0 {
		return
	}
	next := min(max(pos+delta, 0), len(col)-1)
	d.selectIdx(col[next])
}

func (d *dagView) moveColumn(delta int) {
	if d.g == nil || len(d.g.order) == 0 {
		return
	}
	at := d.g.findID(d.selID)
	if at < 0 {
		d.selectIdx(d.g.order[0])
		return
	}
	cur := d.g.nodes[at]
	best, far := -1, [2]int{}
	for _, i := range d.g.order {
		n := d.g.nodes[i]
		if (n.layer-cur.layer)*delta <= 0 {
			continue
		}
		distLayer := n.layer - cur.layer - delta
		if distLayer < 0 {
			distLayer = -distLayer
		}
		distSlot := n.slot - cur.slot
		if distSlot < 0 {
			distSlot = -distSlot
		}
		score := [2]int{distLayer, distSlot}
		if best < 0 || score[0] < far[0] || (score[0] == far[0] && score[1] < far[1]) {
			best, far = i, score
		}
	}
	if best >= 0 {
		d.selectIdx(best)
	}
}

func (d *dagView) handleKey(msg tea.KeyPressMsg, count int) (tea.Cmd, bool) {
	if d.g == nil || len(d.g.order) == 0 {
		return nil, false
	}
	step := max(count, 1)
	switch msg.String() {
	case "h", "left":
		d.moveColumn(-step)
		return nil, true
	case "l", "right":
		d.moveColumn(step)
		return nil, true
	case "j", "down":
		d.moveInColumn(step)
		return nil, true
	case "k", "up":
		d.moveInColumn(-step)
		return nil, true
	case "H":
		d.x -= step * 6
		d.clampScroll()
		return nil, true
	case "L":
		d.x += step * 6
		d.clampScroll()
		return nil, true
	case "K":
		d.y -= step * 2
		d.clampScroll()
		return nil, true
	case "J":
		d.y += step * 2
		d.clampScroll()
		return nil, true
	case "gg", "home":
		if count > 0 {
			d.selectIdx(d.g.order[min(count, len(d.g.order))-1])
		} else {
			d.selectIdx(d.g.order[0])
		}
		return nil, true
	case "G", "end":
		if count > 0 {
			d.selectIdx(d.g.order[min(count, len(d.g.order))-1])
		} else {
			d.selectIdx(d.g.order[len(d.g.order)-1])
		}
		return nil, true
	case "enter":
		if n, ok := d.selectedNode(); ok && n.Open != nil {
			return push(n.Open()), true
		}
		return nil, true
	case "y":
		if n, ok := d.selectedNode(); ok {
			return yankText("node "+flat(n.Name), flat(n.Name)), true
		}
		return nil, true
	}
	return nil, false
}

// handleClick selects the node box under local coordinates (x, y) if any.
func (d *dagView) handleClick(x, y int) bool {
	if d.g == nil || len(d.g.order) == 0 {
		return false
	}
	gx, gy := x+d.x, y-1+d.y // subtract 1 for title bar
	for _, i := range d.g.order {
		n := d.g.nodes[i]
		if gx >= n.x && gx < n.x+n.w && gy >= n.y && gy < n.y+3 {
			d.selectIdx(i)
			return true
		}
	}
	return false
}

func (d *dagView) Keys() []key.Binding {
	return []key.Binding{keyDagMove, keyDagOpen, keyDagPan}
}

func (d *dagView) Help() []key.Binding {
	return []key.Binding{keyDagMove, keyDagPan, keyDagOpen, keyDagJump}
}

func (d *dagView) View() string {
	if d.width <= 0 || d.height <= 0 {
		return ""
	}
	title := paneTitle(flat(d.title), true)
	var scrollHints []string
	if d.g != nil {
		gRows := d.graphRows()
		if d.x > 0 {
			scrollHints = append(scrollHints, "◀ H")
		}
		if d.x+d.width < d.g.w {
			scrollHints = append(scrollHints, "L ▶")
		}
		if d.y > 0 {
			scrollHints = append(scrollHints, "▲ K")
		}
		if d.y+gRows < d.g.h {
			scrollHints = append(scrollHints, "J ▼")
		}
	}
	panTag := ""
	panOnly := ""
	if len(scrollHints) > 0 {
		panOnly = on(barStyle, accentStyle, "pan "+strings.Join(scrollHints, " ")) + barStyle.Render(" ")
		panTag = on(barStyle, accentStyle, "pan "+strings.Join(scrollHints, " ")) + barStyle.Render(" · ")
	}
	legend := panTag +
		on(barStyle, okStyle, "✓") + barStyle.Render(" ok ") +
		on(barStyle, warnStyle, "●") + barStyle.Render(" active ") +
		on(barStyle, errStyle, "✗") + barStyle.Render(" fail ") +
		on(barStyle, purpleStyle, "⏸") + barStyle.Render(" paused ")
	header := title
	switch {
	case cells(title)+cells(legend)+1 <= d.width:
		header = fill(title, d.width-cells(legend)) + legend
	case d.width-cells(legend)-1 >= 14:
		trimmed := ansi.Truncate(title, d.width-cells(legend)-1, "…")
		header = fill(trimmed, d.width-cells(legend)) + legend
	case panOnly != "" && d.width-cells(panOnly)-1 >= 10:
		trimmed := ansi.Truncate(title, d.width-cells(panOnly)-1, "…")
		header = fill(trimmed, d.width-cells(panOnly)) + panOnly
	default:
		header = fill(ansi.Truncate(title, d.width, "…"), d.width)
	}

	gRows := d.graphRows()
	var body []string
	if d.g == nil || len(d.g.order) == 0 {
		body = append(body, "  "+mutedStyle.Render("No workflow nodes to display in current scope."))
	} else {
		body = d.g.view(d.selID, d.frame, d.reveal, d.x, d.y, d.width, gRows)
	}
	for len(body) < gRows {
		body = append(body, "")
	}

	lines := make([]string, 0, d.height)
	lines = append(lines, header)
	lines = append(lines, body[:gRows]...)

	if d.height >= 4 {
		lines = append(lines, ruleStyle.Render(strings.Repeat("─", d.width)))
		lines = append(lines, d.detailStrip())
	}
	return strings.Join(lines, "\n")
}

func (d *dagView) detailStrip() string {
	n, ok := d.selectedNode()
	if !ok {
		return fill(barStyle.Render(" No node selected"), d.width)
	}
	m, st := healthGlyph(n.Health)
	if n.Active {
		m = string(dagSpin[d.frame%len(dagSpin)])
	}
	left := barStyle.Render(" ") + on(barStyle, st, m+" "+n.Health.String()) +
		barStyle.Render(" · ") + on(barStyle, boldStyle, flat(n.Name))
	if n.Sublabel != "" {
		left += barStyle.Render(" · ") + on(barStyle, mutedStyle, flat(n.Sublabel))
	}

	right := ""
	if d.g != nil {
		inC, outC := d.g.inCnt[n.ID], d.g.outCnt[n.ID]
		right = barStyle.Render(fmt.Sprintf(" %d in · %d out ", inC, outC))
	}
	if n.Open != nil {
		right += on(barStyle, accentStyle, "[enter: open] ")
	}
	if cells(left)+cells(right) > d.width {
		avail := max(d.width-cells(right), 0)
		left = ansi.Truncate(left, avail, "…")
	}
	return fill(left, d.width-cells(right)) + right
}

// ---------------------------------------------------------------------------
// Sveltos DAG Builders
// ---------------------------------------------------------------------------

type dagBuilder struct {
	nodes []dagNodeSpec
	edges []dagEdgeSpec
	seen  map[string]bool
	eSeen map[[2]string]bool
}

func newDagBuilder() *dagBuilder {
	return &dagBuilder{
		seen:  map[string]bool{},
		eSeen: map[[2]string]bool{},
	}
}

func (b *dagBuilder) addNode(n dagNodeSpec) string {
	n.Name = flat(n.Name)
	n.Sublabel = flat(n.Sublabel)
	if n.Name == "" {
		n.Name = flat(n.ID)
	}
	if !b.seen[n.ID] {
		b.seen[n.ID] = true
		b.nodes = append(b.nodes, n)
	}
	return n.ID
}

func (b *dagBuilder) addEdge(from, to, label string) {
	if from == "" || to == "" || from == to {
		return
	}
	k := [2]string{from, to}
	if b.eSeen[k] {
		return
	}
	b.eSeen[k] = true
	b.edges = append(b.edges, dagEdgeSpec{From: from, To: to, Label: flat(label)})
}

func indexProfiles(profiles []sveltos.Profile) map[string]sveltos.Profile {
	m := make(map[string]sveltos.Profile, len(profiles))
	for _, p := range profiles {
		m[p.Key()] = p
	}
	return m
}

func indexClusters(clusters []sveltos.ManagedCluster) (byKey map[string]sveltos.ManagedCluster, byShort map[string]sveltos.ManagedCluster) {
	byKey = make(map[string]sveltos.ManagedCluster, len(clusters))
	byShort = make(map[string]sveltos.ManagedCluster, len(clusters))
	for _, c := range clusters {
		byKey[c.Key()] = c
		byShort[c.Short()] = c
	}
	return
}

func inferClusterType(ref sveltos.ObjectRef) string {
	if strings.EqualFold(ref.Kind, "SveltosCluster") || strings.EqualFold(ref.Kind, "Sveltos") {
		return "Sveltos"
	}
	return "Capi"
}

func featureHealth(fs sveltos.FeatureSummary) (sveltos.HealthLevel, bool) {
	switch {
	case sveltos.FeatureIsFailed(fs.Status):
		return sveltos.HealthFailed, false
	case sveltos.FeatureIsActive(fs.Status):
		return sveltos.HealthProgressing, true
	case fs.Status == sveltos.StatusBlocked:
		return sveltos.HealthWarning, false
	case fs.DriftHistory != nil && len(fs.DriftHistory.Resources) > 0:
		return sveltos.HealthWarning, false
	case fs.Status == sveltos.StatusProvisioned:
		return sveltos.HealthHealthy, false
	default:
		return sveltos.HealthUnknown, false
	}
}

func featureSublabel(fs sveltos.FeatureSummary) string {
	parts := []string{string(fs.Status)}
	if parts[0] == "" {
		parts[0] = "Pending"
	}
	if fs.FailureReason != "" {
		parts = append(parts, flat(fs.FailureReason))
	}
	if fs.ConsecutiveFailures > 1 {
		parts = append(parts, fmt.Sprintf("×%d", fs.ConsecutiveFailures))
	}
	if fs.DriftHistory != nil && len(fs.DriftHistory.Resources) > 0 {
		parts = append(parts, fmt.Sprintf("drift:%d", len(fs.DriftHistory.Resources)))
	}
	return strings.Join(parts, " · ")
}

func aggregateFeatureHealth(summaries []sveltos.ClusterSummary, featureID string, fallback sveltos.HealthLevel) (sveltos.HealthLevel, bool) {
	if len(summaries) == 0 {
		return fallback, false
	}
	found := false
	failed, active, warn, healthy := false, false, false, false
	for _, cs := range summaries {
		for _, fs := range cs.FeatureSummaries {
			if fs.FeatureID != featureID {
				continue
			}
			found = true
			lvl, act := featureHealth(fs)
			switch lvl {
			case sveltos.HealthFailed:
				failed = true
			case sveltos.HealthProgressing:
				active = active || act
			case sveltos.HealthWarning:
				warn = true
			case sveltos.HealthHealthy:
				healthy = true
			}
		}
	}
	if !found {
		return fallback, false
	}
	switch {
	case failed:
		return sveltos.HealthFailed, false
	case active:
		return sveltos.HealthProgressing, true
	case warn:
		return sveltos.HealthWarning, false
	case healthy:
		return sveltos.HealthHealthy, false
	default:
		return fallback, false
	}
}

// buildProfileDAG constructs the 5-layer workflow DAG for a Profile or ClusterProfile:
// Layer 0: Upstream DependsOn / TransitionFrom profiles
// Layer 1: This Profile
// Layer 2: Sources & Components (Templates, HelmCharts, PolicyRefs, Kustomizations, Checks)
// Layer 3: Matching Clusters / ClusterSummaries (highlighting FailedClusters)
// Layer 4: Feature outcomes or Rollout Summary
func buildProfileDAG(e *env, p sveltos.Profile) ([]dagNodeSpec, []dagEdgeSpec) {
	b := newDagBuilder()
	allProfiles := indexProfiles(e.snap.Profiles)
	byClusterKey, byClusterShort := indexClusters(e.snap.Clusters)
	summaries := sveltos.SummariesForProfile(p, e.snap.Summaries)
	rollup := sveltos.RollupProfile(p, e.snap.Summaries, allProfiles)

	// Layer 1: This Profile.
	sm, _ := syncModeShort(p.SyncMode)
	profSub := fmt.Sprintf("%s · T%d", sm, p.Tier)
	if p.Paused || p.ReconciliationSuspended {
		profSub += " · paused"
	}
	profID := b.addNode(dagNodeSpec{
		ID:       "profile:" + p.Key(),
		Name:     p.Name,
		Sublabel: profSub,
		Health:   rollup.Health,
		Active:   rollup.Health == sveltos.HealthProgressing,
	})

	// Layer 0: Upstream DependsOn & TransitionFrom profiles.
	for _, dep := range p.DependsOn {
		depKey := sveltos.ProfileKey(p.Kind, p.Namespace, dep)
		if dp, ok := allProfiles[depKey]; ok {
			dr := sveltos.RollupProfile(dp, e.snap.Summaries, allProfiles)
			kind, ns, name := dp.Kind, dp.Namespace, dp.Name
			id := b.addNode(dagNodeSpec{
				ID:       "dep:" + depKey,
				Name:     dp.Name,
				Sublabel: "dependsOn",
				Health:   dr.Health,
				Active:   dr.Health == sveltos.HealthProgressing,
				Open:     func() screen { return newProfileDetail(e, kind, ns, name) },
			})
			b.addEdge(id, profID, "dependsOn")
		} else {
			id := b.addNode(dagNodeSpec{
				ID:       "dep:" + depKey,
				Name:     dep,
				Sublabel: "missing dependsOn",
				Health:   sveltos.HealthFailed,
			})
			b.addEdge(id, profID, "dependsOn")
		}
	}
	for _, tr := range p.TransitionFrom {
		trKey := sveltos.ProfileKey(p.Kind, p.Namespace, tr)
		if tp, ok := allProfiles[trKey]; ok {
			trRoll := sveltos.RollupProfile(tp, e.snap.Summaries, allProfiles)
			kind, ns, name := tp.Kind, tp.Namespace, tp.Name
			id := b.addNode(dagNodeSpec{
				ID:       "tr:" + trKey,
				Name:     tp.Name,
				Sublabel: "transitionFrom",
				Health:   trRoll.Health,
				Active:   trRoll.Health == sveltos.HealthProgressing,
				Open:     func() screen { return newProfileDetail(e, kind, ns, name) },
			})
			b.addEdge(id, profID, "transitionFrom")
		} else {
			id := b.addNode(dagNodeSpec{
				ID:       "tr:" + trKey,
				Name:     tr,
				Sublabel: "transitionFrom",
				Health:   sveltos.HealthWarning,
			})
			b.addEdge(id, profID, "transitionFrom")
		}
	}

	// Layer 2: Sources & Components (grouped cleanly when many).
	var compIDs []string
	baseCompHealth := rollup.Health
	if baseCompHealth == sveltos.HealthFailed {
		baseCompHealth = sveltos.HealthUnknown
	}
	if len(p.TemplateResourceRefs) > 0 {
		if len(p.TemplateResourceRefs) <= 2 {
			for i, tr := range p.TemplateResourceRefs {
				name := tr.Identifier
				if name == "" {
					name = tr.Resource.Short()
				}
				id := b.addNode(dagNodeSpec{
					ID:       fmt.Sprintf("tmpl:%d", i),
					Name:     name,
					Sublabel: "templateRef",
					Health:   baseCompHealth,
				})
				b.addEdge(profID, id, "template")
				compIDs = append(compIDs, id)
			}
		} else {
			id := b.addNode(dagNodeSpec{
				ID:       "tmpl:group",
				Name:     fmt.Sprintf("TemplateRefs (%d)", len(p.TemplateResourceRefs)),
				Sublabel: p.TemplateResourceRefs[0].Identifier,
				Health:   baseCompHealth,
			})
			b.addEdge(profID, id, "template")
			compIDs = append(compIDs, id)
		}
	}

	helmHealth, helmActive := aggregateFeatureHealth(summaries, "Helm", baseCompHealth)
	if len(p.HelmCharts) > 0 {
		if len(p.HelmCharts) <= 3 {
			for i, hc := range p.HelmCharts {
				name := cmp.Or(hc.ReleaseName, hc.ChartName)
				sub := "helm"
				if hc.ChartVersion != "" {
					sub = "helm " + hc.ChartVersion
				}
				id := b.addNode(dagNodeSpec{
					ID:       fmt.Sprintf("helm:%d", i),
					Name:     name,
					Sublabel: sub,
					Health:   helmHealth,
					Active:   helmActive,
				})
				b.addEdge(profID, id, "helm")
				compIDs = append(compIDs, id)
			}
		} else {
			id := b.addNode(dagNodeSpec{
				ID:       "helm:group",
				Name:     fmt.Sprintf("Helm Charts (%d)", len(p.HelmCharts)),
				Sublabel: cmp.Or(p.HelmCharts[0].ReleaseName, p.HelmCharts[0].ChartName),
				Health:   helmHealth,
				Active:   helmActive,
			})
			b.addEdge(profID, id, "helm")
			compIDs = append(compIDs, id)
		}
	}

	resHealth, resActive := aggregateFeatureHealth(summaries, "Resources", baseCompHealth)
	if len(p.PolicyRefs) > 0 {
		if len(p.PolicyRefs) <= 3 {
			for i, pr := range p.PolicyRefs {
				name := cmp.Or(pr.Name, pr.Display())
				sub := cmp.Or(pr.Kind, "policyRef")
				id := b.addNode(dagNodeSpec{
					ID:       fmt.Sprintf("policy:%d", i),
					Name:     name,
					Sublabel: sub,
					Health:   resHealth,
					Active:   resActive,
				})
				b.addEdge(profID, id, "policy")
				compIDs = append(compIDs, id)
			}
		} else {
			id := b.addNode(dagNodeSpec{
				ID:       "policy:group",
				Name:     fmt.Sprintf("PolicyRefs (%d)", len(p.PolicyRefs)),
				Sublabel: cmp.Or(p.PolicyRefs[0].Kind, "resources"),
				Health:   resHealth,
				Active:   resActive,
			})
			b.addEdge(profID, id, "policy")
			compIDs = append(compIDs, id)
		}
	}

	kustHealth, kustActive := aggregateFeatureHealth(summaries, "Kustomize", baseCompHealth)
	if len(p.KustomizationRefs) > 0 {
		if len(p.KustomizationRefs) <= 2 {
			for i, kr := range p.KustomizationRefs {
				name := cmp.Or(kr.Name, kr.Display())
				id := b.addNode(dagNodeSpec{
					ID:       fmt.Sprintf("kust:%d", i),
					Name:     name,
					Sublabel: "kustomize",
					Health:   kustHealth,
					Active:   kustActive,
				})
				b.addEdge(profID, id, "kustomize")
				compIDs = append(compIDs, id)
			}
		} else {
			id := b.addNode(dagNodeSpec{
				ID:       "kust:group",
				Name:     fmt.Sprintf("Kustomizations (%d)", len(p.KustomizationRefs)),
				Sublabel: cmp.Or(p.KustomizationRefs[0].Kind, "kustomize"),
				Health:   kustHealth,
				Active:   kustActive,
			})
			b.addEdge(profID, id, "kustomize")
			compIDs = append(compIDs, id)
		}
	}

	if checkCnt := len(p.PreDeployChecks) + len(p.ValidateHealths); checkCnt > 0 {
		id := b.addNode(dagNodeSpec{
			ID:       "checks:group",
			Name:     fmt.Sprintf("Health Checks (%d)", checkCnt),
			Sublabel: fmt.Sprintf("%d pre / %d val", len(p.PreDeployChecks), len(p.ValidateHealths)),
			Health:   baseCompHealth,
		})
		b.addEdge(profID, id, "checks")
		compIDs = append(compIDs, id)
	}

	upstreamForClusters := compIDs
	if len(upstreamForClusters) == 0 {
		upstreamForClusters = []string{profID}
	}

	// Layer 3: Matching Clusters / ClusterSummaries.
	summaryByShort := map[string]sveltos.ClusterSummary{}
	for _, cs := range summaries {
		short := cs.ClusterName
		if cs.ClusterNamespace != "" {
			short = cs.ClusterNamespace + "/" + cs.ClusterName
		}
		summaryByShort[short] = cs
	}
	failedByShort := map[string]sveltos.FailedCluster{}
	for _, fc := range p.FailedClusters {
		failedByShort[fc.ClusterRef.Short()] = fc
	}

	type clusterTarget struct {
		short  string
		ref    sveltos.ObjectRef
		cs     *sveltos.ClusterSummary
		failed *sveltos.FailedCluster
		health sveltos.HealthLevel
		active bool
		sub    string
		openFn func() screen
		nodeID string
	}

	seenShort := map[string]bool{}
	var targets []clusterTarget
	addTarget := func(short string, ref sveltos.ObjectRef) {
		if short == "" || seenShort[short] {
			return
		}
		seenShort[short] = true
		ct := clusterTarget{short: short, ref: ref, health: sveltos.HealthUnknown}
		if fc, ok := failedByShort[short]; ok {
			fcCopy := fc
			ct.failed = &fcCopy
		}
		if cs, ok := summaryByShort[short]; ok {
			csCopy := cs
			ct.cs = &csCopy
			lvl, _ := sveltos.SummaryHealth(cs)
			ct.health = lvl
			ct.active = lvl == sveltos.HealthProgressing
			ct.sub = "summary · " + lvl.String()
			if ct.failed != nil {
				ct.health = sveltos.HealthFailed
				ct.active = false
				ct.sub = "sync failed"
			}
			csNS, csName := cs.Namespace, cs.Name
			ct.openFn = func() screen { return newSummaryDetail(e, csNS, csName) }
		} else {
			cType := inferClusterType(ref)
			cNS, cName := ref.Namespace, ref.Name
			if cl, ok := byClusterShort[short]; ok {
				cType, cNS, cName = cl.ClusterType, cl.Namespace, cl.Name
				lvl, _ := sveltos.ClusterHealth(cl)
				ct.health = lvl
				ct.sub = cl.ClusterType
			} else if cl, ok := byClusterKey[sveltos.ClusterKey(cType, cNS, cName)]; ok {
				cType, cNS, cName = cl.ClusterType, cl.Namespace, cl.Name
				lvl, _ := sveltos.ClusterHealth(cl)
				ct.health = lvl
				ct.sub = cl.ClusterType
			} else {
				ct.sub = "matching"
			}
			if ct.failed != nil {
				ct.health = sveltos.HealthFailed
				ct.sub = "sync failed"
			}
			ct.openFn = func() screen { return newClusterDetail(e, cType, cNS, cName) }
		}
		targets = append(targets, ct)
	}

	for _, fc := range p.FailedClusters {
		addTarget(fc.ClusterRef.Short(), fc.ClusterRef)
	}
	for _, mc := range p.MatchingClusters {
		addTarget(mc.Short(), mc)
	}
	for _, cs := range summaries {
		short := cs.ClusterName
		if cs.ClusterNamespace != "" {
			short = cs.ClusterNamespace + "/" + cs.ClusterName
		}
		kind := "Cluster"
		if strings.EqualFold(cs.ClusterType, "Sveltos") {
			kind = "SveltosCluster"
		}
		addTarget(short, sveltos.ObjectRef{Kind: kind, Namespace: cs.ClusterNamespace, Name: cs.ClusterName})
	}

	// Keep graph crisp on huge fleets: always show unhealthy/active targets, group excess healthy clusters.
	const maxClusterNodes = 10
	var clusterNodeIDs []string
	var groupedHealthy int
	for i := range targets {
		ct := &targets[i]
		if len(clusterNodeIDs) >= maxClusterNodes && ct.health == sveltos.HealthHealthy && !ct.active {
			groupedHealthy++
			continue
		}
		id := b.addNode(dagNodeSpec{
			ID:       "target:" + ct.short,
			Name:     ct.short,
			Sublabel: ct.sub,
			Health:   ct.health,
			Active:   ct.active,
			Open:     ct.openFn,
		})
		ct.nodeID = id
		for _, up := range upstreamForClusters {
			b.addEdge(up, id, "")
		}
		clusterNodeIDs = append(clusterNodeIDs, id)
	}
	if groupedHealthy > 0 {
		id := b.addNode(dagNodeSpec{
			ID:       "target:healthy-more",
			Name:     fmt.Sprintf("+%d Healthy Clusters", groupedHealthy),
			Sublabel: "provisioned",
			Health:   sveltos.HealthHealthy,
		})
		for _, up := range upstreamForClusters {
			b.addEdge(up, id, "")
		}
		clusterNodeIDs = append(clusterNodeIDs, id)
	}

	// Layer 4: Feature outcomes (detailed if <= 3 summaries, else rollout summary node).
	if len(summaries) > 0 && len(summaries) <= 3 {
		for _, ct := range targets {
			if ct.cs == nil || ct.nodeID == "" {
				continue
			}
			for _, fs := range ct.cs.FeatureSummaries {
				fHealth, fAct := featureHealth(fs)
				fid := b.addNode(dagNodeSpec{
					ID:       fmt.Sprintf("outcome:%s:%s", ct.short, fs.FeatureID),
					Name:     fs.FeatureID,
					Sublabel: featureSublabel(fs),
					Health:   fHealth,
					Active:   fAct,
					Open:     ct.openFn,
				})
				b.addEdge(ct.nodeID, fid, "")
			}
		}
	} else if len(clusterNodeIDs) > 0 {
		total := max(rollup.Matching, len(summaries))
		sub := fmt.Sprintf("%d/%d ok", rollup.Provisioned, total)
		if rollup.Failed > 0 {
			sub += fmt.Sprintf(" · %d✗", rollup.Failed)
		}
		if rollup.Drifted > 0 {
			sub += fmt.Sprintf(" · %d drift", rollup.Drifted)
		}
		sumID := b.addNode(dagNodeSpec{
			ID:       "rollout:summary",
			Name:     "Rollout Summary",
			Sublabel: sub,
			Health:   rollup.Health,
			Active:   rollup.Health == sveltos.HealthProgressing,
		})
		for _, cid := range clusterNodeIDs {
			b.addEdge(cid, sumID, "")
		}
	}

	return b.nodes, b.edges
}

// buildSummaryDAG constructs the full Sveltos reconciliation pipeline DAG for a ClusterSummary:
// Owner Profile + Target Cluster -> DependsOn -> TemplateResourceRefs -> PreDeployChecks ->
// Feature Deployers (Helm/Resources/Kustomize) -> Helm Releases / Deployed Resources / DryRun Report + ValidateHealths.
func buildSummaryDAG(e *env, cs sveltos.ClusterSummary) ([]dagNodeSpec, []dagEdgeSpec) {
	b := newDagBuilder()
	allProfiles := indexProfiles(e.snap.Profiles)
	byClusterKey, _ := indexClusters(e.snap.Clusters)
	sumHealth, _ := sveltos.SummaryHealth(cs)

	// Origin layer: Owner Profile + Target Cluster.
	ownerNS := ""
	if cs.OwnerKind == "Profile" {
		ownerNS = cs.Namespace
	}
	ownerKey := cs.OwnerKey()
	ownerHealth := sumHealth
	if p, ok := allProfiles[ownerKey]; ok {
		ownerHealth = sveltos.RollupProfile(p, e.snap.Summaries, allProfiles).Health
	}
	oKind, oNS, oName := cs.OwnerKind, ownerNS, cs.OwnerName
	ownerID := b.addNode(dagNodeSpec{
		ID:       "owner:" + ownerKey,
		Name:     cmp.Or(cs.OwnerName, "Owner Profile"),
		Sublabel: cmp.Or(cs.OwnerKind, "Profile"),
		Health:   ownerHealth,
		Active:   ownerHealth == sveltos.HealthProgressing,
		Open:     func() screen { return newProfileDetail(e, oKind, oNS, oName) },
	})

	cType, cNS, cName := cs.ClusterType, cs.ClusterNamespace, cs.ClusterName
	clusterShort := cName
	if cNS != "" {
		clusterShort = cNS + "/" + cName
	}
	clusterHealth := sveltos.HealthUnknown
	clusterSub := cmp.Or(cType, "Cluster")
	if cl, ok := byClusterKey[cs.TargetClusterKey()]; ok {
		clusterHealth, _ = sveltos.ClusterHealth(cl)
		if cl.Version != "" {
			clusterSub += " " + cl.Version
		}
	}
	clusterID := b.addNode(dagNodeSpec{
		ID:       "cluster:" + cs.TargetClusterKey(),
		Name:     cmp.Or(clusterShort, "Target Cluster"),
		Sublabel: clusterSub,
		Health:   clusterHealth,
		Open:     func() screen { return newClusterDetail(e, cType, cNS, cName) },
	})

	prevIDs := []string{ownerID, clusterID}

	// DependsOn gate (if present).
	if len(cs.DependsOn) > 0 {
		depHealth := sveltos.HealthHealthy
		depSub := "satisfied"
		lowDep := strings.ToLower(cs.Dependencies)
		if cs.Dependencies != "" &&
			!strings.EqualFold(cs.Dependencies, "no dependencies") &&
			!strings.Contains(lowDep, "all dependencies deployed") &&
			!strings.Contains(lowDep, "satisfied") {
			depHealth = sveltos.HealthWarning
			depSub = cs.Dependencies
		}
		var depIDs []string
		if len(cs.DependsOn) <= 2 {
			for _, dep := range cs.DependsOn {
				depKey := sveltos.ProfileKey(oKind, oNS, dep)
				dKind, dNS, dName := oKind, oNS, dep
				var openFn func() screen
				h := depHealth
				if _, ok := allProfiles[depKey]; ok {
					openFn = func() screen { return newProfileDetail(e, dKind, dNS, dName) }
				} else {
					h = sveltos.HealthFailed
				}
				id := b.addNode(dagNodeSpec{
					ID:       "dep:" + depKey,
					Name:     dep,
					Sublabel: "dependsOn · " + depSub,
					Health:   h,
					Open:     openFn,
				})
				for _, pID := range prevIDs {
					b.addEdge(pID, id, "dependsOn")
				}
				depIDs = append(depIDs, id)
			}
		} else {
			id := b.addNode(dagNodeSpec{
				ID:       "dep:group",
				Name:     fmt.Sprintf("DependsOn (%d)", len(cs.DependsOn)),
				Sublabel: depSub,
				Health:   depHealth,
			})
			for _, pID := range prevIDs {
				b.addEdge(pID, id, "dependsOn")
			}
			depIDs = append(depIDs, id)
		}
		prevIDs = depIDs
	}

	// TemplateResourceRefs stage (if present).
	if len(cs.TemplateResourceRefs) > 0 {
		var tmplIDs []string
		if len(cs.TemplateResourceRefs) <= 2 {
			for i, tr := range cs.TemplateResourceRefs {
				name := cmp.Or(tr.Identifier, tr.Resource.Short())
				id := b.addNode(dagNodeSpec{
					ID:       fmt.Sprintf("tmpl:%d", i),
					Name:     name,
					Sublabel: "templateRef",
					Health:   sveltos.HealthHealthy,
				})
				for _, pID := range prevIDs {
					b.addEdge(pID, id, "")
				}
				tmplIDs = append(tmplIDs, id)
			}
		} else {
			id := b.addNode(dagNodeSpec{
				ID:       "tmpl:group",
				Name:     fmt.Sprintf("TemplateRefs (%d)", len(cs.TemplateResourceRefs)),
				Sublabel: cs.TemplateResourceRefs[0].Identifier,
				Health:   sveltos.HealthHealthy,
			})
			for _, pID := range prevIDs {
				b.addEdge(pID, id, "")
			}
			tmplIDs = append(tmplIDs, id)
		}
		prevIDs = tmplIDs
	}

	// PreDeployChecks stage (if present).
	if len(cs.PreDeployChecks) > 0 {
		name := fmt.Sprintf("PreDeploy (%d)", len(cs.PreDeployChecks))
		if len(cs.PreDeployChecks) == 1 && cs.PreDeployChecks[0].Name != "" {
			name = cs.PreDeployChecks[0].Name
		}
		id := b.addNode(dagNodeSpec{
			ID:       "predeploy:checks",
			Name:     name,
			Sublabel: "preDeployCheck",
			Health:   sveltos.HealthHealthy,
		})
		for _, pID := range prevIDs {
			b.addEdge(pID, id, "")
		}
		prevIDs = []string{id}
	}

	// Feature Deployers: Helm / Resources / Kustomize.
	featNodes := map[string]string{}
	var featIDs []string
	if len(cs.FeatureSummaries) > 0 {
		for _, fs := range cs.FeatureSummaries {
			h, act := featureHealth(fs)
			if cs.Paused || cs.ReconciliationSuspended {
				h, act = sveltos.HealthPaused, false
			}
			id := b.addNode(dagNodeSpec{
				ID:       "feat:" + fs.FeatureID,
				Name:     fs.FeatureID,
				Sublabel: featureSublabel(fs),
				Health:   h,
				Active:   act,
			})
			for _, pID := range prevIDs {
				b.addEdge(pID, id, "")
			}
			featNodes[fs.FeatureID] = id
			featIDs = append(featIDs, id)
		}
	} else {
		// Synthesize pending feature deployers from spec if status has not reported yet.
		addSpecFeat := func(fid string, count int) {
			if count == 0 {
				return
			}
			id := b.addNode(dagNodeSpec{
				ID:       "feat:" + fid,
				Name:     fid,
				Sublabel: fmt.Sprintf("pending (%d)", count),
				Health:   sumHealth,
				Active:   sumHealth == sveltos.HealthProgressing,
			})
			for _, pID := range prevIDs {
				b.addEdge(pID, id, "")
			}
			featNodes[fid] = id
			featIDs = append(featIDs, id)
		}
		addSpecFeat("Helm", len(cs.HelmCharts))
		addSpecFeat("Resources", len(cs.PolicyRefs))
		addSpecFeat("Kustomize", len(cs.KustomizationRefs))
	}
	if len(featIDs) == 0 {
		featIDs = prevIDs
	}

	// Outcomes: Helm Releases, Deployed Resources (ClusterConfiguration), DryRun Report (ClusterReport), ValidateHealths.
	helmParent := featIDs
	if hid, ok := featNodes["Helm"]; ok {
		helmParent = []string{hid}
	}
	if len(cs.HelmReleaseSummaries) > 0 {
		if len(cs.HelmReleaseSummaries) <= 4 {
			for i, hr := range cs.HelmReleaseSummaries {
				h := sveltos.HealthHealthy
				sub := hr.Status
				if hr.ChartVersion != "" {
					sub = hr.ChartVersion + " · " + sub
				}
				if hr.Status == "Conflict" || hr.FailureMessage != "" {
					h = sveltos.HealthFailed
				} else if hr.NeedsRedeploy {
					h = sveltos.HealthWarning
					sub += " · drift"
				}
				id := b.addNode(dagNodeSpec{
					ID:       fmt.Sprintf("helmrel:%d:%s/%s", i, hr.ReleaseNamespace, hr.ReleaseName),
					Name:     cmp.Or(hr.ReleaseName, hr.ChartName),
					Sublabel: sub,
					Health:   h,
				})
				for _, pid := range helmParent {
					b.addEdge(pid, id, "")
				}
			}
		} else {
			bad, drift := 0, 0
			for _, hr := range cs.HelmReleaseSummaries {
				if hr.Status == "Conflict" || hr.FailureMessage != "" {
					bad++
				} else if hr.NeedsRedeploy {
					drift++
				}
			}
			h := sveltos.HealthHealthy
			sub := fmt.Sprintf("%d managing", len(cs.HelmReleaseSummaries)-bad)
			if bad > 0 {
				h = sveltos.HealthFailed
				sub = fmt.Sprintf("%d failed/conflict", bad)
			} else if drift > 0 {
				h = sveltos.HealthWarning
				sub += fmt.Sprintf(" · %d drift", drift)
			}
			id := b.addNode(dagNodeSpec{
				ID:       "helmrel:group",
				Name:     fmt.Sprintf("Helm Releases (%d)", len(cs.HelmReleaseSummaries)),
				Sublabel: sub,
				Health:   h,
			})
			for _, pid := range helmParent {
				b.addEdge(pid, id, "")
			}
		}
	}

	if cc := sveltos.FindClusterConfig(cs.ClusterType, cs.ClusterNamespace, cs.ClusterName, e.snap.Configs); cc != nil {
		for _, df := range cc.Profiles[ownerKey] {
			parents := featIDs
			if fid, ok := featNodes[df.FeatureID]; ok {
				parents = []string{fid}
			}
			if len(df.Resources) > 0 {
				id := b.addNode(dagNodeSpec{
					ID:       "deployed:res:" + df.FeatureID,
					Name:     fmt.Sprintf("%s Deployed", df.FeatureID),
					Sublabel: countWord(len(df.Resources), "resource"),
					Health:   sveltos.HealthHealthy,
				})
				for _, pid := range parents {
					b.addEdge(pid, id, "")
				}
			}
			if len(df.Charts) > 0 && len(cs.HelmReleaseSummaries) == 0 {
				id := b.addNode(dagNodeSpec{
					ID:       "deployed:charts:" + df.FeatureID,
					Name:     "Deployed Charts",
					Sublabel: countWord(len(df.Charts), "release"),
					Health:   sveltos.HealthHealthy,
				})
				for _, pid := range parents {
					b.addEdge(pid, id, "")
				}
			}
		}
	}

	if rep := sveltos.FindClusterReport(cs.OwnerKind, ownerNS, cs.OwnerName, cs.ClusterType, cs.ClusterNamespace, cs.ClusterName, e.snap.Reports); rep != nil {
		cr, up, del, conf, errs := sveltos.ReportSummary(*rep)
		sub := fmt.Sprintf("+%d ~%d -%d", cr, up, del)
		h := sveltos.HealthHealthy
		if conf > 0 || errs > 0 {
			h = sveltos.HealthFailed
			sub += fmt.Sprintf(" · %d err", conf+errs)
		} else if cr+up+del > 0 {
			h = sveltos.HealthWarning
		}
		id := b.addNode(dagNodeSpec{
			ID:       "dryrun:" + rep.Key(),
			Name:     "DryRun Report",
			Sublabel: sub,
			Health:   h,
		})
		for _, pid := range featIDs {
			b.addEdge(pid, id, "dryRun")
		}
	}

	if len(cs.ValidateHealths) > 0 {
		name := fmt.Sprintf("ValidateHealth (%d)", len(cs.ValidateHealths))
		if len(cs.ValidateHealths) == 1 && cs.ValidateHealths[0].Name != "" {
			name = cs.ValidateHealths[0].Name
		}
		id := b.addNode(dagNodeSpec{
			ID:       "validate:healths",
			Name:     name,
			Sublabel: "validateHealth",
			Health:   sumHealth,
		})
		for _, pid := range featIDs {
			b.addEdge(pid, id, "validate")
		}
	}

	return b.nodes, b.edges
}

// buildPromotionDAG constructs a progressive multi-stage rollout DAG for a ClusterPromotion:
// ClusterPromotion -> Stage 1 -> Stage 2 -> ... -> Stage N, with failed/provisioning clusters branching off each stage.
func buildPromotionDAG(e *env, cp sveltos.ClusterPromotion) ([]dagNodeSpec, []dagEdgeSpec) {
	b := newDagBuilder()
	_, byClusterShort := indexClusters(e.snap.Clusters)
	pHealth, _ := sveltos.PromotionHealth(cp)

	sm, _ := syncModeShort(cp.SyncMode)
	rootID := b.addNode(dagNodeSpec{
		ID:       "promo:" + cp.Name,
		Name:     cp.Name,
		Sublabel: fmt.Sprintf("%s · %s", sm, countWord(len(cp.Stages), "stage")),
		Health:   pHealth,
		Active:   pHealth == sveltos.HealthProgressing,
	})

	clusterOpen := func(ref sveltos.ObjectRef) func() screen {
		if cl, ok := byClusterShort[ref.Short()]; ok {
			cType, cNS, cName := cl.ClusterType, cl.Namespace, cl.Name
			return func() screen { return newClusterDetail(e, cType, cNS, cName) }
		}
		cType, cNS, cName := inferClusterType(ref), ref.Namespace, ref.Name
		return func() screen { return newClusterDetail(e, cType, cNS, cName) }
	}

	prevStageID := rootID
	for i, st := range cp.Stages {
		var sub string
		switch {
		case st.Failed > 0:
			sub = fmt.Sprintf("%d/%d · %d ✗", st.Provisioned, st.Matching, st.Failed)
		case st.Matching > 0 && st.Provisioned == st.Matching:
			sub = fmt.Sprintf("%d/%d ✓", st.Provisioned, st.Matching)
		case st.Matching > 0:
			sub = fmt.Sprintf("%d/%d", st.Provisioned, st.Matching)
		default:
			sub = "0 clusters"
		}
		if st.TriggerType == "manual" {
			if st.ManualApproved {
				sub += " · approved"
			} else {
				sub += " · manual gate"
			}
		}

		stHealth := sveltos.HealthUnknown
		stActive := false
		switch {
		case st.FailureMessage != "" || st.Failed > 0 || len(st.FailedClusters) > 0:
			stHealth = sveltos.HealthFailed
		case st.Provisioning > 0 || st.Pending > 0:
			stHealth = sveltos.HealthProgressing
			stActive = true
		case st.TriggerType == "manual" && !st.ManualApproved && st.Name == cp.CurrentStageName:
			stHealth = sveltos.HealthWarning
		case (st.Matching > 0 && st.Provisioned == st.Matching) || !st.LastSuccessfulApplied.IsZero():
			stHealth = sveltos.HealthHealthy
		}

		stageID := b.addNode(dagNodeSpec{
			ID:       fmt.Sprintf("stage:%d:%s", i, st.Name),
			Name:     cmp.Or(st.Name, fmt.Sprintf("Stage %d", i+1)),
			Sublabel: sub,
			Health:   stHealth,
			Active:   stActive,
		})
		edgeLbl := st.TriggerType
		if st.Delay != "" {
			if edgeLbl != "" {
				edgeLbl += " "
			}
			edgeLbl += st.Delay
		}
		b.addEdge(prevStageID, stageID, edgeLbl)

		for _, fc := range st.FailedClusters {
			cid := b.addNode(dagNodeSpec{
				ID:       fmt.Sprintf("stage:%d:fail:%s", i, fc.ClusterRef.Key()),
				Name:     fc.ClusterRef.Short(),
				Sublabel: "failed",
				Health:   sveltos.HealthFailed,
				Open:     clusterOpen(fc.ClusterRef),
			})
			b.addEdge(stageID, cid, "failed")
		}
		for _, ref := range st.ProvisioningClusters {
			cid := b.addNode(dagNodeSpec{
				ID:       fmt.Sprintf("stage:%d:prov:%s", i, ref.Key()),
				Name:     ref.Short(),
				Sublabel: "provisioning",
				Health:   sveltos.HealthProgressing,
				Active:   true,
				Open:     clusterOpen(ref),
			})
			b.addEdge(stageID, cid, "provisioning")
		}

		prevStageID = stageID
	}

	return b.nodes, b.edges
}

// buildFleetDAG constructs the fleet-wide topology DAG for Profiles/ClusterProfiles
// in the active scope, wired by DependsOn/TransitionFrom edges and linked Target Clusters.
func buildFleetDAG(e *env) ([]dagNodeSpec, []dagEdgeSpec) {
	return buildFleetDAGWithClusters(e, true)
}

func buildFleetDAGWithClusters(e *env, includeClusters bool) ([]dagNodeSpec, []dagEdgeSpec) {
	b := newDagBuilder()
	allProfiles := indexProfiles(e.snap.Profiles)
	byClusterKey, byClusterShort := indexClusters(e.snap.Clusters)

	profileMatchesCluster := func(p sveltos.Profile, clusterKey string) bool {
		if clusterKey == "" {
			return true
		}
		for _, cs := range sveltos.SummariesForProfile(p, e.snap.Summaries) {
			if cs.TargetClusterKey() == clusterKey {
				return true
			}
		}
		for _, ref := range p.MatchingClusters {
			if cl, ok := byClusterShort[ref.Short()]; ok && cl.Key() == clusterKey {
				return true
			}
			if sveltos.ClusterKey(inferClusterType(ref), ref.Namespace, ref.Name) == clusterKey {
				return true
			}
		}
		for _, fc := range p.FailedClusters {
			if cl, ok := byClusterShort[fc.ClusterRef.Short()]; ok && cl.Key() == clusterKey {
				return true
			}
			if sveltos.ClusterKey(inferClusterType(fc.ClusterRef), fc.ClusterRef.Namespace, fc.ClusterRef.Name) == clusterKey {
				return true
			}
		}
		return false
	}

	profileMatchesNamespace := func(p sveltos.Profile, ns string) bool {
		if ns == "" {
			return true
		}
		if !p.IsClusterScoped() {
			return p.Namespace == ns
		}
		// Include ClusterProfiles that target at least one cluster or summary in the active namespace.
		for _, cs := range e.index().SummariesByOwner[p.Key()] {
			if cs.Namespace == ns || cs.ClusterNamespace == ns {
				return true
			}
		}
		for _, ref := range p.MatchingClusters {
			if ref.Namespace == ns {
				return true
			}
		}
		for _, fc := range p.FailedClusters {
			if fc.ClusterRef.Namespace == ns {
				return true
			}
		}
		return false
	}

	addProfileNode := func(p sveltos.Profile) string {
		rollup := e.index().ProfileRollups[p.Key()]
		kindTag := "CP"
		name := p.Name
		if !p.IsClusterScoped() {
			kindTag = "P"
			if e.namespace == "" && p.Namespace != "" {
				name = p.Namespace + "/" + p.Name
			}
		}
		sub := fmt.Sprintf("%s · %d/%d", kindTag, rollup.Provisioned, rollup.Matching)
		if rollup.Failed > 0 {
			sub += fmt.Sprintf(" · %d✗", rollup.Failed)
		} else if rollup.Drifted > 0 {
			sub += " · drift"
		} else if p.Paused || p.ReconciliationSuspended {
			sub += " · paused"
		}
		pKind, pNS, pName := p.Kind, p.Namespace, p.Name
		return b.addNode(dagNodeSpec{
			ID:       "profile:" + p.Key(),
			Name:     name,
			Sublabel: sub,
			Health:   rollup.Health,
			Active:   rollup.Health == sveltos.HealthProgressing,
			Open:     func() screen { return newProfileDetail(e, pKind, pNS, pName) },
		})
	}

	addClusterNode := func(c sveltos.ManagedCluster) string {
		lvl, _ := sveltos.ClusterHealth(c)
		sub := c.ClusterType
		if c.Version != "" {
			sub += " " + c.Version
		}
		if c.PullMode {
			sub += " · pull"
		}
		cType, cNS, cName := c.ClusterType, c.Namespace, c.Name
		return b.addNode(dagNodeSpec{
			ID:       "cluster:" + c.Key(),
			Name:     c.Short(),
			Sublabel: sub,
			Health:   lvl,
			Open:     func() screen { return newClusterDetail(e, cType, cNS, cName) },
		})
	}

	// Collect scoped profiles.
	var scopedProfiles []sveltos.Profile
	for _, p := range e.snap.Profiles {
		if !profileMatchesNamespace(p, e.namespace) {
			continue
		}
		if !profileMatchesCluster(p, e.clusterFilter) {
			continue
		}
		if e.errorsOnly {
			rollup := e.index().ProfileRollups[p.Key()]
			if rollup.Health != sveltos.HealthFailed && rollup.Health != sveltos.HealthWarning {
				continue
			}
		}
		scopedProfiles = append(scopedProfiles, p)
	}

	for _, p := range scopedProfiles {
		addProfileNode(p)
	}

	// Wire DependsOn & TransitionFrom edges between profiles.
	for _, p := range scopedProfiles {
		pID := "profile:" + p.Key()
		for _, dep := range p.DependsOn {
			depKey := sveltos.ProfileKey(p.Kind, p.Namespace, dep)
			if dp, ok := allProfiles[depKey]; ok {
				depID := addProfileNode(dp)
				b.addEdge(depID, pID, "dependsOn")
			} else {
				missID := b.addNode(dagNodeSpec{
					ID:       "missing:" + depKey,
					Name:     dep,
					Sublabel: "missing dependsOn",
					Health:   sveltos.HealthFailed,
				})
				b.addEdge(missID, pID, "dependsOn")
			}
		}
		for _, tr := range p.TransitionFrom {
			trKey := sveltos.ProfileKey(p.Kind, p.Namespace, tr)
			if tp, ok := allProfiles[trKey]; ok {
				trID := addProfileNode(tp)
				b.addEdge(trID, pID, "transitionFrom")
			}
		}
	}

	if !includeClusters {
		return b.nodes, b.edges
	}

	// Wire linked Target Clusters to scoped profiles.
	resolveCluster := func(cType, cNS, cName string) (sveltos.ManagedCluster, bool) {
		key := sveltos.ClusterKey(cType, cNS, cName)
		if cl, ok := byClusterKey[key]; ok {
			return cl, true
		}
		short := cName
		if cNS != "" {
			short = cNS + "/" + cName
		}
		if cl, ok := byClusterShort[short]; ok {
			return cl, true
		}
		return sveltos.ManagedCluster{
			ClusterType: cType,
			Namespace:   cNS,
			Name:        cName,
			Ready:       true,
		}, false
	}

	clusterInScope := func(c sveltos.ManagedCluster) bool {
		if e.namespace != "" && c.Namespace != e.namespace {
			return false
		}
		if e.clusterFilter != "" && c.Key() != e.clusterFilter {
			return false
		}
		return true
	}

	for _, p := range scopedProfiles {
		pID := "profile:" + p.Key()
		linked := map[string]bool{}
		linkCluster := func(c sveltos.ManagedCluster) {
			if !clusterInScope(c) || linked[c.Key()] {
				return
			}
			linked[c.Key()] = true
			cID := addClusterNode(c)
			b.addEdge(pID, cID, "")
		}

		for _, cs := range e.index().SummariesByOwner[p.Key()] {
			cl, _ := resolveCluster(cs.ClusterType, cs.ClusterNamespace, cs.ClusterName)
			linkCluster(cl)
		}
		for _, ref := range p.MatchingClusters {
			cl, _ := resolveCluster(inferClusterType(ref), ref.Namespace, ref.Name)
			linkCluster(cl)
		}
		for _, fc := range p.FailedClusters {
			cl, _ := resolveCluster(inferClusterType(fc.ClusterRef), fc.ClusterRef.Namespace, fc.ClusterRef.Name)
			linkCluster(cl)
		}
	}

	// Include standalone managed clusters in scope (e.g., clusters not matched by any profile yet).
	for _, c := range e.snap.Clusters {
		if !clusterInScope(c) {
			continue
		}
		if e.errorsOnly {
			lvl, _ := sveltos.ClusterHealth(c)
			if lvl != sveltos.HealthFailed && lvl != sveltos.HealthWarning {
				continue
			}
		}
		addClusterNode(c)
	}

	return b.nodes, b.edges
}
