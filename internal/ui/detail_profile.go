package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nilpntr/svtui/internal/sveltos"
)

type profileViewMode int

const (
	profModeOverview profileViewMode = iota
	profModeDAG
	profModeYAML
)

var (
	keyProfOverview = key.NewBinding(key.WithKeys("1"), key.WithHelp("1", "overview"))
	keyProfDAG      = key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "workflow DAG"))
	keyProfYAML     = key.NewBinding(key.WithKeys("Y"), key.WithHelp("Y", "YAML"))
	keyProfSummary  = key.NewBinding(key.WithKeys("s"), key.WithHelp("s", "summary"))
	keyProfRedeploy = key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "redeploy"))
	keyProfPause    = key.NewBinding(key.WithKeys("P"), key.WithHelp("P", "pause/resume"))
	keyProfYank     = key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "copy YAML"))
	keyProfKubectl  = key.NewBinding(key.WithKeys("K"), key.WithHelp("K", "copy kubectl"))
)

type profileDetail struct {
	env       *env
	kind      string
	namespace string
	name      string

	profile     sveltos.Profile
	found       bool
	everFound   bool
	rollup      sveltos.ProfileRollup
	summaries   []sveltos.ClusterSummary
	allProfiles map[string]sveltos.Profile

	mode          profileViewMode
	pager         pager
	dag           *dagView
	width, height int
	lastRenderW   int
}

func newProfileDetail(e *env, kind, namespace, name string) screen {
	if kind == "" {
		if namespace == "" {
			kind = "ClusterProfile"
		} else {
			kind = "Profile"
		}
	}
	if kind == "ClusterProfile" {
		namespace = ""
	}
	d := &profileDetail{
		env:       e,
		kind:      kind,
		namespace: namespace,
		name:      name,
		pager:     newPager(e.isDark),
	}
	d.onSnapshot()
	return d
}

func (d *profileDetail) Init() tea.Cmd { return nil }

func (d *profileDetail) SetSize(width, height int) {
	d.width, d.height = width, height
	d.syncLayout()
	if d.width > 0 && d.width != d.lastRenderW {
		d.rebuildPage()
	}
}

func (d *profileDetail) syncLayout() {
	bodyH := max(d.height-1, 1) // 1 line for mode bar
	if d.mode != profModeDAG && (d.pager.searching || d.pager.query != "") {
		bodyH = max(bodyH-1, 1)
	}
	d.pager.SetWidth(max(d.width, 1))
	d.pager.SetHeight(bodyH)
	if d.dag != nil {
		d.dag.setSize(max(d.width, 1), max(d.height-1, 1))
	}
}

func (d *profileDetail) onSnapshot() {
	wantKey := sveltos.ProfileKey(d.kind, d.namespace, d.name)
	all := make(map[string]sveltos.Profile, len(d.env.snap.Profiles))
	found := false
	var prof sveltos.Profile
	for _, p := range d.env.snap.Profiles {
		all[p.Key()] = p
		if p.Key() == wantKey {
			prof = p
			found = true
		}
	}
	d.allProfiles = all
	d.found = found
	if found {
		d.everFound = true
		d.profile = prof
		d.rollup = sveltos.RollupProfile(prof, d.env.snap.Summaries, all)
		d.summaries = profSortSummaries(sveltos.SummariesForProfile(prof, d.env.snap.Summaries))
	} else {
		d.rollup = sveltos.ProfileRollup{}
		d.summaries = nil
	}

	d.rebuildPage()
	if d.mode == profModeDAG {
		d.refreshDAG()
	}
}

func (d *profileDetail) refreshDAG() {
	if !d.found {
		d.dag = nil
		return
	}
	nodes, edges := buildProfileDAG(d.env, d.profile)
	if d.dag == nil {
		d.dag = newDagView(d.Title()+" · Workflow DAG", nodes, edges)
	} else {
		d.dag.setData(nodes, edges)
	}
	if d.width > 0 && d.height > 0 {
		d.dag.setSize(max(d.width, 1), max(d.height-1, 1))
	}
}

func (d *profileDetail) animating() bool {
	return d.mode == profModeDAG && d.dag != nil && d.dag.animating()
}

func (d *profileDetail) Typing() bool {
	return d.mode != profModeDAG && d.pager.Typing()
}

func (d *profileDetail) Title() string {
	if d.namespace != "" {
		return flat(d.kind) + "/" + flat(d.namespace) + "/" + flat(d.name)
	}
	return flat(d.kind) + "/" + flat(d.name)
}

func (d *profileDetail) Status() string {
	if !d.found {
		if d.everFound {
			return "Deleted"
		}
		return "Not Found"
	}
	parts := []string{
		fmt.Sprintf("%s %d/%d", d.rollup.Health.String(), d.rollup.Provisioned, d.rollup.Matching),
	}
	if d.profile.Paused || d.profile.ReconciliationSuspended {
		parts = append(parts, "PAUSED")
	}
	switch d.mode {
	case profModeDAG:
		parts = append(parts, "DAG")
	case profModeYAML:
		parts = append(parts, "YAML")
	}
	return strings.Join(parts, " · ")
}

func (d *profileDetail) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case frameMsg:
		if d.mode == profModeDAG && d.dag != nil {
			d.dag.tick()
		}
		return nil

	case tea.MouseClickMsg:
		if d.mode == profModeDAG && d.dag != nil {
			m := msg.Mouse()
			if m.Y >= 1 {
				d.dag.handleClick(m.X, m.Y-1)
			}
		}
		return nil

	case tea.KeyPressMsg:
		if d.mode != profModeDAG && d.pager.Typing() {
			cmd, _ := d.pager.handleKey(msg, d.env.count)
			d.syncLayout()
			return cmd
		}

		switch msg.String() {
		case "1":
			if d.mode != profModeOverview {
				d.mode = profModeOverview
				d.rebuildPage()
				d.pager.GotoTop()
				d.syncLayout()
			}
			return nil

		case "f":
			if d.mode == profModeDAG {
				d.mode = profModeOverview
				d.rebuildPage()
				d.syncLayout()
				return nil
			}
			if !d.found {
				return info("Profile no longer exists")
			}
			d.mode = profModeDAG
			d.refreshDAG()
			d.syncLayout()
			return nil

		case "esc":
			if d.mode == profModeDAG {
				d.mode = profModeOverview
				d.rebuildPage()
				d.syncLayout()
				return nil
			}

		case "Y":
			if d.mode == profModeYAML {
				d.mode = profModeOverview
			} else {
				d.mode = profModeYAML
			}
			d.rebuildPage()
			d.pager.GotoTop()
			d.syncLayout()
			return nil

		case "s":
			if !d.found || len(d.summaries) == 0 {
				return info("No ClusterSummaries found for this profile")
			}
			target := d.summaries[0]
			return push(newSummaryDetail(d.env, target.Namespace, target.Name))

		case "r":
			if !d.found {
				return info("Profile no longer exists")
			}
			p := d.profile
			client := d.env.client
			return requestConfirm(
				fmt.Sprintf("Force redeploy %s?", d.Title()),
				func(ctx context.Context) (string, error) {
					if err := client.Redeploy(ctx, p.Kind, p.Namespace, p.Name); err != nil {
						return "", err
					}
					return fmt.Sprintf("Triggered redeploy for %s", d.Title()), nil
				},
			)

		case "P":
			if !d.found {
				return info("Profile no longer exists")
			}
			p := d.profile
			nextPaused := !p.Paused
			verb := "Pause"
			past := "Paused"
			if !nextPaused {
				verb = "Resume"
				past = "Resumed"
			}
			client := d.env.client
			return requestConfirm(
				fmt.Sprintf("%s %s?", verb, d.Title()),
				func(ctx context.Context) (string, error) {
					if err := client.TogglePause(ctx, p.Kind, p.Namespace, p.Name, nextPaused); err != nil {
						return "", err
					}
					return fmt.Sprintf("%s %s", past, d.Title()), nil
				},
			)

		case "y":
			if !d.found {
				return info("Profile no longer exists")
			}
			if strings.TrimSpace(d.profile.RawYAML) == "" {
				return info("No raw YAML available")
			}
			return yankText(d.Title()+" YAML", d.profile.RawYAML)
		}

		if d.mode == profModeDAG {
			if d.dag != nil {
				cmd, _ := d.dag.handleKey(msg, d.env.count)
				return cmd
			}
			return nil
		}

		if msg.String() == "K" {
			return yankText("kubectl command", profKubectlCmd(d.kind, d.namespace, d.name))
		}

		cmd, handled := d.pager.handleKey(msg, d.env.count)
		if handled {
			d.syncLayout()
		}
		return cmd
	}
	return nil
}

func (d *profileDetail) View() string {
	w := max(d.width, 20)
	bar := d.modeBar(w)
	if d.mode == profModeDAG {
		if d.dag == nil {
			return bar + "\n" + dimStyle.Render("  No workflow DAG available for this profile.")
		}
		return bar + "\n" + d.dag.View()
	}
	out := bar + "\n" + d.pager.View()
	if sb := d.pager.searchBar(w); sb != "" {
		out += "\n" + sb
	}
	return out
}

func (d *profileDetail) modeBar(width int) string {
	tab := func(label string, active bool) string {
		if active {
			return badge(label, cAccent)
		}
		return on(barStyle, mutedStyle, " "+label+" ")
	}
	left := tab("1 Overview", d.mode == profModeOverview) + barStyle.Render(" ") +
		tab("f Workflow DAG", d.mode == profModeDAG) + barStyle.Render(" ") +
		tab("Y Raw YAML", d.mode == profModeYAML)

	var rightParts []string
	if d.found && len(d.summaries) > 0 {
		first := d.summaries[0]
		lvl, _ := sveltos.SummaryHealth(first)
		lbl := "s summary"
		if lvl == sveltos.HealthFailed {
			lbl = "s failing summary"
		}
		rightParts = append(rightParts, on(barStyle, infoStyle, lbl))
	}
	if d.found {
		if d.profile.Paused {
			rightParts = append(rightParts, on(barStyle, purpleStyle, "P resume"))
		} else {
			rightParts = append(rightParts, on(barStyle, mutedStyle, "P pause"))
		}
		rightParts = append(rightParts, on(barStyle, mutedStyle, "r redeploy"))
	}
	right := barStyle.Render(" ") + strings.Join(rightParts, barStyle.Render(" · "))
	if lipgloss.Width(left)+lipgloss.Width(right) > width {
		return fill(left, width)
	}
	return fill(left, width-lipgloss.Width(right)) + right
}

func (d *profileDetail) Keys() []key.Binding {
	if d.Typing() {
		return []key.Binding{
			key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "find")),
			keyCancel,
		}
	}
	if d.mode == profModeDAG {
		keys := []key.Binding{keyProfOverview, keyProfDAG, keyProfYAML}
		if d.dag != nil {
			keys = append(keys, d.dag.Keys()...)
		}
		return keys
	}
	keys := []key.Binding{keyProfDAG, keyProfYAML}
	if d.found && len(d.summaries) > 0 {
		keys = append(keys, keyProfSummary)
	}
	keys = append(keys, keyProfRedeploy, keyProfPause, keyPagerSearch)
	return keys
}

func (d *profileDetail) Help() []key.Binding {
	base := []key.Binding{
		keyProfOverview,
		keyProfDAG,
		keyProfYAML,
		keyProfSummary,
		keyProfRedeploy,
		keyProfPause,
		keyProfYank,
		keyProfKubectl,
		keyPagerSearch,
		keyPagerNext,
		keyPagerSec,
	}
	if d.mode == profModeDAG && d.dag != nil {
		base = append(base, d.dag.Help()...)
	}
	return base
}

func (d *profileDetail) rebuildPage() {
	w := d.width
	if w <= 0 {
		w = 100
	}
	d.lastRenderW = d.width

	pg := newPage()
	if !d.found {
		title := "Profile Not Found"
		msg := fmt.Sprintf("%s is not present in the current snapshot.", d.Title())
		if d.everFound {
			title = "Profile Deleted"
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

	if d.mode == profModeYAML {
		pg.section("Raw YAML · "+d.Title(), w)
		if strings.TrimSpace(d.profile.RawYAML) == "" {
			pg.add(dimStyle.Render("  (raw YAML unavailable)"))
		} else {
			pg.add(colorizeYAML(d.profile.RawYAML))
		}
		d.pager.show(pg)
		return
	}

	d.renderOverview(&pg, w)
	d.pager.show(pg)
}

func (d *profileDetail) renderOverview(pg *page, w int) {
	p := d.profile
	r := d.rollup

	// 1. Header Card
	pg.add(d.renderHeaderCard(p, r, w))

	// 2. Diagnostics & Failures Banner (pinned right at top whenever anything is wrong)
	if len(r.Diagnostics) > 0 {
		pg.blank()
		pg.add(renderDiagnosticsBanner(r.Diagnostics, w))
	}

	// 3. Dependencies & Transitions
	if len(p.DependsOn) > 0 || len(p.TransitionFrom) > 0 {
		pg.section("Dependencies & Transitions", w)
		if len(p.DependsOn) > 0 {
			pg.add("  " + boldStyle.Render("DependsOn:"))
			for _, dep := range p.DependsOn {
				pg.add("    " + d.renderDependencyLine(p.Kind, p.Namespace, dep, true))
			}
		}
		if len(p.TransitionFrom) > 0 {
			pg.add("  " + boldStyle.Render("TransitionFrom:"))
			for _, tr := range p.TransitionFrom {
				pg.add("    " + d.renderDependencyLine(p.Kind, p.Namespace, tr, false))
			}
		}
	}

	// 4. Helm Charts
	if len(p.HelmCharts) > 0 {
		pg.section(fmt.Sprintf("Helm Charts (%d)", len(p.HelmCharts)), w)
		for i, hc := range p.HelmCharts {
			action := flat(hc.Action)
			if action == "" {
				action = "Install"
			}
			actBadge := badge(action, cOK)
			if strings.EqualFold(action, "Uninstall") {
				actBadge = badge(action, cWarn)
			}
			rel := flat(hc.ReleaseName)
			if hc.ReleaseNamespace != "" {
				rel = flat(hc.ReleaseNamespace) + "/" + rel
			}
			chartDesc := boldStyle.Render(flat(hc.ChartName))
			if hc.ChartVersion != "" {
				chartDesc += " " + accentStyle.Render("@ "+flat(hc.ChartVersion))
			}
			pg.add(fmt.Sprintf("  %d. %s  %s  %s %s", i+1, actBadge, chartDesc, dimStyle.Render("release:"), mutedStyle.Render(rel)))

			var repoParts []string
			if hc.RepositoryName != "" {
				repoParts = append(repoParts, "repo="+flat(hc.RepositoryName))
			}
			if hc.RepositoryURL != "" {
				repoParts = append(repoParts, flat(hc.RepositoryURL))
			}
			if len(repoParts) > 0 {
				pg.add("     " + dimStyle.Render(strings.Join(repoParts, " · ")))
			}

			var flags []string
			if hc.Wait {
				flags = append(flags, okStyle.Render("wait"))
			}
			if hc.Atomic {
				flags = append(flags, accentStyle.Render("atomic"))
			}
			if hc.RunTests {
				flags = append(flags, infoStyle.Render("runTests"))
			}
			if hc.SkipCRDs {
				flags = append(flags, warnStyle.Render("skipCRDs"))
			}
			if hc.HasCredentials {
				flags = append(flags, purpleStyle.Render("credentials"))
			}
			if hc.HasValues {
				flags = append(flags, mutedStyle.Render("inline-values"))
			}
			if len(flags) > 0 {
				pg.add("     " + dimStyle.Render("options: ") + strings.Join(flags, dimStyle.Render(" · ")))
			}
			if len(hc.ValuesFrom) > 0 {
				pg.add("     " + dimStyle.Render("valuesFrom: ") + profFormatValueFroms(hc.ValuesFrom))
			}
		}
	}

	// 5. PolicyRefs
	if len(p.PolicyRefs) > 0 {
		pg.section(fmt.Sprintf("PolicyRefs (%d)", len(p.PolicyRefs)), w)
		for i, pr := range p.PolicyRefs {
			ref := flat(pr.Display())
			var meta []string
			if pr.DeploymentType != "" {
				meta = append(meta, "deploy="+flat(pr.DeploymentType))
			}
			if pr.Tier != 0 {
				meta = append(meta, fmt.Sprintf("tier=%d", pr.Tier))
			}
			if pr.Force {
				meta = append(meta, warnStyle.Render("force"))
			}
			if pr.Optional {
				meta = append(meta, dimStyle.Render("optional"))
			}
			line := fmt.Sprintf("  %d. %s", i+1, boldStyle.Render(ref))
			if len(meta) > 0 {
				line += "  " + dimStyle.Render("[") + strings.Join(meta, dimStyle.Render(", ")) + dimStyle.Render("]")
			}
			pg.add(line)
		}
	}

	// 6. KustomizationRefs
	if len(p.KustomizationRefs) > 0 {
		pg.section(fmt.Sprintf("KustomizationRefs (%d)", len(p.KustomizationRefs)), w)
		for i, kr := range p.KustomizationRefs {
			ref := flat(kr.Display())
			var meta []string
			if kr.TargetNamespace != "" {
				meta = append(meta, "targetNS="+flat(kr.TargetNamespace))
			}
			if kr.DeploymentType != "" {
				meta = append(meta, "deploy="+flat(kr.DeploymentType))
			}
			if kr.Tier != 0 {
				meta = append(meta, fmt.Sprintf("tier=%d", kr.Tier))
			}
			if kr.Optional {
				meta = append(meta, dimStyle.Render("optional"))
			}
			line := fmt.Sprintf("  %d. %s", i+1, boldStyle.Render(ref))
			if len(meta) > 0 {
				line += "  " + dimStyle.Render("[") + strings.Join(meta, dimStyle.Render(", ")) + dimStyle.Render("]")
			}
			pg.add(line)
			if len(kr.Components) > 0 {
				comps := make([]string, len(kr.Components))
				for idx, c := range kr.Components {
					comps[idx] = flat(c)
				}
				pg.add("     " + dimStyle.Render("components: ") + mutedStyle.Render(strings.Join(comps, ", ")))
			}
			if len(kr.ValuesFrom) > 0 {
				pg.add("     " + dimStyle.Render("valuesFrom: ") + profFormatValueFroms(kr.ValuesFrom))
			}
		}
	}

	// 7. TemplateResourceRefs, Patches & Health Checks
	hasChecksOrTemplates := len(p.TemplateResourceRefs) > 0 ||
		p.PatchesCount > 0 || len(p.PatchesFrom) > 0 ||
		len(p.PreDeployChecks) > 0 || len(p.ValidateHealths) > 0 ||
		len(p.PreDeleteChecks) > 0 || len(p.PostDeleteChecks) > 0 ||
		p.HealthMonitoring != nil || p.DriftExclusionsCount > 0

	if hasChecksOrTemplates {
		pg.section("Templates, Patches & Health Checks", w)
		if len(p.TemplateResourceRefs) > 0 {
			pg.add("  " + boldStyle.Render("TemplateResourceRefs:"))
			for _, tr := range p.TemplateResourceRefs {
				var tags []string
				if tr.Optional {
					tags = append(tags, "optional")
				}
				if tr.IgnoreStatusChanges {
					tags = append(tags, "ignoreStatusChanges")
				}
				if len(tr.WatchFields) > 0 {
					wf := make([]string, len(tr.WatchFields))
					for i, f := range tr.WatchFields {
						wf[i] = flat(f)
					}
					tags = append(tags, "watchFields="+strings.Join(wf, ","))
				}
				extra := ""
				if len(tags) > 0 {
					extra = " " + dimStyle.Render("("+strings.Join(tags, "; ")+")")
				}
				pg.add(fmt.Sprintf("    %s %s %s%s",
					accentStyle.Render(flat(tr.Identifier)),
					dimStyle.Render("→"),
					mutedStyle.Render(flat(tr.Resource.Key())),
					extra,
				))
			}
		}
		if p.PatchesCount > 0 || len(p.PatchesFrom) > 0 {
			var parts []string
			if p.PatchesCount > 0 {
				parts = append(parts, countWord(p.PatchesCount, "inline patch"))
			}
			if len(p.PatchesFrom) > 0 {
				parts = append(parts, "from: "+profFormatValueFroms(p.PatchesFrom))
			}
			pg.add("  " + boldStyle.Render("Patches: ") + mutedStyle.Render(strings.Join(parts, " · ")))
		}
		profAddHealthChecks(pg, "PreDeployChecks", p.PreDeployChecks)
		profAddHealthChecks(pg, "ValidateHealths", p.ValidateHealths)
		profAddHealthChecks(pg, "PreDeleteChecks", p.PreDeleteChecks)
		profAddHealthChecks(pg, "PostDeleteChecks", p.PostDeleteChecks)
		if p.HealthMonitoring != nil {
			hm := p.HealthMonitoring
			state := dimStyle.Render("disabled")
			if hm.Enabled {
				state = okStyle.Render("enabled")
			}
			var parts []string
			parts = append(parts, state)
			if hm.DefaultChecks {
				parts = append(parts, mutedStyle.Render("defaultChecks"))
			}
			if len(hm.HealthChecks) > 0 {
				hcs := make([]string, len(hm.HealthChecks))
				for i, h := range hm.HealthChecks {
					hcs[i] = flat(h)
				}
				parts = append(parts, accentStyle.Render(strings.Join(hcs, ", ")))
			}
			pg.add("  " + boldStyle.Render("HealthMonitoring: ") + strings.Join(parts, dimStyle.Render(" · ")))
		}
		if p.DriftExclusionsCount > 0 {
			pg.add("  " + boldStyle.Render("DriftExclusions: ") + mutedStyle.Render(countWord(p.DriftExclusionsCount, "rule")))
		}
	}

	// 8. Matching Clusters & ClusterSummaries
	pg.section(fmt.Sprintf("Matching Clusters & ClusterSummaries (%d clusters · %d summaries)", len(p.MatchingClusters), len(d.summaries)), w)
	d.renderClusterSummariesSection(pg, p, w)
}

func (d *profileDetail) renderHeaderCard(p sveltos.Profile, r sveltos.ProfileRollup, w int) string {
	innerW := max(w-6, 30)
	kindColor := cAccent
	if p.Kind == "Profile" {
		kindColor = cDone
	}
	hg, hStyle := healthGlyph(r.Health)
	smText, smStyle := syncModeShort(p.SyncMode)

	topLeft := badge(flat(p.Kind), kindColor) + " " + boldStyle.Render(d.Title())
	topRight := hStyle.Bold(true).Render(hg+" "+r.Health.String()) + "  " +
		smStyle.Render(smText) + "  " +
		dimStyle.Render(fmt.Sprintf("tier:%d", p.Tier)) + "  " +
		dimStyle.Render("age:"+age(p.CreatedAt))

	lines := []string{spread(topLeft, topRight, innerW)}

	// Rollout progress bar + breakdown counts
	var counts []string
	counts = append(counts, okStyle.Render(fmt.Sprintf("Provisioned:%d", r.Provisioned)))
	if r.Provisioning > 0 {
		counts = append(counts, warnStyle.Render(fmt.Sprintf("Provisioning:%d", r.Provisioning)))
	}
	if r.Failed > 0 {
		counts = append(counts, errStyle.Bold(true).Render(fmt.Sprintf("Failed:%d", r.Failed)))
	}
	if r.Blocked > 0 {
		counts = append(counts, purpleStyle.Render(fmt.Sprintf("Blocked:%d", r.Blocked)))
	}
	if r.Drifted > 0 {
		counts = append(counts, warnStyle.Render(fmt.Sprintf("Drifted:%d", r.Drifted)))
	}
	if r.Pending > 0 {
		counts = append(counts, warnStyle.Render(fmt.Sprintf("Pending:%d", r.Pending)))
	}
	if r.Conflicts > 0 {
		counts = append(counts, errStyle.Render(fmt.Sprintf("Conflicts:%d", r.Conflicts)))
	}
	if r.OutdatedHelm > 0 {
		counts = append(counts, infoStyle.Render(fmt.Sprintf("Updates:%d", r.OutdatedHelm)))
	}
	if r.Paused > 0 {
		counts = append(counts, purpleStyle.Render(fmt.Sprintf("Paused:%d", r.Paused)))
	}
	lines = append(lines, dimStyle.Render("Rollout:  ")+progressBar(r.Provisioned, r.Failed, r.Matching, 14)+"  "+strings.Join(counts, dimStyle.Render(" · ")))

	// Selector / ClusterRefs / SetRefs
	if p.ClusterSelector != "" {
		lines = append(lines, dimStyle.Render("Selector: ")+mutedStyle.Render(flat(p.ClusterSelector)))
	}
	if len(p.ClusterRefs) > 0 {
		refs := make([]string, len(p.ClusterRefs))
		for i, cr := range p.ClusterRefs {
			refs[i] = flat(cr.Key())
		}
		lines = append(lines, dimStyle.Render("Refs:     ")+mutedStyle.Render(strings.Join(refs, ", ")))
	}
	if len(p.SetRefs) > 0 {
		sets := make([]string, len(p.SetRefs))
		for i, sr := range p.SetRefs {
			sets[i] = flat(sr)
		}
		lines = append(lines, dimStyle.Render("SetRefs:  ")+mutedStyle.Render(strings.Join(sets, ", ")))
	}

	// Policy / Rollout tuning flags
	var opts []string
	if p.SyncMode != "" {
		opts = append(opts, "syncMode="+flat(string(p.SyncMode)))
	}
	if p.MaxUpdate != "" {
		opts = append(opts, "maxUpdate="+flat(p.MaxUpdate))
	}
	if p.StopMatchingBehavior != "" {
		opts = append(opts, "stopMatching="+flat(p.StopMatchingBehavior))
	}
	if p.Reloader {
		opts = append(opts, "reloader=true")
	}
	if p.ContinueOnConflict {
		opts = append(opts, "continueOnConflict=true")
	}
	if p.ContinueOnError {
		opts = append(opts, "continueOnError=true")
	}
	if p.MaxConsecutiveFailures != nil {
		opts = append(opts, fmt.Sprintf("maxConsecutiveFailures=%d", *p.MaxConsecutiveFailures))
	}
	if len(opts) > 0 {
		lines = append(lines, dimStyle.Render("Policy:   ")+mutedStyle.Render(strings.Join(opts, " · ")))
	}

	// Paused / Suspended notice
	if p.Paused || p.ReconciliationSuspended {
		reason := flat(p.SuspensionReason)
		if reason == "" {
			reason = "Reconciliation paused"
		}
		lines = append(lines, badge("PAUSED", cDone)+" "+purpleStyle.Render(reason))
	}

	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], innerW, "…")
	}
	return boxStyle.BorderForeground(healthColor(r.Health)).Width(max(w, 24)).Render(strings.Join(lines, "\n"))
}

func (d *profileDetail) renderDependencyLine(kind, ns, depName string, required bool) string {
	depKey := sveltos.ProfileKey(kind, ns, depName)
	target, ok := d.allProfiles[depKey]
	if !ok {
		if required {
			return errStyle.Bold(true).Render("✗ ") + boldStyle.Render(flat(depName)) + "  " + errStyle.Render("NOT FOUND in cluster")
		}
		return dimStyle.Render("○ ") + mutedStyle.Render(flat(depName)) + "  " + dimStyle.Render("(not present)")
	}
	depRollup := sveltos.RollupProfile(target, d.env.snap.Summaries, d.allProfiles)
	g, st := healthGlyph(depRollup.Health)
	line := fmt.Sprintf("%s %s  %s  %s",
		st.Bold(true).Render(g),
		boldStyle.Render(flat(target.Key())),
		st.Render(depRollup.Health.String()),
		dimStyle.Render(fmt.Sprintf("%d/%d clusters", depRollup.Provisioned, depRollup.Matching)),
	)
	if depRollup.TopError != "" {
		line += "  " + errStyle.Render(flat(depRollup.TopError))
	}
	return line
}

func (d *profileDetail) renderClusterSummariesSection(pg *page, p sveltos.Profile, w int) {
	if len(p.MatchingClusters) == 0 && len(d.summaries) == 0 {
		pg.add("  " + dimStyle.Render("No matching clusters or ClusterSummaries."))
		return
	}

	updatedSet := map[string]bool{}
	for _, ref := range p.UpdatedClusters {
		updatedSet[ref.Short()] = true
	}
	updatingSet := map[string]bool{}
	for _, ref := range p.UpdatingClusters {
		updatingSet[ref.Short()] = true
	}
	failedMap := map[string]sveltos.FailedCluster{}
	for _, fc := range p.FailedClusters {
		failedMap[fc.ClusterRef.Short()] = fc
	}

	// Render summaries first (sorted with failing summaries at the top), then any matching clusters without summaries.
	seenCluster := map[string]bool{}
	for _, cs := range d.summaries {
		short := cs.ClusterNamespace + "/" + cs.ClusterName
		seenCluster[short] = true
		lvl, _ := sveltos.SummaryHealth(cs)
		g, st := healthGlyph(lvl)

		rolloutState := profRolloutState(short, lvl, updatedSet, updatingSet, failedMap)
		feats := profFeatureMatrix(cs)
		row := fmt.Sprintf("  %s %s  %s  %s  %s",
			st.Bold(true).Render(g),
			pad(boldStyle.Render(flat(short)), 24),
			pad(rolloutState, 14),
			pad(feats, 18),
			dimStyle.Render(flat(cs.Name)),
		)
		pg.add(row)
		if topErr := sveltos.SummaryTopError(cs); topErr != "" {
			for _, wl := range wrapText(topErr, max(w-8, 24)) {
				pg.add("      " + errStyle.Render(wl))
			}
		} else if fc, ok := failedMap[short]; ok && fc.FailureMessage != "" {
			msg := fc.FailureMessage
			if !fc.LastFailureTime.IsZero() {
				msg += " (" + ago(fc.LastFailureTime) + ")"
			}
			for _, wl := range wrapText(msg, max(w-8, 24)) {
				pg.add("      " + errStyle.Render(wl))
			}
		}
	}

	for _, ref := range p.MatchingClusters {
		short := ref.Short()
		if seenCluster[short] {
			continue
		}
		lvl := sveltos.HealthUnknown
		if _, bad := failedMap[short]; bad {
			lvl = sveltos.HealthFailed
		} else if updatingSet[short] {
			lvl = sveltos.HealthProgressing
		} else if updatedSet[short] {
			lvl = sveltos.HealthHealthy
		}
		g, st := healthGlyph(lvl)
		rolloutState := profRolloutState(short, lvl, updatedSet, updatingSet, failedMap)
		pg.add(fmt.Sprintf("  %s %s  %s  %s",
			st.Bold(true).Render(g),
			pad(boldStyle.Render(flat(short)), 24),
			pad(rolloutState, 14),
			dimStyle.Render("(no ClusterSummary yet)"),
		))
		if fc, ok := failedMap[short]; ok && fc.FailureMessage != "" {
			msg := fc.FailureMessage
			if !fc.LastFailureTime.IsZero() {
				msg += " (" + ago(fc.LastFailureTime) + ")"
			}
			for _, wl := range wrapText(msg, max(w-8, 24)) {
				pg.add("      " + errStyle.Render(wl))
			}
		}
	}

	pg.blank()
	pg.add("  " + dimStyle.Render("Tip: press ") + accentStyle.Render("s") +
		dimStyle.Render(" to open the top ClusterSummary, or ") + accentStyle.Render("f") +
		dimStyle.Render(" to open the interactive Workflow DAG (enter drills into any profile, summary, or cluster)."))
}

func profRolloutState(clusterShort string, lvl sveltos.HealthLevel, updated, updating map[string]bool, failed map[string]sveltos.FailedCluster) string {
	switch {
	case failed[clusterShort].FailureMessage != "" || lvl == sveltos.HealthFailed:
		return errStyle.Bold(true).Render("Failed")
	case updating[clusterShort] || lvl == sveltos.HealthProgressing:
		return warnStyle.Render("Updating")
	case lvl == sveltos.HealthPaused:
		return purpleStyle.Render("Paused")
	case lvl == sveltos.HealthWarning:
		return warnStyle.Render("Warning")
	case updated[clusterShort] || lvl == sveltos.HealthHealthy:
		return okStyle.Render("Updated")
	default:
		return dimStyle.Render("Waiting")
	}
}

func profFeatureMatrix(cs sveltos.ClusterSummary) string {
	byID := map[string]sveltos.FeatureStatus{}
	for _, fs := range cs.FeatureSummaries {
		byID[fs.FeatureID] = fs.Status
	}
	cell := func(prefix, id string) string {
		st, ok := byID[id]
		if !ok {
			return dimStyle.Render(prefix + ":─")
		}
		g, style := featureGlyph(st)
		return dimStyle.Render(prefix+":") + style.Render(g)
	}
	return cell("H", "Helm") + " " + cell("R", "Resources") + " " + cell("K", "Kustomize")
}

func profFormatValueFroms(list []sveltos.ValueFrom) string {
	parts := make([]string, len(list))
	for i, vf := range list {
		ref := flat(vf.Kind) + "/"
		if vf.Namespace != "" {
			ref += flat(vf.Namespace) + "/"
		}
		ref += flat(vf.Name)
		if vf.Optional {
			ref += " (optional)"
		}
		parts[i] = ref
	}
	return mutedStyle.Render(strings.Join(parts, ", "))
}

func profAddHealthChecks(pg *page, label string, checks []sveltos.ValidateHealth) {
	if len(checks) == 0 {
		return
	}
	pg.add("  " + boldStyle.Render(label+":"))
	for _, ch := range checks {
		var evals []string
		if ch.HasLua {
			evals = append(evals, "Lua")
		}
		if ch.HasCEL {
			evals = append(evals, "CEL")
		}
		if ch.HasJob {
			evals = append(evals, "Job")
		}
		if ch.HasMetric {
			evals = append(evals, "Metric")
		}
		target := flat(ch.Kind)
		if ch.Namespace != "" {
			target = flat(ch.Namespace) + "/" + target
		}
		meta := ""
		if ch.FeatureID != "" {
			meta += " [" + flat(ch.FeatureID) + "]"
		}
		if len(evals) > 0 {
			meta += " (" + strings.Join(evals, "+") + ")"
		}
		pg.add(fmt.Sprintf("    • %s %s%s",
			boldStyle.Render(flat(ch.Name)),
			mutedStyle.Render(target),
			dimStyle.Render(meta),
		))
	}
}

func profSortSummaries(in []sveltos.ClusterSummary) []sveltos.ClusterSummary {
	out := slices.Clone(in)
	rank := func(h sveltos.HealthLevel) int {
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
	slices.SortFunc(out, func(a, b sveltos.ClusterSummary) int {
		ha, _ := sveltos.SummaryHealth(a)
		hb, _ := sveltos.SummaryHealth(b)
		if ra, rb := rank(ha), rank(hb); ra != rb {
			return ra - rb
		}
		return strings.Compare(a.Key(), b.Key())
	})
	return out
}

func profKubectlCmd(kind, namespace, name string) string {
	res := strings.ToLower(flat(kind))
	if res == "" {
		res = "clusterprofile"
	}
	if namespace != "" && res != "clusterprofile" {
		return fmt.Sprintf("kubectl describe %s -n %s %s", res, flat(namespace), flat(name))
	}
	return fmt.Sprintf("kubectl describe %s %s", res, flat(name))
}
