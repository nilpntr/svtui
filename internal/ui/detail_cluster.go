package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/nilpntr/svtui/internal/sveltos"
)

var (
	keyClusterSummary = key.NewBinding(key.WithKeys("s"), key.WithHelp("s", "open summary"))
	keyClusterScope   = key.NewBinding(key.WithKeys("S"), key.WithHelp("S", "scope cluster"))
	keyClusterPause   = key.NewBinding(key.WithKeys("P"), key.WithHelp("P", "pause/resume"))
	keyClusterYAML    = key.NewBinding(key.WithKeys("Y"), key.WithHelp("Y", "raw yaml"))
	keyClusterCopy    = key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "copy yaml"))
)

type clusterDetail struct {
	e           *env
	clusterType string
	namespace   string
	name        string
	pager       pager
	width       int
	height      int
	rawYAML     bool
}

var (
	_ screen   = (*clusterDetail)(nil)
	_ syncable = (*clusterDetail)(nil)
)

func newClusterDetail(e *env, clusterType, namespace, name string) screen {
	d := &clusterDetail{
		e:           e,
		clusterType: clusterType,
		namespace:   namespace,
		name:        name,
		pager:       newPager(e.isDark),
	}
	d.rebuild()
	return d
}

func (d *clusterDetail) find() (sveltos.ManagedCluster, bool) {
	want := sveltos.ClusterKey(d.clusterType, d.namespace, d.name)
	for _, c := range d.e.snap.Clusters {
		if c.Key() == want {
			return c, true
		}
	}
	if d.clusterType == "" {
		for _, c := range d.e.snap.Clusters {
			if c.Namespace == d.namespace && c.Name == d.name {
				return c, true
			}
		}
	}
	return sveltos.ManagedCluster{}, false
}

func (d *clusterDetail) Init() tea.Cmd {
	d.rebuild()
	return nil
}

func (d *clusterDetail) onSnapshot() {
	d.rebuild()
}

func (d *clusterDetail) SetSize(width, height int) {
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

func (d *clusterDetail) Title() string {
	if c, ok := d.find(); ok {
		return flat(c.Kind + " " + c.Short())
	}
	label := d.name
	if d.namespace != "" {
		label = d.namespace + "/" + d.name
	}
	if d.clusterType != "" {
		return flat(d.clusterType + " " + label)
	}
	return flat("Cluster " + label)
}

func (d *clusterDetail) Status() string {
	if d.rawYAML {
		return "YAML"
	}
	c, ok := d.find()
	if !ok {
		return "not found"
	}
	lvl, _ := sveltos.ClusterHealth(c)
	mode := "Push"
	if c.PullMode {
		mode = "Pull"
	}
	parts := []string{lvl.String(), mode}
	if c.Version != "" {
		parts = append(parts, flat(c.Version))
	}
	return strings.Join(parts, " · ")
}

func (d *clusterDetail) Typing() bool { return d.pager.Typing() }

func (d *clusterDetail) Keys() []key.Binding {
	if d.pager.Typing() {
		return []key.Binding{
			key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "search")),
			keyCancel,
		}
	}
	keys := []key.Binding{keyClusterSummary, keyClusterScope}
	if c, ok := d.find(); ok && c.Kind == "SveltosCluster" && !d.e.readOnly {
		keys = append(keys, keyClusterPause)
	}
	keys = append(keys, keyClusterYAML, keyClusterCopy, keyPagerSearch, keyPagerSec)
	return keys
}

func (d *clusterDetail) Help() []key.Binding {
	return []key.Binding{
		keyClusterSummary,
		keyClusterScope,
		keyClusterPause,
		keyClusterYAML,
		keyClusterCopy,
		keyPagerSearch,
		keyPagerNext,
		keyPagerSec,
	}
}

func (d *clusterDetail) Update(msg tea.Msg) tea.Cmd {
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
		c, ok := d.find()
		if !ok || strings.TrimSpace(c.RawYAML) == "" {
			return info("No YAML available for this cluster")
		}
		return yankText("cluster YAML", c.RawYAML)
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
	case "s":
		c, ok := d.find()
		if !ok {
			return info("Cluster not found in snapshot")
		}
		summaries := sveltos.SummariesForCluster(c, d.e.snap.Summaries)
		if len(summaries) == 0 {
			return info("No ClusterSummaries target " + flat(c.Short()))
		}
		target := summaries[0]
		for _, cs := range summaries {
			if lvl, _ := sveltos.SummaryHealth(cs); lvl == sveltos.HealthFailed {
				target = cs
				break
			}
		}
		return push(newSummaryDetail(d.e, target.Namespace, target.Name))
	case "S":
		c, ok := d.find()
		if !ok {
			return info("Cluster not found in snapshot")
		}
		return func() tea.Msg {
			return setClusterFiltMsg{key: c.Key(), label: c.Short()}
		}
	case "P":
		c, ok := d.find()
		if !ok {
			return info("Cluster not found in snapshot")
		}
		if c.Kind != "SveltosCluster" {
			return info("Pause/resume is only supported for SveltosCluster resources")
		}
		pause := !c.Paused
		verb := "Pause"
		doneVerb := "Paused"
		if !pause {
			verb = "Resume"
			doneVerb = "Resumed"
		}
		ns, name, short := c.Namespace, c.Name, flat(c.Short())
		client := d.e.client
		prompt := fmt.Sprintf("%s SveltosCluster %s?", verb, short)
		return requestConfirm(prompt, func(ctx context.Context) (string, error) {
			if err := client.TogglePause(ctx, "SveltosCluster", ns, name, pause); err != nil {
				return "", err
			}
			return fmt.Sprintf("%s SveltosCluster %s", doneVerb, short), nil
		})
	}

	cmd, handled := d.pager.handleKey(k, d.e.count)
	if handled {
		d.SetSize(d.width, d.height)
	}
	return cmd
}

func (d *clusterDetail) View() string {
	body := d.pager.View()
	if bar := d.pager.searchBar(d.width); bar != "" {
		return body + "\n" + bar
	}
	return body
}

func (d *clusterDetail) rebuild() {
	w := max(d.width, 60)
	pg := newPage()

	c, ok := d.find()
	if !ok {
		pg.add(warnStyle.Render("Cluster not found in current snapshot."))
		pg.add(dimStyle.Render("Press R to refresh or q to go back."))
		d.pager.show(pg)
		return
	}

	if d.rawYAML {
		pg.add(badge("RAW YAML", cAccent) + " " + boldStyle.Render(flat(c.Kind+"/"+c.Short())) + "  " + dimStyle.Render("Y/esc to close · y to copy"))
		pg.blank()
		if strings.TrimSpace(c.RawYAML) == "" {
			pg.add(dimStyle.Render("(no raw YAML captured for this resource)"))
		} else {
			pg.add(colorizeYAML(c.RawYAML))
		}
		d.pager.show(pg)
		return
	}

	lvl, diags := sveltos.ClusterHealth(c)
	glyph, _ := healthGlyph(lvl)

	// Header card
	kindLabel := flat(c.Kind)
	if c.ClusterType == "Capi" || c.Kind == "Cluster" {
		kindLabel = "CAPI Cluster"
	}
	headerBadges := []string{
		badge(kindLabel, cAccent),
		boldStyle.Render(flat(c.Short())),
		badge(glyph+" "+lvl.String(), healthColor(lvl)),
	}
	if c.PullMode {
		headerBadges = append(headerBadges, badge("PULL MODE", cDone))
	} else {
		headerBadges = append(headerBadges, badge("PUSH MODE", cAccent))
	}
	if c.Paused {
		headerBadges = append(headerBadges, badge("PAUSED", cDone))
	}

	var cardLines []string
	cardLines = append(cardLines, strings.Join(headerBadges, " "))

	readyStr := okStyle.Render("True")
	if !c.Ready {
		readyStr = errStyle.Render("False")
	}
	connStr := dimStyle.Render("-")
	if c.ConnectionStatus != "" {
		switch strings.ToLower(c.ConnectionStatus) {
		case "healthy":
			connStr = okStyle.Render(flat(c.ConnectionStatus))
		case "down":
			connStr = errStyle.Bold(true).Render(flat(c.ConnectionStatus))
		default:
			connStr = warnStyle.Render(flat(c.ConnectionStatus))
		}
		if c.ConnectionFailures > 0 {
			connStr += " " + errStyle.Render(fmt.Sprintf("(%d failures)", c.ConnectionFailures))
		}
	}
	verStr := dimStyle.Render("-")
	if c.Version != "" {
		verStr = boldStyle.Render(flat(c.Version))
	}
	cardLines = append(cardLines,
		fmt.Sprintf("%s %s   %s %s   %s %s   %s %s",
			dimStyle.Render("Ready:"), readyStr,
			dimStyle.Render("Connection:"), connStr,
			dimStyle.Render("K8s:"), verStr,
			dimStyle.Render("Age:"), mutedStyle.Render(age(c.CreatedAt)),
		),
	)

	if c.PullMode {
		hb := warnStyle.Render("never reported")
		if !c.AgentLastReportTime.IsZero() {
			hb = okStyle.Render(ago(c.AgentLastReportTime)) + dimStyle.Render(" ("+age(c.AgentLastReportTime)+")")
		}
		cardLines = append(cardLines, dimStyle.Render("Agent Heartbeat: ")+hb)
	}

	var metaParts []string
	if c.Shard != "" {
		metaParts = append(metaParts, dimStyle.Render("Shard: ")+infoStyle.Render(flat(c.Shard)))
	}
	if c.WorkloadIdentity != "" {
		metaParts = append(metaParts, dimStyle.Render("WorkloadIdentity: ")+mutedStyle.Render(flat(c.WorkloadIdentity)))
	}
	if c.KubeconfigName != "" {
		metaParts = append(metaParts, dimStyle.Render("Kubeconfig: ")+mutedStyle.Render(flat(c.KubeconfigName)))
	}
	if c.TokenRenewal != "" {
		metaParts = append(metaParts, dimStyle.Render("TokenRenewal: ")+mutedStyle.Render(flat(c.TokenRenewal)))
	}
	if len(metaParts) > 0 {
		cardLines = append(cardLines, strings.Join(metaParts, "   "))
	}

	if c.ActiveWindowFrom != "" || c.ActiveWindowTo != "" || !c.NextPause.IsZero() || !c.NextUnpause.IsZero() {
		var winParts []string
		if c.ActiveWindowFrom != "" || c.ActiveWindowTo != "" {
			winParts = append(winParts, fmt.Sprintf("%s → %s",
				mutedStyle.Render(flat(c.ActiveWindowFrom)),
				mutedStyle.Render(flat(c.ActiveWindowTo)),
			))
		}
		if !c.NextPause.IsZero() {
			winParts = append(winParts, dimStyle.Render("nextPause: ")+mutedStyle.Render(clusterFormatTime(c.NextPause)))
		}
		if !c.NextUnpause.IsZero() {
			winParts = append(winParts, dimStyle.Render("nextUnpause: ")+mutedStyle.Render(clusterFormatTime(c.NextUnpause)))
		}
		cardLines = append(cardLines, dimStyle.Render("ActiveWindow: ")+strings.Join(winParts, "  ·  "))
	}

	cardStyle := boxStyle.BorderForeground(healthColor(lvl)).Width(max(w, 24))
	pg.add(cardStyle.Render(strings.Join(cardLines, "\n")))

	// Diagnostics & Failures Banner
	if banner := renderDiagnosticsBanner(diags, w); banner != "" {
		pg.blank()
		pg.add(banner)
	}

	// Matching Profiles & ClusterSummaries
	summaries := sveltos.SummariesForCluster(c, d.e.snap.Summaries)
	pg.section(fmt.Sprintf("Matching Profiles & ClusterSummaries (%d)", len(summaries)), w)
	if len(summaries) == 0 {
		pg.add(dimStyle.Render("  No ClusterSummaries currently target this cluster."))
	} else {
		sorted := slices.Clone(summaries)
		slices.SortFunc(sorted, func(a, b sveltos.ClusterSummary) int {
			ha, _ := sveltos.SummaryHealth(a)
			hb, _ := sveltos.SummaryHealth(b)
			pa, pb := clusterHealthPriority(ha), clusterHealthPriority(hb)
			if pa != pb {
				return pa - pb
			}
			return strings.Compare(a.OwnerKey(), b.OwnerKey())
		})
		for _, cs := range sorted {
			slvl, _ := sveltos.SummaryHealth(cs)
			sg, sst := healthGlyph(slvl)
			smLabel, smStyle := syncModeShort(cs.SyncMode)

			var featParts []string
			for _, fs := range cs.FeatureSummaries {
				fg, fst := featureGlyph(fs.Status)
				featParts = append(featParts, fst.Render(flat(fs.FeatureID)+":"+fg))
			}
			featStr := dimStyle.Render("no features")
			if len(featParts) > 0 {
				featStr = strings.Join(featParts, " ")
			}

			row := fmt.Sprintf("  %s %s  %s  %s  %s",
				sst.Render(sg),
				boldStyle.Render(flat(cs.OwnerKind+"/"+cs.OwnerName)),
				dimStyle.Render("("+flat(cs.Key())+")"),
				smStyle.Render(smLabel),
				featStr,
			)
			pg.add(row)

			if topErr := sveltos.SummaryTopError(cs); topErr != "" {
				errSt := warnStyle
				if slvl == sveltos.HealthFailed {
					errSt = errStyle
				}
				for _, wl := range wrapText(topErr, max(w-6, 20)) {
					pg.add("      " + errSt.Render(wl))
				}
			}
		}
		pg.blank()
		pg.add(dimStyle.Render("  Tip: press s to inspect first failing/first ClusterSummary · S to scope TUI to this cluster"))
	}

	// Deployed Addons & Resources
	cfg := sveltos.FindClusterConfig(c.ClusterType, c.Namespace, c.Name, d.e.snap.Configs)
	pg.section("Deployed Addons & Resources", w)
	if cfg == nil || len(cfg.Profiles) == 0 {
		pg.add(dimStyle.Render("  No ClusterConfiguration resources reported for this cluster."))
	} else {
		pKeys := make([]string, 0, len(cfg.Profiles))
		for k := range cfg.Profiles {
			pKeys = append(pKeys, k)
		}
		slices.Sort(pKeys)
		for _, pk := range pKeys {
			pg.add("  " + accentStyle.Render(flat(pk)))
			feats := cfg.Profiles[pk]
			for _, f := range feats {
				if len(f.Charts) > 0 {
					for _, ch := range f.Charts {
						rel := flat(ch.ReleaseName)
						if ch.Namespace != "" {
							rel = flat(ch.Namespace) + "/" + rel
						}
						ver := flat(ch.ChartVersion)
						if ch.AppVersion != "" && ch.AppVersion != ch.ChartVersion {
							ver += " (app " + flat(ch.AppVersion) + ")"
						}
						line := fmt.Sprintf("    %s %s  %s",
							okStyle.Render("⎈ Helm"),
							boldStyle.Render(rel),
							mutedStyle.Render(ver),
						)
						if ch.RepoURL != "" {
							line += "  " + dimStyle.Render(flat(ch.RepoURL))
						}
						if !ch.LastAppliedTime.IsZero() {
							line += "  " + dimStyle.Render("applied "+ago(ch.LastAppliedTime))
						}
						pg.add(line)
					}
				}
				if len(f.Resources) > 0 {
					for _, r := range f.Resources {
						gvk := formatResourceGVK(r.Group, r.Version, r.Kind)
						target := flat(r.Name)
						if r.Namespace != "" {
							target = flat(r.Namespace) + "/" + target
						}
						line := fmt.Sprintf("    %s %s  %s",
							infoStyle.Render("◆ "+flat(f.FeatureID)),
							mutedStyle.Render(gvk),
							boldStyle.Render(target),
						)
						if r.DeploymentType != "" {
							line += "  " + dimStyle.Render("["+flat(r.DeploymentType)+"]")
						}
						if !r.LastAppliedTime.IsZero() {
							line += "  " + dimStyle.Render("applied "+ago(r.LastAppliedTime))
						}
						pg.add(line)
					}
				}
			}
		}
	}

	// Health Checks
	pg.section("Health Checks", w)
	matchedHC := 0
	for _, hc := range d.e.snap.HealthChecks {
		for _, cc := range hc.ClusterConditions {
			if cc.Cluster.Namespace == c.Namespace && cc.Cluster.Name == c.Name &&
				(cc.Cluster.Kind == "" || strings.EqualFold(cc.Cluster.Kind, c.Kind)) {
				matchedHC++
				var statusBadge string
				if cc.Failing > 0 {
					statusBadge = errStyle.Bold(true).Render(fmt.Sprintf("✗ %d/%d failing", cc.Failing, cc.Total))
				} else {
					statusBadge = okStyle.Render(fmt.Sprintf("✓ %d/%d passing", cc.Total, cc.Total))
				}
				line := fmt.Sprintf("  %s  %s", boldStyle.Render(flat(hc.Name)), statusBadge)
				if len(hc.Notifications) > 0 {
					notifs := make([]string, len(hc.Notifications))
					for i, n := range hc.Notifications {
						notifs[i] = flat(n)
					}
					line += "  " + dimStyle.Render("notify: "+strings.Join(notifs, ", "))
				}
				pg.add(line)
				for _, m := range cc.Messages {
					for _, wl := range wrapText(m, max(w-6, 20)) {
						pg.add("      " + errStyle.Render(wl))
					}
				}
			}
		}
	}
	if matchedHC == 0 {
		pg.add(dimStyle.Render("  No ClusterHealthCheck conditions match this cluster."))
	}

	// Labels & Annotations
	pg.section("Labels & Annotations", w)
	renderSortedKVTable(&pg, "Labels", c.Labels, w)
	if len(c.Annotations) > 0 {
		pg.blank()
		renderSortedKVTable(&pg, "Annotations", c.Annotations, w)
	}

	d.pager.show(pg)
}

func clusterHealthPriority(h sveltos.HealthLevel) int {
	switch h {
	case sveltos.HealthFailed:
		return 0
	case sveltos.HealthWarning:
		return 1
	case sveltos.HealthProgressing:
		return 2
	case sveltos.HealthPaused:
		return 3
	case sveltos.HealthHealthy:
		return 4
	default:
		return 5
	}
}

func clusterFormatTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	now := time.Now()
	if t.After(now) {
		d := t.Sub(now)
		switch {
		case d < time.Minute:
			return fmt.Sprintf("in %ds (%s)", max(int(d.Seconds()), 1), t.Format("15:04"))
		case d < time.Hour:
			return fmt.Sprintf("in %dm (%s)", int(d.Minutes()), t.Format("15:04"))
		case d < 24*time.Hour:
			return fmt.Sprintf("in %dh (%s)", int(d.Hours()), t.Format("15:04"))
		default:
			return fmt.Sprintf("in %dd (%s)", int(d.Hours()/24), t.Format("Jan 2 15:04"))
		}
	}
	return ago(t)
}

func renderSortedKVTable(pg *page, heading string, m map[string]string, width int) {
	if len(m) == 0 {
		pg.add("  " + dimStyle.Render(heading+": (none)"))
		return
	}
	pg.add("  " + boldStyle.Render(fmt.Sprintf("%s (%d)", heading, len(m))))
	keys := make([]string, 0, len(m))
	maxKey := 0
	for k := range m {
		keys = append(keys, k)
		maxKey = max(maxKey, cells(flat(k)))
	}
	slices.Sort(keys)
	keyCol := min(maxKey, max(width/3, 20))
	for _, k := range keys {
		fk := flat(k)
		fv := flat(m[k])
		pg.add("    " + infoStyle.Render(pad(fk, keyCol)) + "  " + mutedStyle.Render(fv))
	}
}

func formatResourceGVK(group, version, kind string) string {
	gv := flat(version)
	if group != "" {
		if gv != "" {
			gv = flat(group) + "/" + gv
		} else {
			gv = flat(group)
		}
	}
	if gv == "" {
		return flat(kind)
	}
	return flat(kind) + " (" + gv + ")"
}
