package ui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nilpntr/svtui/internal/sveltos"
)

var (
	keyPeek        = key.NewBinding(key.WithKeys("d"), key.WithHelp("d", "preview"))
	keyPeekOff     = key.NewBinding(key.WithKeys("d"), key.WithHelp("d", "hide preview"))
	keyPeekDown    = key.NewBinding(key.WithKeys("J"), key.WithHelp("J/K", "scroll preview"))
	keyPeekUp      = key.NewBinding(key.WithKeys("K"))
	keyPeekFocus   = key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "focus preview"))
	keyPeekUnfocus = key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "focus list"))
)

// peekBeside is the minimum content width for side-by-side list + preview layout.
const peekBeside = 130

type peekState struct {
	key         string
	fetchedAt   time.Time
	watchEvents int64
	width       int
}

// peek renders a live diagnostic and spec preview of the item under the list cursor.
type peek struct {
	on     bool
	focus  bool
	vp     pager
	scroll int
	shown  peekState
}

func newPeek(isDark bool) peek {
	return peek{vp: newPager(isDark)}
}

func (l *listScreen) setPeek(on bool) {
	l.peek.on = on
	if !on {
		l.peek.focus = false
		return
	}
	l.peek.shown = peekState{}
}

// closesPeek reports whether esc should hide the preview pane.
func (l *listScreen) closesPeek(msg tea.KeyPressMsg) bool {
	return l.peek.on && !l.peek.focus && msg.String() == "esc" && l.list.FilterState() == list.Unfiltered
}

func (l *listScreen) beside() bool { return l.width >= peekBeside }

func (l *listScreen) sizePeek(width, height int) (int, int) {
	w, h, pw, ph := width, max(height-2, 0), width, 0
	if l.beside() {
		w = (width - 1) / 2
		pw = max(width-w-1, 1)
		ph = max(height-1, 1)
	} else {
		// Stacked: columnHeader(1) + listRows(h) + modeBar(1) + divider(1) + peekTitle(1) + peekRows(ph) = height
		h = max((height-4)/3, 1)
		ph = max(height-h-4, 1)
	}
	l.peek.vp.SetWidth(max(pw, 1))
	l.peek.vp.SetHeight(max(ph, 1))
	l.paintPeek()
	if l.peek.vp.PastBottom() {
		l.peek.vp.GotoBottom()
	}
	return w, h
}

// paintPeek rebuilds the preview page when the cursor item, snapshot, or width changed.
func (l *listScreen) paintPeek() {
	if !l.peek.on {
		return
	}
	sel, _ := l.list.SelectedItem().(sveltosEntry)
	curKey := ""
	if sel != nil {
		curKey = sel.key()
	}
	st := peekState{
		key:         curKey,
		fetchedAt:   l.env.snap.FetchedAt,
		watchEvents: l.env.snap.WatchEvents,
		width:       l.peek.vp.Width(),
	}
	if st == l.peek.shown {
		return
	}
	if sel == nil {
		pg := newPage()
		pg.add(dimStyle.Render("  No resource selected"))
		l.peek.vp.show(pg)
	} else {
		l.peek.vp.show(sel.preview(l.env, max(l.peek.vp.Width()-1, 20)))
	}
	if st.key != l.peek.shown.key {
		l.peek.vp.SetYOffset(0)
	}
	l.peek.shown = st
}

func (l *listScreen) peekKey(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	p, n := &l.peek, l.env.count
	if p.on && p.focus && p.vp.Typing() {
		cmd, ok := p.vp.handleKey(msg, n)
		return cmd, ok
	}
	switch {
	case key.Matches(msg, keyPeek):
		l.setPeek(!p.on)
		l.SetSize(l.width, l.height)
		return nil, true
	case !p.on:
		return nil, false
	case key.Matches(msg, keyPeekDown):
		p.vp.ScrollDown(scrollStep(&p.scroll, n, max(p.vp.Height()/2, 1)))
		return nil, true
	case key.Matches(msg, keyPeekUp):
		p.vp.ScrollUp(scrollStep(&p.scroll, n, max(p.vp.Height()/2, 1)))
		return nil, true
	case key.Matches(msg, keyPeekFocus), p.focus && key.Matches(msg, keyPeekUnfocus):
		p.focus = !p.focus
		return nil, true
	case p.focus:
		cmd, ok := p.vp.handleKey(msg, n)
		if ok {
			return cmd, true
		}
		return nil, key.Matches(msg, keyHigh, keyMiddle, keyLow)
	case msg.String() == "]":
		p.vp.jumpStop(max(n, 1))
		return nil, true
	case msg.String() == "[":
		p.vp.jumpStop(-max(n, 1))
		return nil, true
	default:
		return nil, false
	}
}

func (l *listScreen) peekKeys() []key.Binding {
	switch {
	case !l.peek.on:
		return []key.Binding{keyPeek}
	case l.peek.focus:
		return []key.Binding{keyPeekUnfocus, keyPeekOff, keyPagerSec}
	default:
		return []key.Binding{keyPeekFocus, keyPeekOff, keyPeekDown}
	}
}

func (l *listScreen) peekTitle() string {
	w := l.peek.vp.Width()
	text := "Preview"
	var healthTag string
	if sel, ok := l.list.SelectedItem().(sveltosEntry); ok && sel != nil {
		text = sel.previewTitle()
		g, st := healthGlyph(sel.health())
		healthTag = on(barStyle, st, g+" "+sel.health().String())
	}
	title := paneTitle(text, l.peek.focus)
	if healthTag != "" {
		title += barStyle.Render(" · ") + healthTag
	}
	if pct := int(l.peek.vp.ScrollPercent() * 100); l.peek.vp.TotalLineCount() > l.peek.vp.Height() {
		right := on(barStyle, dimStyle, fmt.Sprintf("%d%% ", pct))
		room := max(w-lipgloss.Width(right), 0)
		return fill(ansi.Truncate(title, room, "…"), room) + right
	}
	return fill(ansi.Truncate(title, w, "…"), w)
}

func (l *listScreen) withPeek(rows string) string {
	l.paintPeek()
	pane := l.peekTitle() + "\n" + l.peek.vp.View()
	if sb := l.peek.vp.searchBar(l.peek.vp.Width()); sb != "" {
		lines := strings.Split(pane, "\n")
		if len(lines) > 1 {
			lines[len(lines)-1] = sb
			pane = strings.Join(lines, "\n")
		}
	}
	if !l.beside() {
		sepLine := ruleStyle.Render(strings.Repeat("─", max(l.width, 1)))
		return rows + "\n" + sepLine + "\n" + pane
	}
	divider := ruleStyle.Render(strings.TrimSuffix(strings.Repeat("│\n", max(l.height, 1)), "\n"))
	return lipgloss.JoinHorizontal(lipgloss.Top, lipgloss.PlaceHorizontal(l.list.Width(), lipgloss.Left, rows), divider, pane)
}

// --- Rich Live Preview Renderers ---

func kvLine(k, v string) string {
	return "  " + dimStyle.Render(pad(k+":", 16)) + " " + v
}

func renderProfilePreview(e *env, p sveltos.Profile, rollup sveltos.ProfileRollup, width int) page {
	pg := newPage()

	if len(rollup.Diagnostics) > 0 {
		pg.add(renderDiagnosticsBanner(rollup.Diagnostics, width))
	}

	pg.section("Overview", width)
	scope := "Cluster-scoped"
	if p.Namespace != "" {
		scope = "Namespace " + flat(p.Namespace)
	}
	pg.add(kvLine("Kind", boldStyle.Render(flat(p.Kind))+"  "+dimStyle.Render("("+scope+")")))
	smText, smStyle := syncModeShort(p.SyncMode)
	pg.add(kvLine("Sync / Tier", smStyle.Render(smText)+" ("+mutedStyle.Render(flat(string(p.SyncMode)))+")  "+accentStyle.Render(fmt.Sprintf("tier:%d", p.Tier))))
	pg.add(kvLine("Rollout", progressBar(rollup.Provisioned, rollup.Failed, rollup.Matching, 10)+
		mutedStyle.Render(fmt.Sprintf("  prov:%d active:%d fail:%d", rollup.Provisioned, rollup.Provisioning, rollup.Failed))))
	if p.ClusterSelector != "" {
		pg.add(kvLine("Selector", infoStyle.Render(flat(p.ClusterSelector))))
	}
	if len(p.ClusterRefs) > 0 {
		refs := make([]string, 0, len(p.ClusterRefs))
		for _, r := range p.ClusterRefs {
			refs = append(refs, flat(r.Short()))
		}
		pg.add(kvLine("ClusterRefs", mutedStyle.Render(strings.Join(refs, ", "))))
	}
	var flags []string
	if p.Paused || p.ReconciliationSuspended {
		flags = append(flags, purpleStyle.Render("PAUSED"))
	}
	if p.Reloader {
		flags = append(flags, okStyle.Render("reloader"))
	}
	if p.ContinueOnConflict {
		flags = append(flags, warnStyle.Render("continueOnConflict"))
	}
	if p.ContinueOnError {
		flags = append(flags, warnStyle.Render("continueOnError"))
	}
	if p.MaxUpdate != "" {
		flags = append(flags, mutedStyle.Render("maxUpdate:"+flat(p.MaxUpdate)))
	}
	if len(flags) > 0 {
		pg.add(kvLine("Flags", strings.Join(flags, " · ")))
	}
	pg.add(kvLine("Age", dimStyle.Render(ago(p.CreatedAt))))

	if len(p.DependsOn) > 0 || len(p.TransitionFrom) > 0 {
		pg.section("Dependencies", width)
		if len(p.DependsOn) > 0 {
			pg.add(kvLine("DependsOn", accentStyle.Render(flat(strings.Join(p.DependsOn, ", ")))))
		}
		if len(p.TransitionFrom) > 0 {
			pg.add(kvLine("TransitionFrom", mutedStyle.Render(flat(strings.Join(p.TransitionFrom, ", ")))))
		}
	}

	pg.section("Spec Payload", width)
	if len(p.HelmCharts) == 0 && len(p.PolicyRefs) == 0 && len(p.KustomizationRefs) == 0 {
		pg.add(dimStyle.Render("  No Helm charts, PolicyRefs, or Kustomizations configured"))
	}
	if len(p.HelmCharts) > 0 {
		pg.add("  " + boldStyle.Render(fmt.Sprintf("Helm Charts (%d)", len(p.HelmCharts))))
		for _, hc := range p.HelmCharts {
			rel := flat(hc.ReleaseNamespace) + "/" + flat(hc.ReleaseName)
			chart := flat(hc.ChartName)
			if hc.ChartVersion != "" {
				chart += "@" + flat(hc.ChartVersion)
			}
			pg.add("    " + accentStyle.Render("⎈ ") + boldStyle.Render(rel) + "  " + mutedStyle.Render(chart))
		}
	}
	if len(p.PolicyRefs) > 0 {
		pg.add("  " + boldStyle.Render(fmt.Sprintf("PolicyRefs (%d)", len(p.PolicyRefs))))
		for _, pr := range p.PolicyRefs {
			extra := ""
			if pr.DeploymentType != "" {
				extra += " [" + flat(pr.DeploymentType) + "]"
			}
			if pr.Optional {
				extra += " optional"
			}
			pg.add("    " + infoStyle.Render("▪ ") + flat(pr.Display()) + dimStyle.Render(extra))
		}
	}
	if len(p.KustomizationRefs) > 0 {
		pg.add("  " + boldStyle.Render(fmt.Sprintf("Kustomizations (%d)", len(p.KustomizationRefs))))
		for _, kr := range p.KustomizationRefs {
			target := ""
			if kr.TargetNamespace != "" {
				target = " → ns:" + flat(kr.TargetNamespace)
			}
			pg.add("    " + purpleStyle.Render("◈ ") + flat(kr.Display()) + dimStyle.Render(target))
		}
	}
	if len(p.TemplateResourceRefs) > 0 || len(p.PreDeployChecks) > 0 || len(p.ValidateHealths) > 0 {
		pg.add(kvLine("Extras", dimStyle.Render(fmt.Sprintf("templates:%d  preDeploy:%d  healthChecks:%d",
			len(p.TemplateResourceRefs), len(p.PreDeployChecks), len(p.ValidateHealths)))))
	}

	idx := e.index()
	sums := idx.SummariesByOwner[p.Key()]
	if len(sums) > 0 {
		pg.section(fmt.Sprintf("ClusterSummaries (%d)", len(sums)), width)
		for _, cs := range sums {
			hr := idx.SummaryHealth[cs.Key()]
			g, st := healthGlyph(hr.Health)
			cl := flat(cs.ClusterNamespace) + "/" + flat(cs.ClusterName)
			feats := featureMatrixCompact(cs.FeatureSummaries)
			line := fmt.Sprintf("  %s %s  %s", st.Render(g), boldStyle.Render(pad(ansi.Truncate(cl, 24, "…"), 24)), feats)
			pg.add(line)
			if hr.TopError != "" {
				pg.add("      " + errStyle.Render(ansi.Truncate(flat(hr.TopError), max(width-8, 16), "…")))
			}
		}
	}
	return pg
}

func renderSummaryPreview(cs sveltos.ClusterSummary, width int) page {
	pg := newPage()
	_, diags := sveltos.SummaryHealth(cs)
	if len(diags) > 0 {
		pg.add(renderDiagnosticsBanner(diags, width))
	}

	pg.section("Overview", width)
	pg.add(kvLine("Owner Profile", accentStyle.Render(flat(cs.OwnerKind)+"/"+flat(cs.OwnerName))))
	pg.add(kvLine("Target Cluster", boldStyle.Render(flat(cs.ClusterNamespace)+"/"+flat(cs.ClusterName))+" "+dimStyle.Render("("+flat(cs.ClusterType)+")")))
	smText, smStyle := syncModeShort(cs.SyncMode)
	pg.add(kvLine("Sync / Tier", smStyle.Render(smText)+"  "+accentStyle.Render(fmt.Sprintf("tier:%d", cs.Tier))))
	if cs.Dependencies != "" {
		pg.add(kvLine("Dependencies", mutedStyle.Render(flat(cs.Dependencies))))
	}
	if !cs.NextReconcileTime.IsZero() {
		pg.add(kvLine("Next Reconcile", dimStyle.Render(cs.NextReconcileTime.Format(time.RFC3339))))
	}
	pg.add(kvLine("Age", dimStyle.Render(ago(cs.CreatedAt))))

	pg.section("Feature Status Matrix", width)
	if len(cs.FeatureSummaries) == 0 {
		pg.add(dimStyle.Render("  No features reconciled yet"))
	}
	for _, fs := range cs.FeatureSummaries {
		g, st := featureGlyph(fs.Status)
		fails := ""
		if fs.ConsecutiveFailures > 0 {
			fails = errStyle.Render(fmt.Sprintf("  ×%d fails", fs.ConsecutiveFailures))
		}
		applied := ""
		if !fs.LastAppliedTime.IsZero() {
			applied = dimStyle.Render("  " + ago(fs.LastAppliedTime))
		}
		pg.add(fmt.Sprintf("  %s %s %s%s%s",
			st.Render(g),
			boldStyle.Render(pad(flat(fs.FeatureID), 11)),
			st.Render(pad(flat(string(fs.Status)), 14)),
			fails,
			applied))
		if fs.FailureMessage != "" {
			for _, wl := range wrapText(fs.FailureMessage, max(width-8, 16)) {
				pg.add("      " + errStyle.Render(wl))
			}
		}
		if activeDrift := sveltos.FeatureActiveDriftedResources(fs); len(activeDrift) > 0 {
			pg.add("      " + warnStyle.Render(fmt.Sprintf("Drift: %d resource(s) (last %s)", len(activeDrift), ago(sveltos.FeatureDriftLastDetected(fs)))))
			for _, dr := range activeDrift[:min(len(activeDrift), 4)] {
				pg.add("        " + mutedStyle.Render(fmt.Sprintf("%s %s/%s", flat(dr.Kind), flat(dr.Namespace), flat(dr.Name))))
			}
		} else if fs.DriftHistory != nil && len(fs.DriftHistory.Resources) > 0 {
			pg.add("      " + dimStyle.Render(fmt.Sprintf("Drift history: %d resolved (last %s)", len(fs.DriftHistory.Resources), ago(sveltos.FeatureDriftLastDetected(fs)))))
		}
	}

	if len(cs.HelmReleaseSummaries) > 0 {
		pg.section(fmt.Sprintf("Helm Releases (%d)", len(cs.HelmReleaseSummaries)), width)
		for _, hr := range cs.HelmReleaseSummaries {
			stStyle := okStyle
			if hr.Status == "Conflict" || hr.FailureMessage != "" {
				stStyle = errStyle
			} else if hr.NeedsRedeploy {
				stStyle = warnStyle
			}
			rel := flat(hr.ReleaseNamespace) + "/" + flat(hr.ReleaseName)
			ver := flat(hr.ChartVersion)
			if hr.LatestVersion != "" && hr.LatestVersion != hr.ChartVersion {
				ver += " → " + flat(hr.LatestVersion)
			}
			pg.add(fmt.Sprintf("  %s  %s  %s",
				boldStyle.Render(rel),
				stStyle.Render(flat(hr.Status)),
				dimStyle.Render(ver)))
			if hr.ConflictMessage != "" {
				pg.add("    " + errStyle.Render(ansi.Truncate(flat(hr.ConflictMessage), max(width-6, 16), "…")))
			}
			if hr.FailureMessage != "" {
				pg.add("    " + errStyle.Render(ansi.Truncate(flat(hr.FailureMessage), max(width-6, 16), "…")))
			}
		}
	}

	if len(cs.PendingFeatures) > 0 {
		pg.section(fmt.Sprintf("Pending Changes (%d)", len(cs.PendingFeatures)), width)
		for _, pf := range cs.PendingFeatures {
			pg.add("  " + warnStyle.Render(flat(pf.FeatureID)) + " · " + mutedStyle.Render(flat(pf.Reason)))
			if pf.Message != "" {
				pg.add("    " + dimStyle.Render(ansi.Truncate(flat(pf.Message), max(width-6, 16), "…")))
			}
			for _, it := range pf.Items[:min(len(pf.Items), 4)] {
				pg.add(fmt.Sprintf("    %s %s/%s", warnStyle.Render(flat(it.Change)), flat(it.Kind), flat(it.Name)))
			}
		}
	}

	return pg
}

func renderClusterPreview(e *env, c sveltos.ManagedCluster, width int) page {
	pg := newPage()
	_, diags := sveltos.ClusterHealth(c)
	if len(diags) > 0 {
		pg.add(renderDiagnosticsBanner(diags, width))
	}

	pg.section("Cluster Info", width)
	pg.add(kvLine("Cluster", boldStyle.Render(flat(c.Short()))+"  "+dimStyle.Render("("+flat(c.Kind)+" / "+flat(c.ClusterType)+")")))
	modeStr := badge("PUSH", cAccent)
	if c.PullMode {
		modeStr = badge("PULL", cDone)
	}
	conn := flat(c.ConnectionStatus)
	if conn == "" {
		if c.Ready {
			conn = "Ready"
		} else {
			conn = "NotReady"
		}
	}
	connStyle := okStyle
	if strings.EqualFold(conn, "Down") {
		connStyle = errStyle
	} else if !c.Ready {
		connStyle = warnStyle
	}
	pg.add(kvLine("Status / Mode", connStyle.Render(conn)+"  "+modeStr))
	if c.Version != "" {
		pg.add(kvLine("K8s Version", infoStyle.Render(flat(c.Version))))
	}
	if c.Shard != "" {
		pg.add(kvLine("Shard", mutedStyle.Render(flat(c.Shard))))
	}
	if c.Paused {
		pg.add(kvLine("Paused", purpleStyle.Render("true (reconciliation paused)")))
	}
	if !c.AgentLastReportTime.IsZero() {
		pg.add(kvLine("Agent Heartbeat", dimStyle.Render(ago(c.AgentLastReportTime))))
	}
	if c.ActiveWindowFrom != "" || c.ActiveWindowTo != "" {
		pg.add(kvLine("Active Window", dimStyle.Render(flat(c.ActiveWindowFrom)+" → "+flat(c.ActiveWindowTo))))
	}
	pg.add(kvLine("Age", dimStyle.Render(ago(c.CreatedAt))))

	if len(c.Labels) > 0 {
		pg.section(fmt.Sprintf("Labels (%d)", len(c.Labels)), width)
		keys := make([]string, 0, len(c.Labels))
		for k := range c.Labels {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		var pairs []string
		for _, k := range keys {
			pairs = append(pairs, accentStyle.Render(flat(k))+"="+mutedStyle.Render(flat(c.Labels[k])))
		}
		for _, line := range wrapStyledPairs(pairs, max(width-4, 20)) {
			pg.add("  " + line)
		}
	}

	sums := sveltos.SummariesForCluster(c, e.snap.Summaries)
	pg.section(fmt.Sprintf("Applied Profiles (%d)", len(sums)), width)
	if len(sums) == 0 {
		pg.add(dimStyle.Render("  No ClusterSummaries targeting this cluster"))
	}
	for _, cs := range sums {
		lvl, _ := sveltos.SummaryHealth(cs)
		g, st := healthGlyph(lvl)
		owner := flat(cs.OwnerKind) + "/" + flat(cs.OwnerName)
		pg.add(fmt.Sprintf("  %s %s  %s", st.Render(g), boldStyle.Render(pad(ansi.Truncate(owner, 28, "…"), 28)), featureMatrixCompact(cs.FeatureSummaries)))
		if topErr := sveltos.SummaryTopError(cs); topErr != "" {
			pg.add("      " + errStyle.Render(ansi.Truncate(flat(topErr), max(width-8, 16), "…")))
		}
	}

	if cc := sveltos.FindClusterConfig(c.ClusterType, c.Namespace, c.Name, e.snap.Configs); cc != nil {
		resCount, chartCount := 0, 0
		for _, feats := range cc.Profiles {
			for _, f := range feats {
				resCount += len(f.Resources)
				chartCount += len(f.Charts)
			}
		}
		pg.section("Deployed Inventory", width)
		pg.add(kvLine("ClusterConfig", mutedStyle.Render(fmt.Sprintf("%d resources · %d Helm charts across %d profile(s)", resCount, chartCount, len(cc.Profiles)))))
	}
	return pg
}

func renderPromotionPreview(cp sveltos.ClusterPromotion, width int) page {
	pg := newPage()
	_, diags := sveltos.PromotionHealth(cp)
	if len(diags) > 0 {
		pg.add(renderDiagnosticsBanner(diags, width))
	}

	pg.section("Promotion Pipeline", width)
	pg.add(kvLine("Name", boldStyle.Render(flat(cp.Name))))
	smText, smStyle := syncModeShort(cp.SyncMode)
	pg.add(kvLine("Sync / Tier", smStyle.Render(smText)+"  "+accentStyle.Render(fmt.Sprintf("tier:%d", cp.Tier))))
	if cp.CurrentStageName != "" {
		pg.add(kvLine("Current Stage", accentStyle.Render(flat(cp.CurrentStageName))))
	}
	if !cp.LastPromotionTime.IsZero() {
		pg.add(kvLine("Last Promoted", dimStyle.Render(ago(cp.LastPromotionTime))))
	}
	pg.add(kvLine("Age", dimStyle.Render(ago(cp.CreatedAt))))

	pg.section(fmt.Sprintf("Stages (%d)", len(cp.Stages)), width)
	for i, st := range cp.Stages {
		curMark := "  "
		if st.Name == cp.CurrentStageName {
			curMark = accentStyle.Render("▸ ")
		}
		trig := flat(st.TriggerType)
		if trig == "" {
			trig = "auto"
		}
		trigTag := dimStyle.Render("[" + trig + "]")
		if trig == "manual" {
			if st.ManualApproved {
				trigTag = okStyle.Render("[manual:approved]")
			} else if st.Name == cp.CurrentStageName && st.Matching > 0 && st.Provisioned == st.Matching {
				trigTag = badge("AWAITING APPROVAL", cWarn)
			} else {
				trigTag = warnStyle.Render("[manual]")
			}
		}
		bar := progressBar(int(st.Provisioned), int(st.Failed), int(st.Matching), 8)
		pg.add(fmt.Sprintf("%s%d. %s  %s  %s", curMark, i+1, boldStyle.Render(flat(st.Name)), bar, trigTag))
		if st.ClusterSelector != "" {
			pg.add("     " + dimStyle.Render("selector: "+flat(st.ClusterSelector)))
		}
		if st.StatusDescription != "" {
			pg.add("     " + mutedStyle.Render(ansi.Truncate(flat(st.StatusDescription), max(width-7, 16), "…")))
		}
		if st.FailureMessage != "" {
			pg.add("     " + errStyle.Render(ansi.Truncate(flat(st.FailureMessage), max(width-7, 16), "…")))
		}
		for _, fc := range st.FailedClusters {
			pg.add("     " + errStyle.Render("✗ "+flat(fc.ClusterRef.Short())+": "+ansi.Truncate(flat(fc.FailureMessage), max(width-24, 16), "…")))
		}
	}

	if len(cp.HelmCharts) > 0 || len(cp.PolicyRefs) > 0 || len(cp.KustomizationRefs) > 0 {
		pg.section("Payload", width)
		pg.add(kvLine("Summary", mutedStyle.Render(fmt.Sprintf("%d Helm charts · %d PolicyRefs · %d Kustomizations",
			len(cp.HelmCharts), len(cp.PolicyRefs), len(cp.KustomizationRefs)))))
	}
	return pg
}

func renderReportPreview(r sveltos.ClusterReport, width int) page {
	pg := newPage()
	creates, updates, deletes, conflicts, errs := sveltos.ReportSummary(r)
	if conflicts > 0 || errs > 0 {
		var diags []sveltos.Diagnostic
		if conflicts > 0 {
			diags = append(diags, sveltos.Diagnostic{
				Severity: "ERROR",
				Source:   "DryRun",
				Summary:  fmt.Sprintf("%d ownership conflict(s) detected", conflicts),
			})
		}
		if errs > 0 {
			diags = append(diags, sveltos.Diagnostic{
				Severity: "ERROR",
				Source:   "DryRun",
				Summary:  fmt.Sprintf("%d resource error(s) detected", errs),
			})
		}
		pg.add(renderDiagnosticsBanner(diags, width))
	}

	pg.section("DryRun Report", width)
	pg.add(kvLine("Report", boldStyle.Render(flat(r.Namespace)+"/"+flat(r.Name))))
	pg.add(kvLine("Owner Profile", accentStyle.Render(flat(r.OwnerKind)+"/"+flat(r.OwnerName))))
	pg.add(kvLine("Target Cluster", boldStyle.Render(flat(r.ClusterNamespace)+"/"+flat(r.ClusterName))))
	pg.add(kvLine("Diff Summary", okStyle.Render(fmt.Sprintf("+%d create", creates))+"  "+
		warnStyle.Render(fmt.Sprintf("~%d update", updates))+"  "+
		errStyle.Render(fmt.Sprintf("-%d delete", deletes))+"  "+
		errStyle.Render(fmt.Sprintf("!%d conflict", conflicts))))
	pg.add(kvLine("Age", dimStyle.Render(ago(r.CreatedAt))))

	if len(r.ReleaseReports) > 0 {
		pg.section(fmt.Sprintf("Helm Release Reports (%d)", len(r.ReleaseReports)), width)
		for _, rr := range r.ReleaseReports {
			pg.add(fmt.Sprintf("  %s  %s/%s  %s",
				actionStyle(rr.Action).Render(pad(flat(rr.Action), 12)),
				boldStyle.Render(flat(rr.ReleaseNamespace)),
				boldStyle.Render(flat(rr.ReleaseName)),
				dimStyle.Render(flat(rr.ChartVersion))))
			if rr.Message != "" {
				pg.add("    " + mutedStyle.Render(ansi.Truncate(flat(rr.Message), max(width-6, 16), "…")))
			}
		}
	}

	addResSection := func(title string, list []sveltos.ResourceReport) {
		if len(list) == 0 {
			return
		}
		pg.section(fmt.Sprintf("%s (%d)", title, len(list)), width)
		for _, rr := range list[:min(len(list), 20)] {
			target := flat(rr.Kind) + "/" + flat(rr.Name)
			if rr.Namespace != "" {
				target = flat(rr.Kind) + " " + flat(rr.Namespace) + "/" + flat(rr.Name)
			}
			pg.add(fmt.Sprintf("  %s  %s", actionStyle(rr.Action).Render(pad(flat(rr.Action), 10)), target))
			if rr.Message != "" {
				pg.add("    " + mutedStyle.Render(ansi.Truncate(flat(rr.Message), max(width-6, 16), "…")))
			}
		}
		if len(list) > 20 {
			pg.add(dimStyle.Render(fmt.Sprintf("  … and %d more (press enter for full report)", len(list)-20)))
		}
	}
	addResSection("Policy Resources", r.ResourceReports)
	addResSection("Helm Resources", r.HelmResourceReports)
	addResSection("Kustomize Resources", r.KustomizeResourceReports)
	return pg
}

func renderClassifierPreview(cl sveltos.Classifier, width int) page {
	pg := newPage()
	var diags []sveltos.Diagnostic
	for _, mc := range cl.MatchingClusters {
		if mc.FailureMessage != "" {
			diags = append(diags, sveltos.Diagnostic{
				Severity: "ERROR",
				Source:   "Cluster/" + mc.Cluster.Short(),
				Summary:  "Classifier failed",
				Detail:   mc.FailureMessage,
			})
		}
	}
	if len(diags) > 0 {
		pg.add(renderDiagnosticsBanner(diags, width))
	}
	pg.section("Classifier", width)
	pg.add(kvLine("Name", boldStyle.Render(flat(cl.Name))))
	pg.add(kvLine("Age", dimStyle.Render(ago(cl.CreatedAt))))
	if len(cl.ClassifierLabels) > 0 {
		keys := make([]string, 0, len(cl.ClassifierLabels))
		for k := range cl.ClassifierLabels {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		var parts []string
		for _, k := range keys {
			parts = append(parts, flat(k)+"="+flat(cl.ClassifierLabels[k]))
		}
		pg.add(kvLine("Applied Labels", accentStyle.Render(strings.Join(parts, ", "))))
	}
	if len(cl.K8sConstraints) > 0 {
		pg.add(kvLine("K8s Constraints", mutedStyle.Render(flat(strings.Join(cl.K8sConstraints, ", ")))))
	}
	pg.section(fmt.Sprintf("Matching Clusters (%d)", len(cl.MatchingClusters)), width)
	if len(cl.MatchingClusters) == 0 {
		pg.add(dimStyle.Render("  No matching clusters"))
	}
	for _, mc := range cl.MatchingClusters {
		st := okStyle
		if mc.FailureMessage != "" || strings.EqualFold(mc.Status, "Failed") {
			st = errStyle
		}
		pg.add(fmt.Sprintf("  %s  %s", boldStyle.Render(flat(mc.Cluster.Short())), st.Render(flat(mc.Status))))
		if mc.FailureMessage != "" {
			pg.add("    " + errStyle.Render(ansi.Truncate(flat(mc.FailureMessage), max(width-6, 16), "…")))
		}
	}
	return pg
}

func renderEventSourcePreview(es sveltos.EventSource, width int) page {
	pg := newPage()
	pg.section("EventSource", width)
	pg.add(kvLine("Name", boldStyle.Render(flat(es.Name))))
	pg.add(kvLine("Selectors", accentStyle.Render(fmt.Sprintf("%d resource selector(s)", es.SelectorCount))))
	pg.add(kvLine("Collect", mutedStyle.Render(fmt.Sprintf("%v", es.CollectResources))))
	pg.add(kvLine("Aggregated Lua", mutedStyle.Render(fmt.Sprintf("%v", es.HasAggregatedLua))))
	pg.add(kvLine("Messaging", mutedStyle.Render(fmt.Sprintf("%d criteria", es.MessagingCriteria))))
	pg.add(kvLine("Age", dimStyle.Render(ago(es.CreatedAt))))
	return pg
}

func renderHealthCheckPreview(hc sveltos.ClusterHealthCheck, width int) page {
	pg := newPage()
	var diags []sveltos.Diagnostic
	for _, cc := range hc.ClusterConditions {
		if cc.Failing > 0 {
			diags = append(diags, sveltos.Diagnostic{
				Severity: "ERROR",
				Source:   "Cluster/" + cc.Cluster.Short(),
				Summary:  fmt.Sprintf("%d/%d checks failing", cc.Failing, cc.Total),
				Detail:   strings.Join(cc.Messages, "; "),
			})
		}
	}
	if len(diags) > 0 {
		pg.add(renderDiagnosticsBanner(diags, width))
	}
	pg.section("ClusterHealthCheck", width)
	pg.add(kvLine("Name", boldStyle.Render(flat(hc.Name))))
	if hc.ClusterSelector != "" {
		pg.add(kvLine("Selector", infoStyle.Render(flat(hc.ClusterSelector))))
	}
	pg.add(kvLine("Liveness Checks", accentStyle.Render(fmt.Sprintf("%d", hc.LivenessCount))))
	if len(hc.Notifications) > 0 {
		pg.add(kvLine("Notifications", mutedStyle.Render(flat(strings.Join(hc.Notifications, ", ")))))
	}
	pg.add(kvLine("Age", dimStyle.Render(ago(hc.CreatedAt))))

	pg.section(fmt.Sprintf("Cluster Conditions (%d)", len(hc.ClusterConditions)), width)
	if len(hc.ClusterConditions) == 0 {
		pg.add(dimStyle.Render("  No cluster health results yet"))
	}
	for _, cc := range hc.ClusterConditions {
		st := okStyle
		mark := "✓"
		if cc.Failing > 0 {
			st = errStyle
			mark = "✗"
		}
		pg.add(fmt.Sprintf("  %s %s  %s", st.Render(mark), boldStyle.Render(flat(cc.Cluster.Short())),
			st.Render(fmt.Sprintf("%d/%d failing", cc.Failing, cc.Total))))
		for _, m := range cc.Messages[:min(len(cc.Messages), 3)] {
			pg.add("      " + errStyle.Render(ansi.Truncate(flat(m), max(width-8, 16), "…")))
		}
	}
	return pg
}

func actionStyle(action string) lipgloss.Style {
	switch action {
	case "Create", "Install":
		return okStyle
	case "Update", "Upgrade", "Update Values":
		return warnStyle
	case "Delete", "Conflict", "Error":
		return errStyle
	default:
		return dimStyle
	}
}

func featureMatrixCompact(features []sveltos.FeatureSummary) string {
	return featureMatrixOn(lipgloss.NewStyle(), features)
}

// featureMatrixOn renders compact feature status glyphs preserving row background bg.
func featureMatrixOn(bg lipgloss.Style, features []sveltos.FeatureSummary) string {
	if len(features) == 0 {
		return on(bg, dimStyle, "─")
	}
	parts := make([]string, 0, len(features))
	for _, fs := range features {
		short := fs.FeatureID
		switch fs.FeatureID {
		case "Resources":
			short = "R"
		case "Helm":
			short = "H"
		case "Kustomize":
			short = "K"
		default:
			if len(short) > 1 {
				short = short[:1]
			}
		}
		g, st := featureGlyph(fs.Status)
		parts = append(parts, on(bg, st, short+g))
	}
	return strings.Join(parts, bg.Render(" "))
}

func wrapStyledPairs(pairs []string, maxW int) []string {
	if len(pairs) == 0 {
		return nil
	}
	var out []string
	cur := pairs[0]
	for _, p := range pairs[1:] {
		if lipgloss.Width(cur)+2+lipgloss.Width(p) > maxW {
			out = append(out, cur)
			cur = p
		} else {
			cur += "  " + p
		}
	}
	out = append(out, cur)
	return out
}
