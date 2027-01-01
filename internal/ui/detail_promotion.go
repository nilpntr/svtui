package ui

import (
	"context"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/nilpntr/svtui/internal/sveltos"
)

var (
	keyPromoDAG     = key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "promotion DAG"))
	keyPromoApprove = key.NewBinding(key.WithKeys("a"), key.WithHelp("a", "approve stage"))
	keyPromoYAML    = key.NewBinding(key.WithKeys("Y"), key.WithHelp("Y", "raw yaml"))
	keyPromoCopy    = key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "copy yaml"))
)

type promotionDetail struct {
	e       *env
	name    string
	pager   pager
	dag     *dagView
	showDAG bool
	rawYAML bool
	width   int
	height  int
}

var (
	_ screen   = (*promotionDetail)(nil)
	_ animator = (*promotionDetail)(nil)
	_ syncable = (*promotionDetail)(nil)
)

func newPromotionDetail(e *env, name string) screen {
	d := &promotionDetail{
		e:     e,
		name:  name,
		pager: newPager(e.isDark),
	}
	d.rebuild()
	return d
}

func (d *promotionDetail) find() (sveltos.ClusterPromotion, bool) {
	for _, cp := range d.e.snap.Promotions {
		if cp.Name == d.name {
			return cp, true
		}
	}
	return sveltos.ClusterPromotion{}, false
}

func (d *promotionDetail) pendingManualStage(cp sveltos.ClusterPromotion) (sveltos.PromotionStage, bool) {
	for _, st := range cp.Stages {
		if st.Name == cp.CurrentStageName && st.TriggerType == "manual" && !st.ManualApproved {
			return st, true
		}
	}
	if cp.CurrentStageName == "" {
		for _, st := range cp.Stages {
			if st.TriggerType == "manual" && !st.ManualApproved {
				return st, true
			}
		}
	}
	return sveltos.PromotionStage{}, false
}

func (d *promotionDetail) Init() tea.Cmd {
	d.rebuild()
	return nil
}

func (d *promotionDetail) onSnapshot() {
	d.rebuild()
	if d.showDAG {
		d.rebuildDAG()
	}
}

func (d *promotionDetail) animating() bool {
	return d.showDAG && d.dag != nil && d.dag.animating()
}

func (d *promotionDetail) SetSize(width, height int) {
	widthChanged := width != d.width
	d.width, d.height = width, height
	barH := 0
	if d.pager.searching || d.pager.query != "" {
		barH = 1
	}
	d.pager.SetWidth(max(width, 1))
	d.pager.SetHeight(max(height-barH, 1))
	if d.dag != nil {
		d.dag.setSize(max(width, 1), max(height, 1))
	}
	if widthChanged || len(d.pager.page.rows) == 0 {
		d.rebuild()
	}
}

func (d *promotionDetail) Title() string {
	return flat("ClusterPromotion " + d.name)
}

func (d *promotionDetail) Status() string {
	if d.showDAG {
		return "DAG"
	}
	if d.rawYAML {
		return "YAML"
	}
	cp, ok := d.find()
	if !ok {
		return "not found"
	}
	lvl, _ := sveltos.PromotionHealth(cp)
	parts := []string{lvl.String()}
	if cp.CurrentStageName != "" {
		parts = append(parts, "stage:"+flat(cp.CurrentStageName))
	}
	return strings.Join(parts, " · ")
}

func (d *promotionDetail) Typing() bool {
	return !d.showDAG && d.pager.Typing()
}

func (d *promotionDetail) Keys() []key.Binding {
	if d.showDAG && d.dag != nil {
		keys := []key.Binding{
			key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "details")),
		}
		if cp, ok := d.find(); ok && !d.e.readOnly {
			if _, waiting := d.pendingManualStage(cp); waiting {
				keys = append(keys, keyPromoApprove)
			}
		}
		return append(keys, d.dag.Keys()...)
	}
	if d.pager.Typing() {
		return []key.Binding{
			key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "search")),
			keyCancel,
		}
	}
	keys := []key.Binding{keyPromoDAG}
	if cp, ok := d.find(); ok && !d.e.readOnly {
		if _, waiting := d.pendingManualStage(cp); waiting {
			keys = append(keys, keyPromoApprove)
		}
	}
	keys = append(keys, keyPromoYAML, keyPromoCopy, keyPagerSearch, keyPagerSec)
	return keys
}

func (d *promotionDetail) Help() []key.Binding {
	base := []key.Binding{
		keyPromoDAG,
		keyPromoApprove,
		keyPromoYAML,
		keyPromoCopy,
		keyPagerSearch,
		keyPagerNext,
		keyPagerSec,
	}
	if d.showDAG && d.dag != nil {
		return append(base, d.dag.Help()...)
	}
	return base
}

func (d *promotionDetail) rebuildDAG() {
	cp, ok := d.find()
	if !ok {
		d.dag = nil
		return
	}
	nodes, edges := buildPromotionDAG(d.e, cp)
	title := "Promotion · " + flat(cp.Name)
	if d.dag == nil {
		d.dag = newDagView(title, nodes, edges)
	} else {
		d.dag.title = title
		d.dag.setData(nodes, edges)
	}
	if d.width > 0 && d.height > 0 {
		d.dag.setSize(max(d.width, 1), max(d.height, 1))
	}
}

func (d *promotionDetail) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case frameMsg:
		if d.showDAG && d.dag != nil {
			d.dag.tick()
		}
		return nil
	case tea.MouseClickMsg:
		if d.showDAG && d.dag != nil {
			m := msg.Mouse()
			if m.Button == tea.MouseLeft {
				d.dag.handleClick(m.X, m.Y)
			}
		}
		return nil
	case tea.KeyPressMsg:
		if d.showDAG && d.dag != nil {
			switch msg.String() {
			case "f", "esc":
				d.showDAG = false
				d.rebuild()
				return nil
			case "a":
				return d.requestApprove()
			case "Y":
				d.showDAG = false
				d.rawYAML = true
				d.pager.GotoTop()
				d.rebuild()
				return nil
			case "y":
				return d.copyYAML()
			default:
				cmd, _ := d.dag.handleKey(msg, d.e.count)
				return cmd
			}
		}

		if d.pager.Typing() {
			cmd, _ := d.pager.handleKey(msg, d.e.count)
			d.SetSize(d.width, d.height)
			return cmd
		}

		switch msg.String() {
		case "f":
			if _, ok := d.find(); !ok {
				return info("ClusterPromotion not found in snapshot")
			}
			d.rawYAML = false
			d.showDAG = true
			d.rebuildDAG()
			return nil
		case "a":
			return d.requestApprove()
		case "Y":
			d.rawYAML = !d.rawYAML
			d.pager.GotoTop()
			d.rebuild()
			return nil
		case "y":
			return d.copyYAML()
		case "esc":
			if d.pager.query != "" {
				cmd, _ := d.pager.handleKey(msg, d.e.count)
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

		cmd, handled := d.pager.handleKey(msg, d.e.count)
		if handled {
			d.SetSize(d.width, d.height)
		}
		return cmd
	}
	return nil
}

func (d *promotionDetail) copyYAML() tea.Cmd {
	cp, ok := d.find()
	if !ok || strings.TrimSpace(cp.RawYAML) == "" {
		return info("No YAML available for this ClusterPromotion")
	}
	return yankText("ClusterPromotion YAML", cp.RawYAML)
}

func (d *promotionDetail) requestApprove() tea.Cmd {
	cp, ok := d.find()
	if !ok {
		return info("ClusterPromotion not found in snapshot")
	}
	st, waiting := d.pendingManualStage(cp)
	if !waiting {
		return info("No active stage is awaiting manual approval")
	}
	cpName, stageName := cp.Name, st.Name
	client := d.e.client
	prompt := fmt.Sprintf("Approve manual stage %q on ClusterPromotion %s?", flat(stageName), flat(cpName))
	return requestConfirm(prompt, func(ctx context.Context) (string, error) {
		if err := client.ApprovePromotion(ctx, cpName, stageName); err != nil {
			return "", err
		}
		return fmt.Sprintf("Approved stage %q on ClusterPromotion %s", flat(stageName), flat(cpName)), nil
	})
}

func (d *promotionDetail) View() string {
	if d.showDAG && d.dag != nil {
		return d.dag.View()
	}
	body := d.pager.View()
	if bar := d.pager.searchBar(d.width); bar != "" {
		return body + "\n" + bar
	}
	return body
}

func (d *promotionDetail) rebuild() {
	w := max(d.width, 60)
	pg := newPage()

	cp, ok := d.find()
	if !ok {
		pg.add(warnStyle.Render("ClusterPromotion not found in current snapshot."))
		pg.add(dimStyle.Render("Press R to refresh or q to go back."))
		d.pager.show(pg)
		return
	}

	if d.rawYAML {
		pg.add(badge("RAW YAML", cAccent) + " " + boldStyle.Render(flat("ClusterPromotion/"+cp.Name)) + "  " + dimStyle.Render("Y/esc to close · y to copy"))
		pg.blank()
		if strings.TrimSpace(cp.RawYAML) == "" {
			pg.add(dimStyle.Render("(no raw YAML captured for this resource)"))
		} else {
			pg.add(colorizeYAML(cp.RawYAML))
		}
		d.pager.show(pg)
		return
	}

	lvl, diags := sveltos.PromotionHealth(cp)
	glyph, _ := healthGlyph(lvl)
	smLabel, smStyle := syncModeShort(cp.SyncMode)

	// Header card
	stageCur := dimStyle.Render("-")
	if cp.CurrentStageName != "" {
		stageCur = accentStyle.Render(flat(cp.CurrentStageName))
	}
	lastPromo := dimStyle.Render("never")
	if !cp.LastPromotionTime.IsZero() {
		lastPromo = mutedStyle.Render(ago(cp.LastPromotionTime))
	}
	syncStr := dimStyle.Render("-")
	if cp.SyncMode != "" {
		syncStr = smStyle.Render(smLabel) + dimStyle.Render(" ("+flat(string(cp.SyncMode))+")")
	}

	var cardLines []string
	head := badge("PROMOTION", cAccent) + " " + boldStyle.Render(flat(cp.Name)) + " " + badge(glyph+" "+lvl.String(), healthColor(lvl))
	if st, waiting := d.pendingManualStage(cp); waiting {
		head += " " + badge("APPROVAL NEEDED: "+flat(st.Name), cWarn)
	}
	cardLines = append(cardLines, head)
	cardLines = append(cardLines,
		fmt.Sprintf("%s %s   %s %s   %s %s",
			dimStyle.Render("Current Stage:"), stageCur,
			dimStyle.Render("SyncMode:"), syncStr,
			dimStyle.Render("Tier:"), boldStyle.Render(fmt.Sprintf("%d", cp.Tier)),
		),
	)
	cardLines = append(cardLines,
		fmt.Sprintf("%s %s   %s %s   %s %s",
			dimStyle.Render("Last Promotion:"), lastPromo,
			dimStyle.Render("Stages:"), boldStyle.Render(fmt.Sprintf("%d", len(cp.Stages))),
			dimStyle.Render("Age:"), mutedStyle.Render(age(cp.CreatedAt)),
		),
	)
	pg.add(boxStyle.BorderForeground(healthColor(lvl)).Width(max(w, 24)).Render(strings.Join(cardLines, "\n")))

	// Diagnostics & Failures Banner
	if banner := renderDiagnosticsBanner(diags, w); banner != "" {
		pg.blank()
		pg.add(banner)
	}

	// Stages Breakdown
	pg.section(fmt.Sprintf("Stages Breakdown (%d)", len(cp.Stages)), w)
	if len(cp.Stages) == 0 {
		pg.add(dimStyle.Render("  No promotion stages configured."))
	} else {
		for i, st := range cp.Stages {
			if i > 0 {
				pg.blank()
			}
			isCurrent := st.Name == cp.CurrentStageName
			hasFailed := st.Failed > 0 || st.FailureMessage != "" || len(st.FailedClusters) > 0
			manualGate := st.TriggerType == "manual" && !st.ManualApproved && isCurrent
			isCompleted := !hasFailed && !manualGate && !isCurrent &&
				(!st.LastSuccessfulApplied.IsZero() || (st.Matching > 0 && st.Provisioned == st.Matching && st.Pending == 0 && st.Provisioning == 0))

			var stBadges []string
			if isCurrent {
				stBadges = append(stBadges, badge("ACTIVE", cAccent))
			}
			switch {
			case hasFailed:
				stBadges = append(stBadges, badge("FAILED", cCrit))
			case manualGate:
				stBadges = append(stBadges, badge("MANUAL GATE", cWarn))
			case isCompleted:
				stBadges = append(stBadges, badge("COMPLETED", cOK))
			case !isCurrent:
				stBadges = append(stBadges, badge("PENDING", cInk3))
			}

			pg.add(fmt.Sprintf("  %s %s  %s",
				dimStyle.Render(fmt.Sprintf("%d.", i+1)),
				boldStyle.Render(flat(st.Name)),
				strings.Join(stBadges, " "),
			))

			sel := "(none)"
			if st.ClusterSelector != "" {
				sel = flat(st.ClusterSelector)
			}
			pg.add(fmt.Sprintf("     %s %s   %s %s",
				dimStyle.Render("Selector:"), infoStyle.Render(sel),
				dimStyle.Render("Trigger:"), promoTriggerDisplay(st, isCurrent),
			))

			// Rollout progress bar and cluster counts
			bar := progressBar(int(st.Provisioned), int(st.Failed), int(st.Matching), 16)
			failedCount := dimStyle.Render("0")
			if st.Failed > 0 {
				failedCount = errStyle.Bold(true).Render(fmt.Sprintf("%d", st.Failed))
			}
			provCount := dimStyle.Render("0")
			if st.Provisioning > 0 {
				provCount = warnStyle.Render(fmt.Sprintf("%d", st.Provisioning))
			}
			pendCount := dimStyle.Render("0")
			if st.Pending > 0 {
				pendCount = mutedStyle.Render(fmt.Sprintf("%d", st.Pending))
			}
			pg.add(fmt.Sprintf("     %s %s   %s %d  %s %s  %s %s  %s %s  %s %s",
				dimStyle.Render("Rollout:"), bar,
				dimStyle.Render("Matching:"), st.Matching,
				dimStyle.Render("Provisioned:"), okStyle.Render(fmt.Sprintf("%d", st.Provisioned)),
				dimStyle.Render("Provisioning:"), provCount,
				dimStyle.Render("Pending:"), pendCount,
				dimStyle.Render("Failed:"), failedCount,
			))

			var timeParts []string
			if !st.LastSuccessfulApplied.IsZero() {
				timeParts = append(timeParts, dimStyle.Render("applied ")+mutedStyle.Render(ago(st.LastSuccessfulApplied)))
			}
			if !st.LastUpdateReconciled.IsZero() {
				timeParts = append(timeParts, dimStyle.Render("reconciled ")+mutedStyle.Render(ago(st.LastUpdateReconciled)))
			}
			if !st.LastStatusCheck.IsZero() {
				timeParts = append(timeParts, dimStyle.Render("checked ")+mutedStyle.Render(ago(st.LastStatusCheck)))
			}
			if st.MaxFailedClusters != "" {
				timeParts = append(timeParts, dimStyle.Render("maxFailed ")+mutedStyle.Render(flat(st.MaxFailedClusters)))
			}
			if len(timeParts) > 0 {
				pg.add("     " + strings.Join(timeParts, "  ·  "))
			}

			if st.StatusDescription != "" {
				for _, wl := range wrapText(st.StatusDescription, max(w-7, 20)) {
					pg.add("     " + mutedStyle.Render(wl))
				}
			}
			if st.FailureMessage != "" {
				for _, wl := range wrapText("Error: "+st.FailureMessage, max(w-7, 20)) {
					pg.add("     " + errStyle.Render(wl))
				}
			}
			if len(st.FailedClusters) > 0 {
				pg.add("     " + errStyle.Bold(true).Render("Failed Clusters:"))
				for _, fc := range st.FailedClusters {
					line := "       ✗ " + boldStyle.Render(flat(fc.ClusterRef.Short()))
					if fc.FailureMessage != "" {
						line += " — " + errStyle.Render(flat(fc.FailureMessage))
					}
					pg.add(line)
				}
			}
			if len(st.ProvisioningClusters) > 0 {
				names := make([]string, len(st.ProvisioningClusters))
				for j, ref := range st.ProvisioningClusters {
					names[j] = flat(ref.Short())
				}
				pg.add("     " + warnStyle.Render("Provisioning: ") + mutedStyle.Render(strings.Join(names, ", ")))
			}
			if len(st.PendingClusters) > 0 {
				names := make([]string, len(st.PendingClusters))
				for j, ref := range st.PendingClusters {
					names[j] = flat(ref.Short())
				}
				pg.add("     " + dimStyle.Render("Pending: ") + mutedStyle.Render(strings.Join(names, ", ")))
			}
		}
		pg.blank()
		pg.add(dimStyle.Render("  Tip: press f for interactive Multi-Stage Promotion DAG · a to approve active manual gate"))
	}

	// ProfileSpec Summary
	pg.section("ProfileSpec Summary", w)
	if len(cp.HelmCharts) == 0 && len(cp.PolicyRefs) == 0 && len(cp.KustomizationRefs) == 0 {
		pg.add(dimStyle.Render("  No HelmCharts, PolicyRefs, or KustomizationRefs configured in ProfileSpec."))
	} else {
		if len(cp.HelmCharts) > 0 {
			pg.add("  " + boldStyle.Render(fmt.Sprintf("HelmCharts (%d)", len(cp.HelmCharts))))
			for _, hc := range cp.HelmCharts {
				rel := flat(hc.ReleaseName)
				if hc.ReleaseNamespace != "" {
					rel = flat(hc.ReleaseNamespace) + "/" + rel
				}
				action := flat(hc.Action)
				if action == "" {
					action = "Install"
				}
				line := fmt.Sprintf("    %s %s  %s  %s",
					okStyle.Render("⎈"),
					boldStyle.Render(flat(hc.ChartName)),
					mutedStyle.Render(flat(hc.ChartVersion)),
					dimStyle.Render("→ "+rel+" ["+action+"]"),
				)
				pg.add(line)
			}
		}
		if len(cp.PolicyRefs) > 0 {
			if len(cp.HelmCharts) > 0 {
				pg.blank()
			}
			pg.add("  " + boldStyle.Render(fmt.Sprintf("PolicyRefs (%d)", len(cp.PolicyRefs))))
			for _, pr := range cp.PolicyRefs {
				line := "    " + infoStyle.Render("◆") + " " + boldStyle.Render(flat(pr.Display()))
				var extras []string
				if pr.DeploymentType != "" {
					extras = append(extras, flat(pr.DeploymentType))
				}
				if pr.Tier > 0 {
					extras = append(extras, fmt.Sprintf("tier:%d", pr.Tier))
				}
				if pr.Optional {
					extras = append(extras, "optional")
				}
				if pr.Force {
					extras = append(extras, "force")
				}
				if len(extras) > 0 {
					line += "  " + dimStyle.Render("["+strings.Join(extras, ", ")+"]")
				}
				pg.add(line)
			}
		}
		if len(cp.KustomizationRefs) > 0 {
			if len(cp.HelmCharts) > 0 || len(cp.PolicyRefs) > 0 {
				pg.blank()
			}
			pg.add("  " + boldStyle.Render(fmt.Sprintf("KustomizationRefs (%d)", len(cp.KustomizationRefs))))
			for _, kr := range cp.KustomizationRefs {
				line := "    " + purpleStyle.Render("◈") + " " + boldStyle.Render(flat(kr.Display()))
				var extras []string
				if kr.TargetNamespace != "" {
					extras = append(extras, "ns:"+flat(kr.TargetNamespace))
				}
				if kr.DeploymentType != "" {
					extras = append(extras, flat(kr.DeploymentType))
				}
				if kr.Optional {
					extras = append(extras, "optional")
				}
				if len(extras) > 0 {
					line += "  " + dimStyle.Render("["+strings.Join(extras, ", ")+"]")
				}
				pg.add(line)
			}
		}
	}

	d.pager.show(pg)
}

func promoTriggerDisplay(st sveltos.PromotionStage, isCurrent bool) string {
	switch st.TriggerType {
	case "auto":
		var parts []string
		parts = append(parts, okStyle.Render("auto"))
		if st.Delay != "" {
			parts = append(parts, dimStyle.Render("delay="+flat(st.Delay)))
		}
		if st.PromotionWindow != "" {
			parts = append(parts, dimStyle.Render("window="+flat(st.PromotionWindow)))
		}
		return strings.Join(parts, " ")
	case "manual":
		if st.ManualApproved {
			return okStyle.Bold(true).Render("manual · Approved")
		}
		if isCurrent {
			return warnStyle.Bold(true).Render("manual · Awaiting approval (press a)")
		}
		return warnStyle.Render("manual · Awaiting approval")
	case "":
		return dimStyle.Render("final stage (no next trigger)")
	default:
		return mutedStyle.Render(flat(st.TriggerType))
	}
}
