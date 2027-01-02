package ui

import (
	"context"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nilpntr/svtui/internal/sveltos"
)

type summaryViewMode int

const (
	sumModeOverview summaryViewMode = iota
	sumModeDAG
	sumModeYAML
)

var (
	keySumOverview = key.NewBinding(key.WithKeys("1"), key.WithHelp("1", "overview"))
	keySumDAG      = key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "pipeline DAG"))
	keySumYAML     = key.NewBinding(key.WithKeys("Y"), key.WithHelp("Y", "YAML"))
	keySumProfile  = key.NewBinding(key.WithKeys("p"), key.WithHelp("p", "owner profile"))
	keySumCluster  = key.NewBinding(key.WithKeys("o"), key.WithHelp("o", "target cluster"))
	keySumReport   = key.NewBinding(key.WithKeys("d"), key.WithHelp("d", "dry-run report"))
	keySumRedeploy = key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "redeploy"))
	keySumYank     = key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "copy YAML"))
	keySumKubectl  = key.NewBinding(key.WithKeys("K"), key.WithHelp("K", "copy kubectl"))
)

type summaryDetail struct {
	env       *env
	namespace string
	name      string

	summary   sveltos.ClusterSummary
	found     bool
	everFound bool
	health    sveltos.HealthLevel
	diags     []sveltos.Diagnostic
	config    *sveltos.ClusterConfiguration
	report    *sveltos.ClusterReport

	mode          summaryViewMode
	pager         pager
	dag           *dagView
	width, height int
	lastRenderW   int
}

func newSummaryDetail(e *env, namespace, name string) screen {
	d := &summaryDetail{
		env:       e,
		namespace: namespace,
		name:      name,
		pager:     newPager(e.isDark),
	}
	d.onSnapshot()
	return d
}

func (d *summaryDetail) Init() tea.Cmd { return nil }

func (d *summaryDetail) SetSize(width, height int) {
	d.width, d.height = width, height
	d.syncLayout()
	if d.width > 0 && d.width != d.lastRenderW {
		d.rebuildPage()
	}
}

func (d *summaryDetail) syncLayout() {
	bodyH := max(d.height-1, 1) // 1 line for mode bar
	if d.mode != sumModeDAG && (d.pager.searching || d.pager.query != "") {
		bodyH = max(bodyH-1, 1)
	}
	d.pager.SetWidth(max(d.width, 1))
	d.pager.SetHeight(bodyH)
	if d.dag != nil {
		d.dag.setSize(max(d.width, 1), max(d.height-1, 1))
	}
}

func (d *summaryDetail) onSnapshot() {
	found := false
	var cs sveltos.ClusterSummary
	for _, item := range d.env.snap.Summaries {
		if item.Namespace == d.namespace && item.Name == d.name {
			cs = item
			found = true
			break
		}
	}
	d.found = found
	if found {
		d.everFound = true
		d.summary = cs
		d.health, d.diags = sveltos.SummaryHealth(cs)
		d.config = sveltos.FindClusterConfig(cs.ClusterType, cs.ClusterNamespace, cs.ClusterName, d.env.snap.Configs)
		ownerNS := ""
		if cs.OwnerKind == "Profile" {
			ownerNS = cs.Namespace
		}
		d.report = sveltos.FindClusterReport(cs.OwnerKind, ownerNS, cs.OwnerName, cs.ClusterType, cs.ClusterNamespace, cs.ClusterName, d.env.snap.Reports)
	} else {
		d.health = sveltos.HealthUnknown
		d.diags = nil
		d.config = nil
		d.report = nil
	}

	d.rebuildPage()
	if d.mode == sumModeDAG {
		d.refreshDAG()
	}
}

func (d *summaryDetail) refreshDAG() {
	if !d.found {
		d.dag = nil
		return
	}
	nodes, edges := buildSummaryDAG(d.env, d.summary)
	if d.dag == nil {
		d.dag = newDagView("Pipeline DAG · "+flat(d.summary.Name), nodes, edges)
	} else {
		d.dag.title = "Pipeline DAG · " + flat(d.summary.Name)
		d.dag.setData(nodes, edges)
	}
	if d.width > 0 && d.height > 0 {
		d.dag.setSize(max(d.width, 1), max(d.height-1, 1))
	}
}

func (d *summaryDetail) animating() bool {
	return d.mode == sumModeDAG && d.dag != nil && d.dag.animating()
}

func (d *summaryDetail) Typing() bool {
	return d.mode != sumModeDAG && d.pager.Typing()
}

func (d *summaryDetail) Title() string {
	if d.namespace != "" {
		return "ClusterSummary/" + flat(d.namespace) + "/" + flat(d.name)
	}
	return "ClusterSummary/" + flat(d.name)
}

func (d *summaryDetail) Status() string {
	if !d.found {
		if d.everFound {
			return "Deleted"
		}
		return "Not Found"
	}
	parts := []string{d.health.String()}
	if d.summary.Paused || d.summary.ReconciliationSuspended {
		parts = append(parts, "PAUSED")
	}
	switch d.mode {
	case sumModeDAG:
		parts = append(parts, "DAG")
	case sumModeYAML:
		parts = append(parts, "YAML")
	}
	return strings.Join(parts, " · ")
}

func (d *summaryDetail) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case frameMsg:
		if d.mode == sumModeDAG && d.dag != nil {
			d.dag.tick()
		}
		return nil

	case tea.MouseClickMsg:
		if d.mode == sumModeDAG && d.dag != nil {
			m := msg.Mouse()
			if m.Y >= 1 {
				d.dag.handleClick(m.X, m.Y-1)
			}
		}
		return nil

	case tea.KeyPressMsg:
		if d.mode != sumModeDAG && d.pager.Typing() {
			cmd, _ := d.pager.handleKey(msg, d.env.count)
			d.syncLayout()
			return cmd
		}

		switch msg.String() {
		case "1":
			if d.mode != sumModeOverview {
				d.mode = sumModeOverview
				d.rebuildPage()
				d.pager.GotoTop()
				d.syncLayout()
			}
			return nil

		case "f":
			if d.mode == sumModeDAG {
				d.mode = sumModeOverview
				d.rebuildPage()
				d.syncLayout()
				return nil
			}
			if !d.found {
				return info("ClusterSummary no longer exists")
			}
			d.mode = sumModeDAG
			d.refreshDAG()
			d.syncLayout()
			return nil

		case "esc":
			if d.mode == sumModeDAG {
				d.mode = sumModeOverview
				d.rebuildPage()
				d.syncLayout()
				return nil
			}

		case "Y":
			if d.mode == sumModeYAML {
				d.mode = sumModeOverview
			} else {
				d.mode = sumModeYAML
			}
			d.rebuildPage()
			d.pager.GotoTop()
			d.syncLayout()
			return nil

		case "p":
			if !d.found || d.summary.OwnerName == "" {
				return info("No owner profile recorded on this ClusterSummary")
			}
			ownerNS := ""
			if d.summary.OwnerKind == "Profile" {
				ownerNS = d.summary.Namespace
			}
			return push(newProfileDetail(d.env, d.summary.OwnerKind, ownerNS, d.summary.OwnerName))

		case "o":
			if !d.found || d.summary.ClusterName == "" {
				return info("No target cluster recorded on this ClusterSummary")
			}
			return push(newClusterDetail(d.env, d.summary.ClusterType, d.summary.ClusterNamespace, d.summary.ClusterName))

		case "d":
			if !d.found || d.report == nil {
				return info("No DryRun ClusterReport found for this ClusterSummary")
			}
			return push(newReportDetail(d.env, d.report.Namespace, d.report.Name))

		case "r":
			if !d.found {
				return info("ClusterSummary no longer exists")
			}
			cs := d.summary
			client := d.env.client
			return requestConfirm(
				fmt.Sprintf("Force redeploy %s?", d.Title()),
				func(ctx context.Context) (string, error) {
					if err := client.Redeploy(ctx, "ClusterSummary", cs.Namespace, cs.Name); err != nil {
						return "", err
					}
					return fmt.Sprintf("Triggered redeploy for %s", d.Title()), nil
				},
			)

		case "y":
			if !d.found {
				return info("ClusterSummary no longer exists")
			}
			if strings.TrimSpace(d.summary.RawYAML) == "" {
				return info("No raw YAML available")
			}
			return yankText(d.Title()+" YAML", d.summary.RawYAML)
		}

		if d.mode == sumModeDAG {
			if d.dag != nil {
				cmd, _ := d.dag.handleKey(msg, d.env.count)
				return cmd
			}
			return nil
		}

		if msg.String() == "K" {
			return yankText("kubectl command", fmt.Sprintf("kubectl describe clustersummary -n %s %s", flat(d.namespace), flat(d.name)))
		}

		cmd, handled := d.pager.handleKey(msg, d.env.count)
		if handled {
			d.syncLayout()
		}
		return cmd
	}
	return nil
}

func (d *summaryDetail) View() string {
	w := max(d.width, 20)
	bar := d.modeBar(w)
	if d.mode == sumModeDAG {
		if d.dag == nil {
			return bar + "\n" + dimStyle.Render("  No reconciliation pipeline DAG available.")
		}
		return bar + "\n" + d.dag.View()
	}
	out := bar + "\n" + d.pager.View()
	if sb := d.pager.searchBar(w); sb != "" {
		out += "\n" + sb
	}
	return out
}

func (d *summaryDetail) modeBar(width int) string {
	tab := func(label string, active bool) string {
		if active {
			return badge(label, cAccent)
		}
		return barStyle.Padding(0, 1).Render(label)
	}
	left := tab("1 Overview", d.mode == sumModeOverview) + " " +
		tab("f Pipeline DAG", d.mode == sumModeDAG) + " " +
		tab("Y Raw YAML", d.mode == sumModeYAML)

	var rightParts []string
	if d.found {
		rightParts = append(rightParts, infoStyle.Render("p profile"))
		rightParts = append(rightParts, infoStyle.Render("o cluster"))
		if d.report != nil {
			rightParts = append(rightParts, purpleStyle.Render("d report"))
		}
		rightParts = append(rightParts, mutedStyle.Render("r redeploy"))
	}
	right := strings.Join(rightParts, dimStyle.Render(" · "))
	if cells(left)+cells(right)+2 > width {
		return ansi.Truncate(left, width, "…")
	}
	return spread(left, right, width)
}

func (d *summaryDetail) Keys() []key.Binding {
	if d.Typing() {
		return []key.Binding{
			key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "find")),
			keyCancel,
		}
	}
	if d.mode == sumModeDAG {
		keys := []key.Binding{keySumOverview, keySumDAG, keySumYAML, keySumProfile, keySumCluster}
		if d.dag != nil {
			keys = append(keys, d.dag.Keys()...)
		}
		return keys
	}
	keys := []key.Binding{keySumDAG, keySumYAML, keySumProfile, keySumCluster}
	if d.report != nil {
		keys = append(keys, keySumReport)
	}
	keys = append(keys, keySumRedeploy, keyPagerSearch)
	return keys
}

func (d *summaryDetail) Help() []key.Binding {
	base := []key.Binding{
		keySumOverview,
		keySumDAG,
		keySumYAML,
		keySumProfile,
		keySumCluster,
		keySumReport,
		keySumRedeploy,
		keySumYank,
		keySumKubectl,
		keyPagerSearch,
		keyPagerNext,
		keyPagerSec,
	}
	if d.mode == sumModeDAG && d.dag != nil {
		base = append(base, d.dag.Help()...)
	}
	return base
}

func (d *summaryDetail) rebuildPage() {
	w := d.width
	if w <= 0 {
		w = 100
	}
	d.lastRenderW = d.width

	pg := newPage()
	if !d.found {
		title := "ClusterSummary Not Found"
		msg := fmt.Sprintf("%s is not present in the current snapshot.", d.Title())
		if d.everFound {
			title = "ClusterSummary Deleted"
			msg = fmt.Sprintf("%s was deleted from the cluster.", d.Title())
		}
		pg.blank()
		pg.add(warnBoxStyle.Width(max(min(w, 72), 30)).Render(
			warnStyle.Bold(true).Render("▲ "+title) + "\n\n" +
				mutedStyle.Render(msg) + "\n" +
				dimStyle.Render("Press q to return to the previous view."),
		))
		d.pager.show(pg)
		return
	}

	if d.mode == sumModeYAML {
		pg.section("Raw YAML · "+d.Title(), w)
		if strings.TrimSpace(d.summary.RawYAML) == "" {
			pg.add(dimStyle.Render("  (raw YAML unavailable)"))
		} else {
			pg.add(colorizeYAML(d.summary.RawYAML))
		}
		d.pager.show(pg)
		return
	}

	d.renderOverview(&pg, w)
	d.pager.show(pg)
}

func (d *summaryDetail) renderOverview(pg *page, w int) {
	cs := d.summary

	// 1. Header Card
	pg.add(d.renderHeaderCard(cs, w))

	// 2. Diagnostics & Failures Banner (pinned right at top whenever issues exist)
	if len(d.diags) > 0 {
		pg.blank()
		pg.add(renderDiagnosticsBanner(d.diags, w))
	}

	// 3. Feature Summaries Matrix
	pg.section(fmt.Sprintf("Feature Summaries (%d)", len(cs.FeatureSummaries)), w)
	if len(cs.FeatureSummaries) == 0 {
		pg.add("  " + dimStyle.Render("No feature reconciliation status reported yet."))
	} else {
		for _, fs := range cs.FeatureSummaries {
			g, st := featureGlyph(fs.Status)
			statusLabel := string(fs.Status)
			if statusLabel == "" {
				statusLabel = "Pending"
			}

			var badges []string
			if fs.Hash != "" {
				badges = append(badges, dimStyle.Render("hash:"+sumShortHash(fs.Hash)))
			}
			if fs.ConsecutiveFailures > 0 {
				badges = append(badges, badge(fmt.Sprintf("×%d failures", fs.ConsecutiveFailures), cCrit))
			}
			if fs.FailureReason != "" {
				badges = append(badges, errStyle.Bold(true).Render("["+flat(fs.FailureReason)+"]"))
			}
			if !fs.LastAppliedTime.IsZero() {
				badges = append(badges, dimStyle.Render("applied "+ago(fs.LastAppliedTime)))
			}

			head := fmt.Sprintf("  %s %s  %s",
				st.Bold(true).Render(g),
				pad(boldStyle.Render(flat(fs.FeatureID)), 12),
				st.Bold(true).Render(pad(flat(statusLabel), 18)),
			)
			if len(badges) > 0 {
				head += "  " + strings.Join(badges, "  ")
			}
			pg.add(head)

			if fs.FailureMessage != "" {
				for _, wl := range wrapText(fs.FailureMessage, max(w-8, 24)) {
					pg.add("      " + errStyle.Render(wl))
				}
			}

			if gvks := cs.DeployedGVKs[fs.FeatureID]; len(gvks) > 0 {
				cleaned := make([]string, len(gvks))
				for i, gvk := range gvks {
					cleaned[i] = flat(gvk)
				}
				pg.add("      " + dimStyle.Render("deployed GVKs: ") + mutedStyle.Render(strings.Join(cleaned, ", ")))
			}

			if len(fs.ReferenceHashes) > 0 {
				pg.add("      " + dimStyle.Render("reference hashes:"))
				for _, rh := range fs.ReferenceHashes {
					ref := flat(rh.Kind) + "/"
					if rh.Namespace != "" {
						ref += flat(rh.Namespace) + "/"
					}
					ref += flat(rh.Name)
					src := ""
					if rh.Source != "" {
						src = flat(rh.Source) + " · "
					}
					pg.add(fmt.Sprintf("        • %s%s  %s",
						dimStyle.Render(src),
						mutedStyle.Render(ref),
						dimStyle.Render(sumShortHash(rh.Hash)),
					))
				}
			}
		}
	}

	// 4. Helm Release Summaries
	if len(cs.HelmReleaseSummaries) > 0 {
		pg.section(fmt.Sprintf("Helm Release Summaries (%d)", len(cs.HelmReleaseSummaries)), w)
		for _, hr := range cs.HelmReleaseSummaries {
			rel := flat(hr.ReleaseName)
			if hr.ReleaseNamespace != "" {
				rel = flat(hr.ReleaseNamespace) + "/" + rel
			}
			var stBadge string
			switch {
			case strings.EqualFold(hr.Status, "Managing"):
				stBadge = badge("Managing", cOK)
			case strings.EqualFold(hr.Status, "Conflict"):
				stBadge = badge("Conflict", cCrit)
			default:
				stBadge = badge(flat(hr.Status), cInk3)
			}

			chartStr := flat(hr.ChartName)
			if hr.ChartVersion != "" {
				chartStr += " " + accentStyle.Render(flat(hr.ChartVersion))
			}

			var flags []string
			if hr.NeedsRedeploy {
				flags = append(flags, badge("DRIFT · redeploy", cWarn))
			}
			if hr.LatestVersion != "" && hr.ChartVersion != "" && hr.LatestVersion != hr.ChartVersion {
				flags = append(flags, badge("↑ "+flat(hr.LatestVersion), cAccent))
			} else if hr.LatestPatchVersion != "" && hr.ChartVersion != "" && hr.LatestPatchVersion != hr.ChartVersion {
				flags = append(flags, badge("↑ patch "+flat(hr.LatestPatchVersion), cAccent))
			}

			line := fmt.Sprintf("  %s  %s  %s", stBadge, boldStyle.Render(rel), mutedStyle.Render(chartStr))
			if len(flags) > 0 {
				line += "  " + strings.Join(flags, " ")
			}
			pg.add(line)

			if hr.RepositoryName != "" || hr.RepoURL != "" {
				repo := strings.TrimSpace(flat(hr.RepositoryName) + " " + flat(hr.RepoURL))
				pg.add("      " + dimStyle.Render("repo: "+repo))
			}
			if hr.ConflictMessage != "" {
				for _, wl := range wrapText("Conflict: "+hr.ConflictMessage, max(w-8, 24)) {
					pg.add("      " + errStyle.Render(wl))
				}
			}
			if hr.FailureMessage != "" {
				for _, wl := range wrapText("Error: "+hr.FailureMessage, max(w-8, 24)) {
					pg.add("      " + errStyle.Render(wl))
				}
			}
		}
	}

	// 5. Drift History
	type driftEntry struct {
		featureID string
		res       sveltos.DriftedResource
		active    bool
	}
	var drifted []driftEntry
	activeDriftCount := 0
	driftTruncated := false
	for _, fs := range cs.FeatureSummaries {
		if fs.DriftHistory == nil {
			continue
		}
		if fs.DriftHistory.Truncated {
			driftTruncated = true
		}
		for _, dr := range fs.DriftHistory.Resources {
			act := sveltos.DriftedResourceIsActive(fs, dr)
			if act {
				activeDriftCount++
			}
			drifted = append(drifted, driftEntry{featureID: fs.FeatureID, res: dr, active: act})
		}
	}
	if len(drifted) > 0 {
		resolvedCount := len(drifted) - activeDriftCount
		var heading string
		switch {
		case activeDriftCount > 0 && resolvedCount > 0:
			heading = fmt.Sprintf("Drift History (%d active · %d resolved)", activeDriftCount, resolvedCount)
		case activeDriftCount > 0:
			heading = fmt.Sprintf("Drift History (%d drifted)", activeDriftCount)
		default:
			heading = fmt.Sprintf("Drift History (%d historical · resolved)", resolvedCount)
		}
		pg.section(heading, w)
		for _, item := range drifted {
			dr := item.res
			kind := flat(dr.Kind)
			if dr.Group != "" {
				kind = flat(dr.Group) + "/" + kind
			}
			name := flat(dr.Name)
			if dr.Namespace != "" {
				name = flat(dr.Namespace) + "/" + name
			}
			helmInfo := ""
			if dr.HelmReleaseName != "" {
				rel := flat(dr.HelmReleaseName)
				if dr.HelmReleaseNamespace != "" {
					rel = flat(dr.HelmReleaseNamespace) + "/" + rel
				}
				helmInfo = "  " + dimStyle.Render("helm:"+rel)
			}
			detected := ""
			if !dr.DetectedTime.IsZero() {
				detected = "  " + dimStyle.Render("detected "+ago(dr.DetectedTime))
			}
			if item.active {
				pg.add(fmt.Sprintf("  %s %s  %s  %s%s%s",
					warnStyle.Bold(true).Render("▲"),
					warnStyle.Render("["+flat(item.featureID)+"]"),
					warnStyle.Bold(true).Render(kind),
					warnStyle.Render(name),
					helmInfo,
					detected,
				))
			} else {
				pg.add(fmt.Sprintf("  %s %s  %s  %s%s%s  %s",
					okStyle.Render("✓"),
					dimStyle.Render("["+flat(item.featureID)+"]"),
					mutedStyle.Render(kind),
					mutedStyle.Render(name),
					helmInfo,
					detected,
					dimStyle.Render("resolved"),
				))
			}
		}
		if driftTruncated {
			pg.add("  " + dimStyle.Render("… additional drifted resources truncated by controller"))
		}
	}

	// 6. Pending Features (when suspended/paused)
	if len(cs.PendingFeatures) > 0 {
		pg.section(fmt.Sprintf("Pending Features (%d)", len(cs.PendingFeatures)), w)
		for _, pf := range cs.PendingFeatures {
			head := fmt.Sprintf("  %s  %s",
				purpleStyle.Bold(true).Render(flat(pf.FeatureID)),
				warnStyle.Render(flat(pf.Reason)),
			)
			pg.add(head)
			if pf.Message != "" {
				for _, wl := range wrapText(pf.Message, max(w-8, 24)) {
					pg.add("    " + mutedStyle.Render(wl))
				}
			}
			for _, it := range pf.Items {
				mark := sumPendingChangeMark(it.Change)
				resName := flat(it.Name)
				if it.Namespace != "" {
					resName = flat(it.Namespace) + "/" + resName
				}
				line := fmt.Sprintf("    %s  %s %s",
					mark,
					boldStyle.Render(flat(it.Kind)),
					mutedStyle.Render(resName),
				)
				if it.Detail != "" {
					line += "  " + dimStyle.Render("· "+flat(it.Detail))
				}
				pg.add(line)
			}
			if pf.ItemsTruncated {
				pg.add("    " + dimStyle.Render("… additional pending items truncated"))
			}
		}
	}

	// 7. Deployed Resources & Charts (from live ClusterConfiguration)
	d.renderDeployedSection(pg, cs, w)

	// 8. DryRun Report (if matching ClusterReport exists)
	if d.report != nil {
		d.renderDryRunReportSection(pg, *d.report, w)
	}
}

func (d *summaryDetail) renderHeaderCard(cs sveltos.ClusterSummary, w int) string {
	boxW := max(w, 24)
	innerW := max(boxW-4, 20)
	hg, hStyle := healthGlyph(d.health)
	smText, smStyle := syncModeShort(cs.SyncMode)

	topLeft := badge("ClusterSummary", cAccent) + " " + boldStyle.Render(flat(cs.Namespace)+"/"+flat(cs.Name))
	topRight := hStyle.Bold(true).Render(hg+" "+d.health.String()) + "  " +
		smStyle.Render(smText) + "  " +
		dimStyle.Render(fmt.Sprintf("tier:%d", cs.Tier)) + "  " +
		dimStyle.Render("age:"+age(cs.CreatedAt))

	lines := []string{spread(topLeft, topRight, innerW)}

	ownerLabel := flat(cs.OwnerKind) + "/" + flat(cs.OwnerName)
	if cs.OwnerKind == "Profile" && cs.Namespace != "" {
		ownerLabel = flat(cs.OwnerKind) + "/" + flat(cs.Namespace) + "/" + flat(cs.OwnerName)
	}
	clusterLabel := flat(cs.ClusterType) + ": " + flat(cs.ClusterNamespace) + "/" + flat(cs.ClusterName)
	lines = append(lines,
		dimStyle.Render("Owner:    ")+accentStyle.Render(ownerLabel)+dimStyle.Render("  (p)")+
			"    "+dimStyle.Render("Cluster: ")+boldStyle.Render(clusterLabel)+dimStyle.Render("  (o)"),
	)

	if cs.Dependencies != "" {
		depStyle := mutedStyle
		low := strings.ToLower(cs.Dependencies)
		if !strings.EqualFold(cs.Dependencies, "no dependencies") &&
			!strings.Contains(low, "all dependencies deployed") &&
			!strings.Contains(low, "satisfied") {
			depStyle = warnStyle
		}
		lines = append(lines, dimStyle.Render("Deps:     ")+depStyle.Render(flat(cs.Dependencies)))
	}

	var timing []string
	if cs.LastHandledRequest != "" {
		timing = append(timing, "lastRequest="+flat(cs.LastHandledRequest))
	}
	if !cs.NextReconcileTime.IsZero() {
		timing = append(timing, "nextReconcile="+cs.NextReconcileTime.Format("15:04:05 MST"))
	}
	if len(timing) > 0 {
		lines = append(lines, dimStyle.Render("Sync:     ")+mutedStyle.Render(strings.Join(timing, " · ")))
	}

	if cs.Paused || cs.ReconciliationSuspended {
		reason := flat(cs.SuspensionReason)
		if reason == "" {
			reason = "Reconciliation suspended"
		}
		lines = append(lines, badge("PAUSED", cDone)+" "+purpleStyle.Render(reason))
	}

	return renderCard(healthColor(d.health), w, lines)
}

func (d *summaryDetail) renderDeployedSection(pg *page, cs sveltos.ClusterSummary, w int) {
	if d.config == nil {
		pg.section("Deployed Resources & Charts", w)
		pg.add("  " + dimStyle.Render("No matching ClusterConfiguration found for target cluster."))
		return
	}
	features := d.config.Profiles[cs.OwnerKey()]
	chartCount, resCount := 0, 0
	for _, f := range features {
		chartCount += len(f.Charts)
		resCount += len(f.Resources)
	}
	pg.section(fmt.Sprintf("Deployed Resources & Charts (%d charts · %d resources)", chartCount, resCount), w)
	if len(features) == 0 || (chartCount == 0 && resCount == 0) {
		pg.add("  " + dimStyle.Render("No deployed charts or resources recorded in ClusterConfiguration."))
		return
	}

	for _, f := range features {
		if len(f.Charts) > 0 {
			pg.add("  " + boldStyle.Render("Charts ["+flat(f.FeatureID)+"]:"))
			for _, ch := range f.Charts {
				rel := flat(ch.ReleaseName)
				if ch.Namespace != "" {
					rel = flat(ch.Namespace) + "/" + rel
				}
				ver := flat(ch.ChartVersion)
				if ch.AppVersion != "" {
					ver += " (app " + flat(ch.AppVersion) + ")"
				}
				applied := ""
				if !ch.LastAppliedTime.IsZero() {
					applied = "  " + dimStyle.Render(ago(ch.LastAppliedTime))
				}
				pg.add(fmt.Sprintf("    • %s  %s  %s%s",
					boldStyle.Render(rel),
					accentStyle.Render(ver),
					dimStyle.Render(flat(ch.RepoURL)),
					applied,
				))
			}
		}
		if len(f.Resources) > 0 {
			pg.add("  " + boldStyle.Render("Resources ["+flat(f.FeatureID)+"]:"))
			for _, res := range f.Resources {
				gv := flat(res.Version)
				if res.Group != "" {
					gv = flat(res.Group) + "/" + gv
				}
				name := flat(res.Name)
				if res.Namespace != "" {
					name = flat(res.Namespace) + "/" + name
				}
				meta := ""
				if res.DeploymentType != "" {
					meta += " [" + flat(res.DeploymentType) + "]"
				}
				if !res.LastAppliedTime.IsZero() {
					meta += " · " + ago(res.LastAppliedTime)
				}
				pg.add(fmt.Sprintf("    • %s %s  %s%s",
					boldStyle.Render(flat(res.Kind)),
					mutedStyle.Render(name),
					dimStyle.Render(gv),
					dimStyle.Render(meta),
				))
			}
		}
	}
}

func (d *summaryDetail) renderDryRunReportSection(pg *page, r sveltos.ClusterReport, w int) {
	creates, updates, deletes, conflicts, errs := sveltos.ReportSummary(r)
	pg.section(fmt.Sprintf("DryRun Report (%s/%s)", flat(r.Namespace), flat(r.Name)), w)
	pg.add(fmt.Sprintf("  %s  %s  %s  %s  %s   %s",
		okStyle.Render(fmt.Sprintf("+%d create", creates)),
		warnStyle.Render(fmt.Sprintf("~%d update", updates)),
		errStyle.Render(fmt.Sprintf("-%d delete", deletes)),
		errStyle.Bold(true).Render(fmt.Sprintf("!%d conflict", conflicts)),
		errStyle.Bold(true).Render(fmt.Sprintf("✗%d error", errs)),
		dimStyle.Render("(press d for full report)"),
	))

	if len(r.ReleaseReports) > 0 {
		pg.add("  " + boldStyle.Render("Helm Releases:"))
		for _, rr := range r.ReleaseReports {
			rel := flat(rr.ReleaseName)
			if rr.ReleaseNamespace != "" {
				rel = flat(rr.ReleaseNamespace) + "/" + rel
			}
			line := fmt.Sprintf("    %s  %s %s",
				sumActionBadge(rr.Action),
				boldStyle.Render(rel),
				dimStyle.Render(flat(rr.ChartVersion)),
			)
			if rr.Message != "" {
				line += "  " + mutedStyle.Render("— "+flat(rr.Message))
			}
			pg.add(line)
		}
	}

	addResReports := func(label string, list []sveltos.ResourceReport) {
		if len(list) == 0 {
			return
		}
		pg.add("  " + boldStyle.Render(label+":"))
		for _, rr := range list {
			name := flat(rr.Name)
			if rr.Namespace != "" {
				name = flat(rr.Namespace) + "/" + name
			}
			line := fmt.Sprintf("    %s  %s %s",
				sumActionBadge(rr.Action),
				boldStyle.Render(flat(rr.Kind)),
				mutedStyle.Render(name),
			)
			if rr.Message != "" {
				line += "  " + dimStyle.Render("— "+flat(rr.Message))
			}
			pg.add(line)
		}
	}
	addResReports("Helm Resources", r.HelmResourceReports)
	addResReports("Policy Resources", r.ResourceReports)
	addResReports("Kustomize Resources", r.KustomizeResourceReports)
}

func sumShortHash(h string) string {
	h = flat(h)
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

func sumPendingChangeMark(change string) string {
	switch strings.ToLower(strings.TrimSpace(change)) {
	case "added", "add", "create", "created":
		return addStyle.Render(" + Added ")
	case "removed", "remove", "delete", "deleted":
		return delStyle.Render(" - Removed ")
	case "changed", "change", "update", "updated":
		return warnStyle.Bold(true).Render(" ~ Changed ")
	default:
		return mutedStyle.Render(" · " + flat(change) + " ")
	}
}

func sumActionBadge(action string) string {
	a := flat(action)
	switch a {
	case "Create", "Install":
		return okStyle.Bold(true).Render(pad("+"+a, 10))
	case "Update", "Upgrade", "Update Values":
		return warnStyle.Bold(true).Render(pad("~"+a, 10))
	case "Delete":
		return errStyle.Bold(true).Render(pad("-"+a, 10))
	case "Conflict", "Error":
		return badge(a, cCrit)
	default:
		return dimStyle.Render(pad(a, 10))
	}
}
