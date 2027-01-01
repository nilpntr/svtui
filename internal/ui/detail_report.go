package ui

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/nilpntr/svtui/internal/sveltos"
)

var (
	keyReportProfile = key.NewBinding(key.WithKeys("p"), key.WithHelp("p", "owner profile"))
	keyReportYAML    = key.NewBinding(key.WithKeys("Y"), key.WithHelp("Y", "raw yaml"))
	keyReportCopy    = key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "copy yaml"))
)

type reportDetail struct {
	e         *env
	namespace string
	name      string
	pager     pager
	width     int
	height    int
	rawYAML   bool
}

var (
	_ screen   = (*reportDetail)(nil)
	_ syncable = (*reportDetail)(nil)
)

func newReportDetail(e *env, namespace, name string) screen {
	d := &reportDetail{
		e:         e,
		namespace: namespace,
		name:      name,
		pager:     newPager(e.isDark),
	}
	d.rebuild()
	return d
}

func (d *reportDetail) find() (sveltos.ClusterReport, bool) {
	for _, r := range d.e.snap.Reports {
		if r.Namespace == d.namespace && r.Name == d.name {
			return r, true
		}
	}
	return sveltos.ClusterReport{}, false
}

func (d *reportDetail) Init() tea.Cmd {
	d.rebuild()
	return nil
}

func (d *reportDetail) onSnapshot() {
	d.rebuild()
}

func (d *reportDetail) SetSize(width, height int) {
	widthChanged := width != d.width
	d.width, d.height = width, height
	barH := 0
	if d.pager.searching || d.pager.query != "" {
		barH = 1
	}
	d.pager.SetWidth(max(width, 1))
	d.pager.SetHeight(max(height-barH, 1))
	if widthChanged || len(d.pager.page.rows) == 0 {
		d.rebuild()
	}
}

func (d *reportDetail) Title() string {
	return flat("ClusterReport " + d.namespace + "/" + d.name)
}

func (d *reportDetail) Status() string {
	if d.rawYAML {
		return "YAML"
	}
	r, ok := d.find()
	if !ok {
		return "not found"
	}
	creates, updates, deletes, conflicts, errs := sveltos.ReportSummary(r)
	return fmt.Sprintf("+%d ~%d -%d !%d", creates, updates, deletes, conflicts+errs)
}

func (d *reportDetail) Typing() bool { return d.pager.Typing() }

func (d *reportDetail) Keys() []key.Binding {
	if d.pager.Typing() {
		return []key.Binding{
			key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "search")),
			keyCancel,
		}
	}
	return []key.Binding{keyReportProfile, keyReportYAML, keyReportCopy, keyPagerSearch, keyPagerSec}
}

func (d *reportDetail) Help() []key.Binding {
	return []key.Binding{
		keyReportProfile,
		keyReportYAML,
		keyReportCopy,
		keyPagerSearch,
		keyPagerNext,
		keyPagerSec,
	}
}

func (d *reportDetail) Update(msg tea.Msg) tea.Cmd {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	if d.pager.Typing() {
		cmd, _ := d.pager.handleKey(k, d.e.count)
		d.SetSize(d.width, d.height)
		return cmd
	}

	switch k.String() {
	case "Y":
		d.rawYAML = !d.rawYAML
		d.pager.GotoTop()
		d.rebuild()
		return nil
	case "y":
		r, ok := d.find()
		if !ok || strings.TrimSpace(r.RawYAML) == "" {
			return info("No YAML available for this ClusterReport")
		}
		return yankText("ClusterReport YAML", r.RawYAML)
	case "esc":
		if d.pager.query != "" {
			cmd, _ := d.pager.handleKey(k, d.e.count)
			d.SetSize(d.width, d.height)
			return cmd
		}
		if d.rawYAML {
			d.rawYAML = false
			d.pager.GotoTop()
			d.rebuild()
			return nil
		}
		return nil
	case "p":
		r, ok := d.find()
		if !ok || r.OwnerName == "" {
			return info("No owner profile recorded on this report")
		}
		ownerNS := ""
		if r.OwnerKind == "Profile" {
			ownerNS = r.Namespace
		}
		return push(newProfileDetail(d.e, r.OwnerKind, ownerNS, r.OwnerName))
	}

	cmd, handled := d.pager.handleKey(k, d.e.count)
	if handled {
		d.SetSize(d.width, d.height)
	}
	return cmd
}

func (d *reportDetail) View() string {
	body := d.pager.View()
	if bar := d.pager.searchBar(d.width); bar != "" {
		return body + "\n" + bar
	}
	return body
}

func (d *reportDetail) rebuild() {
	w := max(d.width, 60)
	pg := newPage()

	r, ok := d.find()
	if !ok {
		pg.add(warnStyle.Render("ClusterReport not found in current snapshot."))
		pg.add(dimStyle.Render("Press R to refresh or q to go back."))
		d.pager.show(pg)
		return
	}

	if d.rawYAML {
		pg.add(badge("RAW YAML", cDone) + " " + boldStyle.Render(flat("ClusterReport/"+r.Key())) + "  " + dimStyle.Render("Y/esc to close · y to copy"))
		pg.blank()
		if strings.TrimSpace(r.RawYAML) == "" {
			pg.add(dimStyle.Render("(no raw YAML captured for this resource)"))
		} else {
			pg.add(colorizeYAML(r.RawYAML))
		}
		d.pager.show(pg)
		return
	}

	creates, updates, deletes, conflicts, errs := sveltos.ReportSummary(r)
	issues := conflicts + errs

	// Header card
	var cardLines []string
	cardLines = append(cardLines,
		badge("DRYRUN REPORT", cDone)+" "+boldStyle.Render(flat(r.Key()))+"  "+dimStyle.Render("created "+ago(r.CreatedAt)),
	)

	ownerStr := flat(r.OwnerName)
	if r.OwnerKind != "" {
		ownerStr = flat(r.OwnerKind + "/" + r.OwnerName)
	}
	clusterStr := flat(r.ClusterName)
	if r.ClusterNamespace != "" {
		clusterStr = flat(r.ClusterNamespace + "/" + r.ClusterName)
	}
	if r.ClusterType != "" {
		clusterStr += " (" + flat(r.ClusterType) + ")"
	}
	cardLines = append(cardLines,
		fmt.Sprintf("%s %s   %s %s",
			dimStyle.Render("Owner Profile:"), accentStyle.Render(ownerStr),
			dimStyle.Render("Target Cluster:"), boldStyle.Render(clusterStr),
		),
	)

	summaryPills := []string{
		okStyle.Bold(true).Render(fmt.Sprintf("+%d create", creates)),
		warnStyle.Bold(true).Render(fmt.Sprintf("~%d update", updates)),
		errStyle.Render(fmt.Sprintf("-%d delete", deletes)),
	}
	if issues > 0 {
		summaryPills = append(summaryPills, errStyle.Bold(true).Render(fmt.Sprintf("!%d conflict/error", issues)))
	} else {
		summaryPills = append(summaryPills, dimStyle.Render("!0 conflict/error"))
	}
	cardLines = append(cardLines, dimStyle.Render("Changes: ")+strings.Join(summaryPills, "  ·  "))

	borderColor := cDone
	if issues > 0 {
		borderColor = cCrit
	} else if creates+updates+deletes > 0 {
		borderColor = cWarn
	}
	pg.add(boxStyle.BorderForeground(borderColor).Width(max(w, 24)).Render(strings.Join(cardLines, "\n")))

	// Helm Release Reports
	pg.section(fmt.Sprintf("Helm Release Reports (%d)", len(r.ReleaseReports)), w)
	if len(r.ReleaseReports) == 0 {
		pg.add(dimStyle.Render("  No Helm release changes reported."))
	} else {
		for _, rr := range r.ReleaseReports {
			rel := flat(rr.ReleaseName)
			if rr.ReleaseNamespace != "" {
				rel = flat(rr.ReleaseNamespace) + "/" + rel
			}
			line := fmt.Sprintf("  %s  %s",
				reportReleaseActionBadge(rr.Action),
				boldStyle.Render(rel),
			)
			if rr.ChartVersion != "" {
				line += "  " + mutedStyle.Render("v"+strings.TrimPrefix(flat(rr.ChartVersion), "v"))
			}
			pg.add(line)
			if rr.Message != "" {
				msgSt := mutedStyle
				if strings.EqualFold(rr.Action, "Conflict") {
					msgSt = errStyle
				}
				for _, wl := range wrapText(rr.Message, max(w-6, 20)) {
					pg.add("      " + msgSt.Render(wl))
				}
			}
		}
	}

	// PolicyRef Resource Reports
	renderReportResourceSection(&pg, "PolicyRef Resource Reports", r.ResourceReports, w)

	// Helm Resource Reports
	renderReportResourceSection(&pg, "Helm Resource Reports", r.HelmResourceReports, w)

	// Kustomize Resource Reports
	renderReportResourceSection(&pg, "Kustomize Resource Reports", r.KustomizeResourceReports, w)

	d.pager.show(pg)
}

func renderReportResourceSection(pg *page, title string, items []sveltos.ResourceReport, w int) {
	pg.section(fmt.Sprintf("%s (%d)", title, len(items)), w)
	if len(items) == 0 {
		pg.add(dimStyle.Render("  None."))
		return
	}
	for _, rr := range items {
		gvk := formatResourceGVK(rr.Group, rr.Version, rr.Kind)
		target := flat(rr.Name)
		if rr.Namespace != "" {
			target = flat(rr.Namespace) + "/" + target
		}
		pg.add(fmt.Sprintf("  %s  %s  %s",
			reportResourceActionBadge(rr.Action),
			infoStyle.Render(gvk),
			boldStyle.Render(target),
		))
		if rr.Message != "" {
			msgSt := mutedStyle
			if strings.EqualFold(rr.Action, "Conflict") || strings.EqualFold(rr.Action, "Error") {
				msgSt = errStyle
			}
			for _, wl := range wrapText(rr.Message, max(w-6, 20)) {
				pg.add("      " + msgSt.Render(wl))
			}
		}
	}
}

func reportReleaseActionBadge(action string) string {
	a := flat(action)
	switch a {
	case "Install":
		return badge("INSTALL", cOK)
	case "Upgrade":
		return badge("UPGRADE", cWarn)
	case "Update Values":
		return badge("UPDATE VALUES", cWarn)
	case "Delete":
		return badge("DELETE", cCrit)
	case "Conflict":
		return errStyle.Bold(true).Render("✗ CONFLICT")
	case "No Action", "":
		return dimStyle.Render("NO ACTION")
	default:
		return mutedStyle.Render(a)
	}
}

func reportResourceActionBadge(action string) string {
	a := flat(action)
	switch a {
	case "Create":
		return okStyle.Bold(true).Render(pad("+ CREATE", 10))
	case "Update":
		return warnStyle.Bold(true).Render(pad("~ UPDATE", 10))
	case "Delete":
		return errStyle.Render(pad("- DELETE", 10))
	case "Conflict":
		return errStyle.Bold(true).Render(pad("! CONFLICT", 10))
	case "Error":
		return errStyle.Bold(true).Render(pad("✗ ERROR", 10))
	case "No Action", "":
		return dimStyle.Render(pad("· NOOP", 10))
	default:
		return mutedStyle.Render(pad(a, 10))
	}
}

// --- Extra resources detail screen (Classifier, EventSource, ClusterHealthCheck) ---

type extraDetail struct {
	e       *env
	kind    string
	name    string
	pager   pager
	width   int
	height  int
	rawYAML bool
}

var (
	_ screen   = (*extraDetail)(nil)
	_ syncable = (*extraDetail)(nil)
)

func newExtraDetail(e *env, kind, name string) screen {
	d := &extraDetail{
		e:     e,
		kind:  kind,
		name:  name,
		pager: newPager(e.isDark),
	}
	d.rebuild()
	return d
}

func (d *extraDetail) Init() tea.Cmd {
	d.rebuild()
	return nil
}

func (d *extraDetail) onSnapshot() {
	d.rebuild()
}

func (d *extraDetail) SetSize(width, height int) {
	widthChanged := width != d.width
	d.width, d.height = width, height
	barH := 0
	if d.pager.searching || d.pager.query != "" {
		barH = 1
	}
	d.pager.SetWidth(max(width, 1))
	d.pager.SetHeight(max(height-barH, 1))
	if widthChanged || len(d.pager.page.rows) == 0 {
		d.rebuild()
	}
}

func (d *extraDetail) Title() string {
	return flat(d.kind + " " + d.name)
}

func (d *extraDetail) Status() string {
	if d.rawYAML {
		return "YAML"
	}
	return flat(d.kind)
}

func (d *extraDetail) Typing() bool { return d.pager.Typing() }

func (d *extraDetail) Keys() []key.Binding {
	if d.pager.Typing() {
		return []key.Binding{
			key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "search")),
			keyCancel,
		}
	}
	return []key.Binding{keyReportYAML, keyReportCopy, keyPagerSearch, keyPagerSec}
}

func (d *extraDetail) Help() []key.Binding {
	return []key.Binding{
		keyReportYAML,
		keyReportCopy,
		keyPagerSearch,
		keyPagerNext,
		keyPagerSec,
	}
}

func (d *extraDetail) currentYAML() (string, bool) {
	switch d.kind {
	case "Classifier":
		for _, cl := range d.e.snap.Classifiers {
			if cl.Name == d.name {
				return cl.RawYAML, true
			}
		}
	case "EventSource":
		for _, es := range d.e.snap.EventSources {
			if es.Name == d.name {
				return es.RawYAML, true
			}
		}
	case "ClusterHealthCheck":
		for _, hc := range d.e.snap.HealthChecks {
			if hc.Name == d.name {
				return hc.RawYAML, true
			}
		}
	}
	return "", false
}

func (d *extraDetail) Update(msg tea.Msg) tea.Cmd {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	if d.pager.Typing() {
		cmd, _ := d.pager.handleKey(k, d.e.count)
		d.SetSize(d.width, d.height)
		return cmd
	}

	switch k.String() {
	case "Y":
		d.rawYAML = !d.rawYAML
		d.pager.GotoTop()
		d.rebuild()
		return nil
	case "y":
		raw, ok := d.currentYAML()
		if !ok || strings.TrimSpace(raw) == "" {
			return info("No YAML available for " + flat(d.kind+"/"+d.name))
		}
		return yankText(flat(d.kind)+" YAML", raw)
	case "esc":
		if d.pager.query != "" {
			cmd, _ := d.pager.handleKey(k, d.e.count)
			d.SetSize(d.width, d.height)
			return cmd
		}
		if d.rawYAML {
			d.rawYAML = false
			d.pager.GotoTop()
			d.rebuild()
			return nil
		}
		return nil
	}

	cmd, handled := d.pager.handleKey(k, d.e.count)
	if handled {
		d.SetSize(d.width, d.height)
	}
	return cmd
}

func (d *extraDetail) View() string {
	body := d.pager.View()
	if bar := d.pager.searchBar(d.width); bar != "" {
		return body + "\n" + bar
	}
	return body
}

func (d *extraDetail) rebuild() {
	w := max(d.width, 60)
	pg := newPage()

	if d.rawYAML {
		raw, ok := d.currentYAML()
		if !ok {
			pg.add(warnStyle.Render(flat(d.kind) + " not found in current snapshot."))
			d.pager.show(pg)
			return
		}
		pg.add(badge("RAW YAML", cAccent) + " " + boldStyle.Render(flat(d.kind+"/"+d.name)) + "  " + dimStyle.Render("Y/esc to close · y to copy"))
		pg.blank()
		if strings.TrimSpace(raw) == "" {
			pg.add(dimStyle.Render("(no raw YAML captured for this resource)"))
		} else {
			pg.add(colorizeYAML(raw))
		}
		d.pager.show(pg)
		return
	}

	switch d.kind {
	case "Classifier":
		d.rebuildClassifier(&pg, w)
	case "EventSource":
		d.rebuildEventSource(&pg, w)
	case "ClusterHealthCheck":
		d.rebuildHealthCheck(&pg, w)
	default:
		pg.add(warnStyle.Render("Unsupported resource kind: " + flat(d.kind)))
	}
	d.pager.show(pg)
}

func (d *extraDetail) rebuildClassifier(pg *page, w int) {
	var found *sveltos.Classifier
	for i := range d.e.snap.Classifiers {
		if d.e.snap.Classifiers[i].Name == d.name {
			found = &d.e.snap.Classifiers[i]
			break
		}
	}
	if found == nil {
		pg.add(warnStyle.Render("Classifier not found in current snapshot."))
		return
	}
	cl := *found

	card := strings.Join([]string{
		badge("CLASSIFIER", cAccent) + " " + boldStyle.Render(flat(cl.Name)) + "  " + dimStyle.Render("created "+ago(cl.CreatedAt)),
		fmt.Sprintf("%s %s   %s %s   %s %s",
			dimStyle.Render("Applied Labels:"), boldStyle.Render(fmt.Sprintf("%d", len(cl.ClassifierLabels))),
			dimStyle.Render("K8s Constraints:"), boldStyle.Render(fmt.Sprintf("%d", len(cl.K8sConstraints))),
			dimStyle.Render("Matched Clusters:"), okStyle.Render(fmt.Sprintf("%d", len(cl.MatchingClusters))),
		),
	}, "\n")
	pg.add(boxStyle.Width(max(w, 24)).Render(card))

	pg.section("Classifier Labels", w)
	renderSortedKVTable(pg, "Labels Applied to Matched Clusters", cl.ClassifierLabels, w)

	pg.section(fmt.Sprintf("Kubernetes Version Constraints (%d)", len(cl.K8sConstraints)), w)
	if len(cl.K8sConstraints) == 0 {
		pg.add(dimStyle.Render("  No Kubernetes version constraints defined."))
	} else {
		for _, c := range cl.K8sConstraints {
			pg.add("  " + infoStyle.Render("•") + " " + mutedStyle.Render(flat(c)))
		}
	}

	pg.section(fmt.Sprintf("Matching Clusters (%d)", len(cl.MatchingClusters)), w)
	if len(cl.MatchingClusters) == 0 {
		pg.add(dimStyle.Render("  No clusters currently match this Classifier."))
	} else {
		sorted := slices.Clone(cl.MatchingClusters)
		slices.SortFunc(sorted, func(a, b sveltos.ClusterInfo) int {
			return strings.Compare(a.Cluster.Key(), b.Cluster.Key())
		})
		for _, ci := range sorted {
			st := okStyle.Render(flat(ci.Status))
			if ci.FailureMessage != "" || strings.Contains(strings.ToLower(ci.Status), "fail") {
				st = errStyle.Bold(true).Render(flat(ci.Status))
			} else if ci.Status == "" {
				st = dimStyle.Render("-")
			}
			pg.add(fmt.Sprintf("  %s  %s", boldStyle.Render(flat(ci.Cluster.Key())), st))
			if ci.FailureMessage != "" {
				for _, wl := range wrapText(ci.FailureMessage, max(w-6, 20)) {
					pg.add("      " + errStyle.Render(wl))
				}
			}
		}
	}

	if len(cl.Labels) > 0 {
		pg.section("Metadata Labels", w)
		renderSortedKVTable(pg, "Labels", cl.Labels, w)
	}
}

func (d *extraDetail) rebuildEventSource(pg *page, w int) {
	var found *sveltos.EventSource
	for i := range d.e.snap.EventSources {
		if d.e.snap.EventSources[i].Name == d.name {
			found = &d.e.snap.EventSources[i]
			break
		}
	}
	if found == nil {
		pg.add(warnStyle.Render("EventSource not found in current snapshot."))
		return
	}
	es := *found

	collectStr := dimStyle.Render("false")
	if es.CollectResources {
		collectStr = okStyle.Bold(true).Render("true")
	}
	luaStr := dimStyle.Render("no")
	if es.HasAggregatedLua {
		luaStr = accentStyle.Render("yes")
	}

	card := strings.Join([]string{
		badge("EVENTSOURCE", cAccent) + " " + boldStyle.Render(flat(es.Name)) + "  " + dimStyle.Render("created "+ago(es.CreatedAt)),
		fmt.Sprintf("%s %s   %s %s   %s %s   %s %s",
			dimStyle.Render("CollectResources:"), collectStr,
			dimStyle.Render("ResourceSelectors:"), boldStyle.Render(fmt.Sprintf("%d", es.SelectorCount)),
			dimStyle.Render("AggregatedLua:"), luaStr,
			dimStyle.Render("MessagingCriteria:"), boldStyle.Render(fmt.Sprintf("%d", es.MessagingCriteria)),
		),
	}, "\n")
	pg.add(boxStyle.Width(max(w, 24)).Render(card))

	pg.section("Specification Overview", w)
	pg.add("  " + infoStyle.Render(pad("CollectResources", 22)) + " " + collectStr)
	pg.add("  " + infoStyle.Render(pad("ResourceSelectors", 22)) + " " + boldStyle.Render(countWord(es.SelectorCount, "selector")))
	pg.add("  " + infoStyle.Render(pad("AggregatedSelection", 22)) + " " + luaStr)
	pg.add("  " + infoStyle.Render(pad("MessagingCriteria", 22)) + " " + boldStyle.Render(countWord(es.MessagingCriteria, "rule")))
	pg.blank()
	pg.add(dimStyle.Render("  Press Y to inspect full resource selectors, Lua scripts, and messaging rules in Raw YAML."))
}

func (d *extraDetail) rebuildHealthCheck(pg *page, w int) {
	var found *sveltos.ClusterHealthCheck
	for i := range d.e.snap.HealthChecks {
		if d.e.snap.HealthChecks[i].Name == d.name {
			found = &d.e.snap.HealthChecks[i]
			break
		}
	}
	if found == nil {
		pg.add(warnStyle.Render("ClusterHealthCheck not found in current snapshot."))
		return
	}
	hc := *found

	failingClusters := 0
	var diags []sveltos.Diagnostic
	for _, cc := range hc.ClusterConditions {
		if cc.Failing > 0 {
			failingClusters++
			detail := strings.Join(cc.Messages, "; ")
			diags = append(diags, sveltos.Diagnostic{
				Severity: "ERROR",
				Source:   cc.Cluster.Short(),
				Summary:  fmt.Sprintf("%d/%d health check(s) failing", cc.Failing, cc.Total),
				Detail:   detail,
			})
		}
	}

	lvl := sveltos.HealthHealthy
	if failingClusters > 0 {
		lvl = sveltos.HealthFailed
	} else if len(hc.ClusterConditions) == 0 {
		lvl = sveltos.HealthUnknown
	}
	glyph, _ := healthGlyph(lvl)

	sel := hc.ClusterSelector
	if sel == "" {
		sel = "(none)"
	}
	notifStr := "(none)"
	if len(hc.Notifications) > 0 {
		parts := make([]string, len(hc.Notifications))
		for i, n := range hc.Notifications {
			parts[i] = flat(n)
		}
		notifStr = strings.Join(parts, ", ")
	}

	card := strings.Join([]string{
		badge("HEALTHCHECK", cAccent) + " " + boldStyle.Render(flat(hc.Name)) + " " + badge(glyph+" "+lvl.String(), healthColor(lvl)) + "  " + dimStyle.Render("created "+ago(hc.CreatedAt)),
		fmt.Sprintf("%s %s   %s %s",
			dimStyle.Render("ClusterSelector:"), infoStyle.Render(flat(sel)),
			dimStyle.Render("LivenessChecks:"), boldStyle.Render(fmt.Sprintf("%d", hc.LivenessCount)),
		),
		dimStyle.Render("Notifications: ") + mutedStyle.Render(notifStr),
	}, "\n")
	pg.add(boxStyle.BorderForeground(healthColor(lvl)).Width(max(w, 24)).Render(card))

	if banner := renderDiagnosticsBanner(diags, w); banner != "" {
		pg.blank()
		pg.add(banner)
	}

	pg.section(fmt.Sprintf("Cluster Conditions (%d)", len(hc.ClusterConditions)), w)
	if len(hc.ClusterConditions) == 0 {
		pg.add(dimStyle.Render("  No cluster health conditions reported yet."))
		return
	}
	sorted := slices.Clone(hc.ClusterConditions)
	slices.SortFunc(sorted, func(a, b sveltos.ClusterConditionSummary) int {
		if (a.Failing > 0) != (b.Failing > 0) {
			if a.Failing > 0 {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Cluster.Key(), b.Cluster.Key())
	})
	for _, cc := range sorted {
		var statusStr string
		if cc.Failing > 0 {
			statusStr = errStyle.Bold(true).Render(fmt.Sprintf("✗ %d/%d failing", cc.Failing, cc.Total))
		} else {
			statusStr = okStyle.Render(fmt.Sprintf("✓ %d/%d passing", cc.Total, cc.Total))
		}
		pg.add(fmt.Sprintf("  %s  %s", boldStyle.Render(flat(cc.Cluster.Key())), statusStr))
		for _, m := range cc.Messages {
			for _, wl := range wrapText(m, max(w-6, 20)) {
				pg.add("      " + errStyle.Render(wl))
			}
		}
	}
}
