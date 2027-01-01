package ui

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nilpntr/svtui/internal/sveltos"
)

var (
	keyEnter    = key.NewBinding(key.WithKeys("enter", "l", "right"), key.WithHelp("enter", "inspect"))
	keyYank     = key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "copy kubectl"))
	keyRedeploy = key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "redeploy"))
	keyPause    = key.NewBinding(key.WithKeys("P"), key.WithHelp("P", "pause/resume"))
	keyHalfDown = key.NewBinding(key.WithKeys("ctrl+d"))
	keyHalfUp   = key.NewBinding(key.WithKeys("ctrl+u"))
	keyHigh     = key.NewBinding(key.WithKeys("H"), key.WithHelp("H/M/L", "top/mid/bot row"))
	keyMiddle   = key.NewBinding(key.WithKeys("M"))
	keyLow      = key.NewBinding(key.WithKeys("L"))
	keyMatch    = key.NewBinding(key.WithKeys("n"), key.WithHelp("n", "next match"))
	keyMatchUp  = key.NewBinding(key.WithKeys("N"))
)

type listKind int

const (
	listProfiles listKind = iota
	listSummaries
	listClusters
	listPromotions
	listReports
)

// sveltosEntry is one row inside listScreen.
type sveltosEntry interface {
	list.Item
	key() string
	health() sveltos.HealthLevel
	row(width int, current bool) string
	open(e *env) screen
	previewTitle() string
	preview(e *env, width int) page
	yankCmd() (label, cmd string)
	redeployAction(e *env) (prompt string, run func(ctx context.Context) (string, error), ok bool)
	pauseAction(e *env) (prompt string, run func(ctx context.Context) (string, error), ok bool)
}

func healthRank(h sveltos.HealthLevel) int {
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

func rowBG(current bool) lipgloss.Style {
	if current {
		return cursorRowStyle
	}
	return lipgloss.NewStyle()
}

func cursorMark(current bool, bg lipgloss.Style) string {
	if current {
		return on(bg, accentStyle, "▌ ")
	}
	return bg.Render("  ")
}

const (
	minListTitle = 22
	listSep      = 2
)

func fitCols(width int, leftW int, cols []string, colW []int) []string {
	w := leftW + minListTitle
	for _, cw := range colW {
		w += listSep + cw
	}
	n := len(cols)
	for n > 0 && w > width {
		w -= listSep + colW[n-1]
		n--
	}
	return cols[:n]
}

func renderRowLine(width int, left, mainText string, mainStyle lipgloss.Style, suffix string, cols []string, bg lipgloss.Style) string {
	leftW := cells(left)
	colW := make([]int, len(cols))
	for i, c := range cols {
		colW[i] = cells(c)
	}
	kept := fitCols(width, leftW, cols, colW)
	var right string
	rightW := 0
	sepStr := bg.Render(strings.Repeat(" ", listSep))
	for i, c := range kept {
		right = sepStr + c + right
		rightW += listSep + colW[i]
	}
	avail := max(width-leftW-rightW, 0)
	mid := on(bg, mainStyle, ansi.Truncate(mainText, avail, "…"))
	midW := cells(mid)
	if suffix != "" {
		rem := avail - midW
		if rem > 4 {
			s := ansi.Truncate(suffix, rem-2, "…")
			mid += bg.Render("  ") + s
			midW += 2 + cells(s)
		}
	}
	gap := max(width-leftW-midW-rightW, 0)
	return left + mid + bg.Render(strings.Repeat(" ", gap)) + right
}

// --- Profile Item ---

type profileItem struct {
	profile sveltos.Profile
	rollup  sveltos.ProfileRollup
}

func (i profileItem) key() string                 { return i.profile.Key() }
func (i profileItem) health() sveltos.HealthLevel { return i.rollup.Health }
func (i profileItem) open(e *env) screen {
	return newProfileDetail(e, i.profile.Kind, i.profile.Namespace, i.profile.Name)
}
func (i profileItem) previewTitle() string { return flat(i.profile.Kind) + "/" + flat(i.displayName()) }
func (i profileItem) preview(e *env, w int) page {
	return renderProfilePreview(e, i.profile, i.rollup, w)
}

func (i profileItem) displayName() string {
	if i.profile.Namespace != "" {
		return i.profile.Namespace + "/" + i.profile.Name
	}
	return i.profile.Name
}

func (i profileItem) FilterValue() string {
	return strings.Join([]string{
		flat(i.profile.Kind),
		flat(i.displayName()),
		flat(string(i.profile.SyncMode)),
		flat(i.profile.ClusterSelector),
		flat(i.rollup.TopError),
	}, " ")
}

func (i profileItem) row(width int, current bool) string {
	p, r, bg := i.profile, i.rollup, rowBG(current)
	g, gStyle := healthGlyph(r.Health)
	kindTag := softBadge(bg, current, "CP", 2, cAccent, cTintAccent)
	if !p.IsClusterScoped() {
		kindTag = softBadge(bg, current, "P", 2, cDone, cTintDone)
	}
	left := cursorMark(current, bg) + on(bg, gStyle, pad(g, 2)) + kindTag + bg.Render(" ")

	var suffix string
	if r.TopError != "" {
		errSt := errStyle
		if r.Health != sveltos.HealthFailed {
			errSt = warnStyle
		}
		errTxt := flat(r.TopError)
		if r.Drifted > 0 && !strings.Contains(strings.ToLower(errTxt), "drift") {
			errTxt += fmt.Sprintf(" · drift:%d", r.Drifted)
		}
		suffix = on(bg, errSt, errTxt)
	} else if r.Drifted > 0 {
		suffix = on(bg, warnStyle, fmt.Sprintf("drift:%d", r.Drifted))
	} else if p.ClusterSelector != "" {
		suffix = on(bg, dimStyle, flat(p.ClusterSelector))
	}

	smText, smStyle := syncModeShort(p.SyncMode)
	cols := []string{
		on(bg, dimStyle, fmt.Sprintf("%4s", age(p.CreatedAt))),
		on(bg, mutedStyle, fmt.Sprintf("tier:%-3d", p.Tier)),
		on(bg, smStyle, pad(smText, 6)),
		progressBarOn(bg, r.Provisioned, r.Failed, r.Matching, 6),
	}
	return renderRowLine(width, left, flat(i.displayName()), boldStyle.Bold(current), suffix, cols, bg)
}

func (i profileItem) yankCmd() (string, string) {
	if i.profile.IsClusterScoped() {
		return flat(i.profile.Key()), fmt.Sprintf("kubectl describe clusterprofile %s", flat(i.profile.Name))
	}
	return flat(i.profile.Key()), fmt.Sprintf("kubectl describe profile -n %s %s", flat(i.profile.Namespace), flat(i.profile.Name))
}

func (i profileItem) redeployAction(e *env) (string, func(context.Context) (string, error), bool) {
	p := i.profile
	prompt := fmt.Sprintf("Trigger immediate redeploy of %s %s?", flat(p.Kind), flat(i.displayName()))
	return prompt, func(ctx context.Context) (string, error) {
		if err := e.client.Redeploy(ctx, p.Kind, p.Namespace, p.Name); err != nil {
			return "", err
		}
		return fmt.Sprintf("Triggered redeploy for %s/%s", flat(p.Kind), flat(i.displayName())), nil
	}, true
}

func (i profileItem) pauseAction(e *env) (string, func(context.Context) (string, error), bool) {
	p := i.profile
	wantPause := !(p.Paused || p.ReconciliationSuspended)
	verb := "Pause"
	past := "Paused"
	if !wantPause {
		verb = "Resume"
		past = "Resumed"
	}
	prompt := fmt.Sprintf("%s reconciliation for %s %s?", verb, flat(p.Kind), flat(i.displayName()))
	return prompt, func(ctx context.Context) (string, error) {
		if err := e.client.TogglePause(ctx, p.Kind, p.Namespace, p.Name, wantPause); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s %s/%s", past, flat(p.Kind), flat(i.displayName())), nil
	}, true
}

// --- ClusterSummary Item ---

type summaryItem struct {
	cs     sveltos.ClusterSummary
	lvl    sveltos.HealthLevel
	topErr string
}

func (i summaryItem) key() string                 { return "ClusterSummary/" + i.cs.Key() }
func (i summaryItem) health() sveltos.HealthLevel { return i.lvl }
func (i summaryItem) open(e *env) screen          { return newSummaryDetail(e, i.cs.Namespace, i.cs.Name) }
func (i summaryItem) previewTitle() string        { return "ClusterSummary/" + flat(i.cs.Key()) }
func (i summaryItem) preview(_ *env, w int) page  { return renderSummaryPreview(i.cs, w) }

func (i summaryItem) FilterValue() string {
	return strings.Join([]string{
		flat(i.cs.Namespace),
		flat(i.cs.Name),
		flat(i.cs.OwnerKind),
		flat(i.cs.OwnerName),
		flat(i.cs.ClusterNamespace),
		flat(i.cs.ClusterName),
		flat(i.topErr),
	}, " ")
}

func (i summaryItem) row(width int, current bool) string {
	cs, bg := i.cs, rowBG(current)
	g, gStyle := healthGlyph(i.lvl)
	left := cursorMark(current, bg) + on(bg, gStyle, pad(g, 2))

	title := flat(cs.OwnerName) + " → " + flat(cs.ClusterNamespace) + "/" + flat(cs.ClusterName)
	var suffix string
	if i.topErr != "" {
		errSt := errStyle
		if i.lvl != sveltos.HealthFailed {
			errSt = warnStyle
		}
		suffix = on(bg, errSt, flat(i.topErr))
	} else {
		suffix = on(bg, dimStyle, flat(cs.Key()))
	}

	smText, smStyle := syncModeShort(cs.SyncMode)
	feats := featureMatrixOn(bg, cs.FeatureSummaries)
	if padW := max(8-cells(feats), 0); padW > 0 {
		feats += bg.Render(strings.Repeat(" ", padW))
	}
	cols := []string{
		on(bg, dimStyle, fmt.Sprintf("%4s", age(cs.CreatedAt))),
		on(bg, smStyle, pad(smText, 6)),
		feats,
	}
	return renderRowLine(width, left, title, boldStyle.Bold(current), suffix, cols, bg)
}

func (i summaryItem) yankCmd() (string, string) {
	return "ClusterSummary/" + flat(i.cs.Key()),
		fmt.Sprintf("kubectl describe clustersummary -n %s %s", flat(i.cs.Namespace), flat(i.cs.Name))
}

func (i summaryItem) redeployAction(e *env) (string, func(context.Context) (string, error), bool) {
	cs := i.cs
	prompt := fmt.Sprintf("Trigger immediate redeploy of ClusterSummary %s/%s?", flat(cs.Namespace), flat(cs.Name))
	return prompt, func(ctx context.Context) (string, error) {
		if err := e.client.Redeploy(ctx, "ClusterSummary", cs.Namespace, cs.Name); err != nil {
			return "", err
		}
		return fmt.Sprintf("Triggered redeploy for ClusterSummary %s/%s", flat(cs.Namespace), flat(cs.Name)), nil
	}, true
}

func (i summaryItem) pauseAction(*env) (string, func(context.Context) (string, error), bool) {
	return "", nil, false
}

// --- ManagedCluster Item ---

type clusterItem struct {
	cluster      sveltos.ManagedCluster
	lvl          sveltos.HealthLevel
	topErr       string
	summaryCount int
	failingCount int
}

func (i clusterItem) key() string                 { return i.cluster.Key() }
func (i clusterItem) health() sveltos.HealthLevel { return i.lvl }
func (i clusterItem) open(e *env) screen {
	return newClusterDetail(e, i.cluster.ClusterType, i.cluster.Namespace, i.cluster.Name)
}
func (i clusterItem) previewTitle() string {
	return flat(i.cluster.Kind) + "/" + flat(i.cluster.Short())
}
func (i clusterItem) preview(e *env, w int) page { return renderClusterPreview(e, i.cluster, w) }

func (i clusterItem) FilterValue() string {
	mode := "push"
	if i.cluster.PullMode {
		mode = "pull"
	}
	return strings.Join([]string{
		flat(i.cluster.Short()),
		flat(i.cluster.Kind),
		flat(i.cluster.ClusterType),
		flat(i.cluster.Version),
		flat(i.cluster.ConnectionStatus),
		flat(i.cluster.Shard),
		mode,
		flat(i.topErr),
	}, " ")
}

func (i clusterItem) row(width int, current bool) string {
	c, bg := i.cluster, rowBG(current)
	g, gStyle := healthGlyph(i.lvl)
	modeBadge := softBadge(bg, current, "PUSH", 4, cAccent, cTintAccent)
	if c.PullMode {
		modeBadge = softBadge(bg, current, "PULL", 4, cDone, cTintDone)
	}
	left := cursorMark(current, bg) + on(bg, gStyle, pad(g, 2)) + modeBadge + bg.Render(" ")

	var suffix string
	if i.topErr != "" {
		suffix = on(bg, errStyle, flat(i.topErr))
	} else if c.Shard != "" {
		suffix = on(bg, dimStyle, "shard:"+flat(c.Shard))
	}

	statusStr, stStyle := "Ready", okStyle
	switch {
	case strings.EqualFold(c.ConnectionStatus, "Down"):
		statusStr, stStyle = "Down", errStyle
	case c.Paused:
		statusStr, stStyle = "Paused", purpleStyle
	case !c.Ready:
		statusStr, stStyle = "NotReady", warnStyle
	}

	profStat := on(bg, mutedStyle, pad(fmt.Sprintf("%d prof", i.summaryCount), 9))
	if i.failingCount > 0 {
		profStat = on(bg, errStyle, pad(fmt.Sprintf("%d/%d fail", i.failingCount, i.summaryCount), 9))
	}

	cols := []string{
		on(bg, dimStyle, fmt.Sprintf("%4s", age(c.CreatedAt))),
		on(bg, dimStyle, pad(flat(c.Version), 8)),
		profStat,
		on(bg, stStyle, pad(statusStr, 8)),
	}
	return renderRowLine(width, left, flat(c.Short()), boldStyle.Bold(current), suffix, cols, bg)
}

func (i clusterItem) yankCmd() (string, string) {
	c := i.cluster
	res := "sveltoscluster"
	if strings.EqualFold(c.ClusterType, "Capi") {
		res = "cluster.cluster.x-k8s.io"
	}
	return flat(c.Short()), fmt.Sprintf("kubectl describe %s -n %s %s", res, flat(c.Namespace), flat(c.Name))
}

func (i clusterItem) redeployAction(*env) (string, func(context.Context) (string, error), bool) {
	return "", nil, false
}

func (i clusterItem) pauseAction(e *env) (string, func(context.Context) (string, error), bool) {
	c := i.cluster
	if !strings.EqualFold(c.ClusterType, "Sveltos") && c.Kind != "SveltosCluster" {
		return "", nil, false
	}
	wantPause := !c.Paused
	verb, past := "Pause", "Paused"
	if !wantPause {
		verb, past = "Resume", "Resumed"
	}
	prompt := fmt.Sprintf("%s SveltosCluster %s?", verb, flat(c.Short()))
	return prompt, func(ctx context.Context) (string, error) {
		if err := e.client.TogglePause(ctx, "SveltosCluster", c.Namespace, c.Name, wantPause); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s SveltosCluster %s", past, flat(c.Short())), nil
	}, true
}

// --- ClusterPromotion Item ---

type promotionItem struct {
	cp              sveltos.ClusterPromotion
	lvl             sveltos.HealthLevel
	topErr          string
	awaitingApprove bool
}

func (i promotionItem) key() string                 { return "ClusterPromotion/" + i.cp.Name }
func (i promotionItem) health() sveltos.HealthLevel { return i.lvl }
func (i promotionItem) open(e *env) screen          { return newPromotionDetail(e, i.cp.Name) }
func (i promotionItem) previewTitle() string        { return "ClusterPromotion/" + flat(i.cp.Name) }
func (i promotionItem) preview(_ *env, w int) page  { return renderPromotionPreview(i.cp, w) }

func (i promotionItem) FilterValue() string {
	return strings.Join([]string{
		flat(i.cp.Name),
		flat(i.cp.CurrentStageName),
		flat(string(i.cp.SyncMode)),
		flat(i.topErr),
	}, " ")
}

func (i promotionItem) row(width int, current bool) string {
	cp, bg := i.cp, rowBG(current)
	g, gStyle := healthGlyph(i.lvl)
	left := cursorMark(current, bg) + on(bg, gStyle, pad(g, 2))

	var suffix string
	if i.awaitingApprove {
		suffix = badge("APPROVAL", cWarn)
	}
	if i.topErr != "" {
		errSt := errStyle
		if i.lvl != sveltos.HealthFailed {
			errSt = warnStyle
		}
		if suffix != "" {
			suffix += bg.Render(" ")
		}
		suffix += on(bg, errSt, flat(i.topErr))
	} else if cp.CurrentStageName != "" {
		if suffix != "" {
			suffix += bg.Render(" ")
		}
		suffix += on(bg, infoStyle, "stage:"+flat(cp.CurrentStageName))
	}

	doneStages, curProv, curFail, curMatch := 0, 0, 0, 0
	for _, st := range cp.Stages {
		if st.Matching > 0 && st.Provisioned >= st.Matching && st.Failed == 0 {
			doneStages++
		}
		if st.Name == cp.CurrentStageName {
			curProv, curFail, curMatch = int(st.Provisioned), int(st.Failed), int(st.Matching)
		}
	}
	if curMatch == 0 && len(cp.Stages) > 0 {
		last := cp.Stages[len(cp.Stages)-1]
		curProv, curFail, curMatch = int(last.Provisioned), int(last.Failed), int(last.Matching)
	}

	smText, smStyle := syncModeShort(cp.SyncMode)
	cols := []string{
		on(bg, dimStyle, fmt.Sprintf("%4s", age(cp.CreatedAt))),
		on(bg, smStyle, pad(smText, 6)),
		on(bg, mutedStyle, fmt.Sprintf("%d/%d stg", doneStages, len(cp.Stages))),
		progressBarOn(bg, curProv, curFail, curMatch, 6),
	}
	return renderRowLine(width, left, flat(cp.Name), boldStyle.Bold(current), suffix, cols, bg)
}

func (i promotionItem) yankCmd() (string, string) {
	return "ClusterPromotion/" + flat(i.cp.Name),
		fmt.Sprintf("kubectl describe clusterpromotion %s", flat(i.cp.Name))
}

func (i promotionItem) redeployAction(*env) (string, func(context.Context) (string, error), bool) {
	return "", nil, false
}

func (i promotionItem) pauseAction(*env) (string, func(context.Context) (string, error), bool) {
	return "", nil, false
}

// --- Reports & Extras Items ---

type reportItem struct {
	report                                    sveltos.ClusterReport
	creates, updates, deletes, conflicts, err int
	lvl                                       sveltos.HealthLevel
}

func (i reportItem) key() string                 { return "ClusterReport/" + i.report.Key() }
func (i reportItem) health() sveltos.HealthLevel { return i.lvl }
func (i reportItem) open(e *env) screen          { return newReportDetail(e, i.report.Namespace, i.report.Name) }
func (i reportItem) previewTitle() string        { return "ClusterReport/" + flat(i.report.Key()) }
func (i reportItem) preview(_ *env, w int) page  { return renderReportPreview(i.report, w) }

func (i reportItem) FilterValue() string {
	return strings.Join([]string{
		"ClusterReport",
		"DryRun",
		flat(i.report.Key()),
		flat(i.report.OwnerName),
		flat(i.report.ClusterNamespace) + "/" + flat(i.report.ClusterName),
	}, " ")
}

func (i reportItem) row(width int, current bool) string {
	r, bg := i.report, rowBG(current)
	g, gStyle := healthGlyph(i.lvl)
	left := cursorMark(current, bg) + on(bg, gStyle, pad(g, 2)) + softBadge(bg, current, "DryRun", 6, cDone, cTintDone) + bg.Render(" ")
	title := flat(r.OwnerName) + " → " + flat(r.ClusterNamespace) + "/" + flat(r.ClusterName)
	diffText := on(bg, okStyle, fmt.Sprintf("+%d", i.creates)) + bg.Render(" ") +
		on(bg, warnStyle, fmt.Sprintf("~%d", i.updates)) + bg.Render(" ") +
		on(bg, errStyle, fmt.Sprintf("-%d", i.deletes))
	if i.conflicts+i.err > 0 {
		diffText += bg.Render(" ") + on(bg, errStyle, fmt.Sprintf("!%d", i.conflicts+i.err))
	}
	if padW := max(11-cells(diffText), 0); padW > 0 {
		diffText += bg.Render(strings.Repeat(" ", padW))
	}
	cols := []string{
		on(bg, dimStyle, fmt.Sprintf("%4s", age(r.CreatedAt))),
		diffText,
	}
	return renderRowLine(width, left, title, boldStyle.Bold(current), on(bg, dimStyle, flat(r.Key())), cols, bg)
}

func (i reportItem) yankCmd() (string, string) {
	return "ClusterReport/" + flat(i.report.Key()),
		fmt.Sprintf("kubectl describe clusterreport -n %s %s", flat(i.report.Namespace), flat(i.report.Name))
}
func (i reportItem) redeployAction(*env) (string, func(context.Context) (string, error), bool) {
	return "", nil, false
}
func (i reportItem) pauseAction(*env) (string, func(context.Context) (string, error), bool) {
	return "", nil, false
}

type classifierItem struct {
	cl     sveltos.Classifier
	lvl    sveltos.HealthLevel
	topErr string
}

func (i classifierItem) key() string                 { return "Classifier/" + i.cl.Name }
func (i classifierItem) health() sveltos.HealthLevel { return i.lvl }
func (i classifierItem) open(e *env) screen          { return newExtraDetail(e, "Classifier", i.cl.Name) }
func (i classifierItem) previewTitle() string        { return "Classifier/" + flat(i.cl.Name) }
func (i classifierItem) preview(_ *env, w int) page  { return renderClassifierPreview(i.cl, w) }

func (i classifierItem) FilterValue() string {
	return "Classifier " + flat(i.cl.Name) + " " + flat(i.topErr)
}

func (i classifierItem) row(width int, current bool) string {
	bg := rowBG(current)
	g, gStyle := healthGlyph(i.lvl)
	left := cursorMark(current, bg) + on(bg, gStyle, pad(g, 2)) + softBadge(bg, current, "Class", 6, cAccent, cTintAccent) + bg.Render(" ")
	suffix := on(bg, errStyle, flat(i.topErr))
	if i.topErr == "" && len(i.cl.ClassifierLabels) > 0 {
		var parts []string
		for k, v := range i.cl.ClassifierLabels {
			parts = append(parts, flat(k)+"="+flat(v))
		}
		slices.Sort(parts)
		suffix = on(bg, dimStyle, strings.Join(parts, ", "))
	}
	cols := []string{
		on(bg, dimStyle, fmt.Sprintf("%4s", age(i.cl.CreatedAt))),
		on(bg, mutedStyle, pad(fmt.Sprintf("%d match", len(i.cl.MatchingClusters)), 11)),
	}
	return renderRowLine(width, left, flat(i.cl.Name), boldStyle.Bold(current), suffix, cols, bg)
}

func (i classifierItem) yankCmd() (string, string) {
	return "Classifier/" + flat(i.cl.Name), fmt.Sprintf("kubectl describe classifier %s", flat(i.cl.Name))
}
func (i classifierItem) redeployAction(*env) (string, func(context.Context) (string, error), bool) {
	return "", nil, false
}
func (i classifierItem) pauseAction(*env) (string, func(context.Context) (string, error), bool) {
	return "", nil, false
}

type eventSourceItem struct {
	es sveltos.EventSource
}

func (i eventSourceItem) key() string                 { return "EventSource/" + i.es.Name }
func (i eventSourceItem) health() sveltos.HealthLevel { return sveltos.HealthHealthy }
func (i eventSourceItem) open(e *env) screen          { return newExtraDetail(e, "EventSource", i.es.Name) }
func (i eventSourceItem) previewTitle() string        { return "EventSource/" + flat(i.es.Name) }
func (i eventSourceItem) preview(_ *env, w int) page  { return renderEventSourcePreview(i.es, w) }
func (i eventSourceItem) FilterValue() string         { return "EventSource " + flat(i.es.Name) }

func (i eventSourceItem) row(width int, current bool) string {
	bg := rowBG(current)
	g, gStyle := healthGlyph(sveltos.HealthHealthy)
	left := cursorMark(current, bg) + on(bg, gStyle, pad(g, 2)) + softBadge(bg, current, "Event", 6, cOK, cTintOK) + bg.Render(" ")
	var infoParts []string
	if i.es.CollectResources {
		infoParts = append(infoParts, "collect")
	}
	if i.es.HasAggregatedLua {
		infoParts = append(infoParts, "lua")
	}
	cols := []string{
		on(bg, dimStyle, fmt.Sprintf("%4s", age(i.es.CreatedAt))),
		on(bg, mutedStyle, pad(fmt.Sprintf("%d sel", i.es.SelectorCount), 11)),
	}
	return renderRowLine(width, left, flat(i.es.Name), boldStyle.Bold(current), on(bg, dimStyle, strings.Join(infoParts, " · ")), cols, bg)
}

func (i eventSourceItem) yankCmd() (string, string) {
	return "EventSource/" + flat(i.es.Name), fmt.Sprintf("kubectl describe eventsource %s", flat(i.es.Name))
}
func (i eventSourceItem) redeployAction(*env) (string, func(context.Context) (string, error), bool) {
	return "", nil, false
}
func (i eventSourceItem) pauseAction(*env) (string, func(context.Context) (string, error), bool) {
	return "", nil, false
}

type healthCheckItem struct {
	hc       sveltos.ClusterHealthCheck
	lvl      sveltos.HealthLevel
	failing  int
	total    int
	topError string
}

func (i healthCheckItem) key() string                 { return "ClusterHealthCheck/" + i.hc.Name }
func (i healthCheckItem) health() sveltos.HealthLevel { return i.lvl }
func (i healthCheckItem) open(e *env) screen {
	return newExtraDetail(e, "ClusterHealthCheck", i.hc.Name)
}
func (i healthCheckItem) previewTitle() string       { return "ClusterHealthCheck/" + flat(i.hc.Name) }
func (i healthCheckItem) preview(_ *env, w int) page { return renderHealthCheckPreview(i.hc, w) }

func (i healthCheckItem) FilterValue() string {
	return "ClusterHealthCheck " + flat(i.hc.Name) + " " + flat(i.hc.ClusterSelector) + " " + flat(i.topError)
}

func (i healthCheckItem) row(width int, current bool) string {
	bg := rowBG(current)
	g, gStyle := healthGlyph(i.lvl)
	left := cursorMark(current, bg) + on(bg, gStyle, pad(g, 2)) + softBadge(bg, current, "Health", 6, cWarn, cTintWarn) + bg.Render(" ")
	suffix := on(bg, errStyle, flat(i.topError))
	if i.topError == "" && i.hc.ClusterSelector != "" {
		suffix = on(bg, dimStyle, flat(i.hc.ClusterSelector))
	}
	stat := on(bg, okStyle, pad(fmt.Sprintf("%d/%d ok", max(i.total-i.failing, 0), i.total), 11))
	if i.failing > 0 {
		stat = on(bg, errStyle, pad(fmt.Sprintf("%d/%d fail", i.failing, i.total), 11))
	}
	cols := []string{
		on(bg, dimStyle, fmt.Sprintf("%4s", age(i.hc.CreatedAt))),
		stat,
	}
	return renderRowLine(width, left, flat(i.hc.Name), boldStyle.Bold(current), suffix, cols, bg)
}

func (i healthCheckItem) yankCmd() (string, string) {
	return "ClusterHealthCheck/" + flat(i.hc.Name), fmt.Sprintf("kubectl describe clusterhealthcheck %s", flat(i.hc.Name))
}
func (i healthCheckItem) redeployAction(*env) (string, func(context.Context) (string, error), bool) {
	return "", nil, false
}
func (i healthCheckItem) pauseAction(*env) (string, func(context.Context) (string, error), bool) {
	return "", nil, false
}

// --- List Row Delegate ---

type sveltosRows struct{ l *listScreen }

func (sveltosRows) Height() int                         { return 1 }
func (sveltosRows) Spacing() int                        { return 0 }
func (sveltosRows) Update(tea.Msg, *list.Model) tea.Cmd { return nil }

func (r sveltosRows) Render(w io.Writer, m list.Model, index int, item list.Item) {
	entry, ok := item.(sveltosEntry)
	if !ok {
		return
	}
	current := index == m.Index()
	digits := len(strconv.Itoa(max(len(m.VisibleItems()), 1)))
	rowW := max(m.Width()-digits-1, 10)
	num := on(rowBG(current), ruleStyle, fmt.Sprintf("%*d ", digits, index+1))
	if !current {
		if r.l.rowCacheW != rowW {
			r.l.rowCacheW = rowW
			clear(r.l.rowCache)
		}
		k := entry.key()
		if cached, hit := r.l.rowCache[k]; hit {
			fmt.Fprint(w, num+cached)
			return
		}
		rendered := entry.row(rowW, false)
		if r.l.rowCache == nil {
			r.l.rowCache = make(map[string]string, 64)
		}
		r.l.rowCache[k] = rendered
		fmt.Fprint(w, num+rendered)
		return
	}
	fmt.Fprint(w, num+entry.row(rowW, true))
}

// --- Reusable List Screen ---

type listScreen struct {
	env           *env
	kind          listKind
	title         string
	noun          string
	build         func(e *env) []list.Item
	list          list.Model
	scroll        int
	press         int
	reopen        bool
	peek          peek
	width, height int
	sizedPeek     bool
	dirty         bool
	totalCount    int
	failedCount   int
	warnCount     int
	rowCacheW     int
	rowCache      map[string]string
}

var (
	_ screen   = (*listScreen)(nil)
	_ syncable = (*listScreen)(nil)
)

func newListScreen(e *env, kind listKind, title, noun string, build func(*env) []list.Item) *listScreen {
	s := &listScreen{
		env:   e,
		kind:  kind,
		title: title,
		noun:  noun,
		build: build,
		press: -1,
		peek:  newPeek(e.isDark),
	}
	l := list.New(nil, sveltosRows{s}, 0, 0)
	l.Styles = list.DefaultStyles(e.isDark)
	l.Styles.NoItems = dimStyle
	l.FilterInput.SetStyles(inputStyles(e.isDark))
	l.FilterInput.Prompt = "/"
	l.SetShowTitle(false)
	l.SetShowFilter(false)
	l.SetShowStatusBar(false)
	l.SetShowPagination(false)
	l.SetShowHelp(false)
	l.DisableQuitKeybindings()
	l.KeyMap.NextPage.SetKeys("pgdown", "ctrl+f")
	l.KeyMap.PrevPage.SetKeys("pgup", "ctrl+b")
	l.KeyMap.GoToStart.SetKeys("home", "gg")
	l.KeyMap.GoToEnd.SetKeys("end", "G")
	s.list = l
	return s
}

func newProfilesList(e *env) *listScreen {
	return newListScreen(e, listProfiles, "Profiles", "profile", buildProfileItems)
}

func newSummariesList(e *env) *listScreen {
	return newListScreen(e, listSummaries, "Summaries", "summary", buildSummaryItems)
}

func newClustersList(e *env) *listScreen {
	return newListScreen(e, listClusters, "Clusters", "cluster", buildClusterItems)
}

func newPromotionsList(e *env) *listScreen {
	return newListScreen(e, listPromotions, "Promotions", "promotion", buildPromotionItems)
}

func newReportsList(e *env) *listScreen {
	return newListScreen(e, listReports, "Reports", "item", buildReportItems)
}

// --- Snapshot Item Builders (respecting namespace, clusterFilter, errorsOnly) ---

func refClusterKey(ref sveltos.ObjectRef) string {
	ct := "Sveltos"
	if strings.EqualFold(ref.Kind, "Cluster") {
		ct = "Capi"
	}
	return sveltos.ClusterKey(ct, ref.Namespace, ref.Name)
}

func profileMatchesCluster(p sveltos.Profile, summaries []sveltos.ClusterSummary, clusterKey string) bool {
	for _, ref := range p.MatchingClusters {
		if refClusterKey(ref) == clusterKey {
			return true
		}
	}
	for _, cs := range summaries {
		if cs.OwnerKind == p.Kind && cs.OwnerName == p.Name && (p.IsClusterScoped() || cs.Namespace == p.Namespace) {
			if cs.TargetClusterKey() == clusterKey {
				return true
			}
		}
	}
	return false
}

func buildProfileItems(e *env) []list.Item {
	idx := e.index()
	items := make([]profileItem, 0, len(e.snap.Profiles))
	for _, p := range e.snap.Profiles {
		if e.namespace != "" && !p.IsClusterScoped() && p.Namespace != e.namespace {
			continue
		}
		if e.clusterFilter != "" && !profileMatchesCluster(p, idx.SummariesByOwner[p.Key()], e.clusterFilter) {
			continue
		}
		rollup := idx.ProfileRollups[p.Key()]
		if e.errorsOnly && rollup.Health != sveltos.HealthFailed && rollup.Health != sveltos.HealthWarning {
			continue
		}
		items = append(items, profileItem{profile: p, rollup: rollup})
	}
	slices.SortStableFunc(items, func(a, b profileItem) int {
		if d := healthRank(a.rollup.Health) - healthRank(b.rollup.Health); d != 0 {
			return d
		}
		return strings.Compare(a.key(), b.key())
	})
	out := make([]list.Item, len(items))
	for i := range items {
		out[i] = items[i]
	}
	return out
}

func buildSummaryItems(e *env) []list.Item {
	idx := e.index()
	items := make([]summaryItem, 0, len(e.snap.Summaries))
	for _, cs := range e.snap.Summaries {
		if e.namespace != "" && cs.Namespace != e.namespace {
			continue
		}
		if e.clusterFilter != "" && cs.TargetClusterKey() != e.clusterFilter {
			continue
		}
		hr := idx.SummaryHealth[cs.Key()]
		if e.errorsOnly && hr.Health != sveltos.HealthFailed && hr.Health != sveltos.HealthWarning {
			continue
		}
		items = append(items, summaryItem{
			cs:     cs,
			lvl:    hr.Health,
			topErr: hr.TopError,
		})
	}
	slices.SortStableFunc(items, func(a, b summaryItem) int {
		if d := healthRank(a.lvl) - healthRank(b.lvl); d != 0 {
			return d
		}
		return strings.Compare(a.key(), b.key())
	})
	out := make([]list.Item, len(items))
	for i := range items {
		out[i] = items[i]
	}
	return out
}

func buildClusterItems(e *env) []list.Item {
	idx := e.index()
	items := make([]clusterItem, 0, len(e.snap.Clusters))
	for _, c := range e.snap.Clusters {
		if e.namespace != "" && c.Namespace != e.namespace {
			continue
		}
		if e.clusterFilter != "" && c.Key() != e.clusterFilter {
			continue
		}
		lvl, diags := sveltos.ClusterHealth(c)
		sums := idx.SummariesByCluster[c.Key()]
		failing := 0
		for _, cs := range sums {
			if idx.SummaryHealth[cs.Key()].Health == sveltos.HealthFailed {
				failing++
			}
		}
		if failing > 0 && lvl == sveltos.HealthHealthy {
			lvl = sveltos.HealthWarning
		}
		if e.errorsOnly && lvl != sveltos.HealthFailed && lvl != sveltos.HealthWarning {
			continue
		}
		topErr := ""
		for _, d := range diags {
			if d.Severity == "ERROR" {
				if d.Detail != "" {
					topErr = d.Detail
				} else {
					topErr = d.Summary
				}
				break
			}
		}
		if topErr == "" && failing > 0 {
			topErr = fmt.Sprintf("%d failing ClusterSummary", failing)
		}
		items = append(items, clusterItem{
			cluster:      c,
			lvl:          lvl,
			topErr:       topErr,
			summaryCount: len(sums),
			failingCount: failing,
		})
	}
	slices.SortStableFunc(items, func(a, b clusterItem) int {
		if d := healthRank(a.lvl) - healthRank(b.lvl); d != 0 {
			return d
		}
		return strings.Compare(a.cluster.Short(), b.cluster.Short())
	})
	out := make([]list.Item, len(items))
	for i := range items {
		out[i] = items[i]
	}
	return out
}

func buildPromotionItems(e *env) []list.Item {
	var items []promotionItem
	for _, cp := range e.snap.Promotions {
		lvl, diags := sveltos.PromotionHealth(cp)
		if e.errorsOnly && lvl != sveltos.HealthFailed && lvl != sveltos.HealthWarning {
			continue
		}
		topErr := ""
		awaiting := false
		for _, st := range cp.Stages {
			if st.TriggerType == "manual" && !st.ManualApproved && st.Name == cp.CurrentStageName && st.Matching > 0 && st.Provisioned == st.Matching {
				awaiting = true
			}
		}
		for _, d := range diags {
			if d.Severity == "ERROR" {
				if d.Detail != "" {
					topErr = d.Source + ": " + d.Detail
				} else {
					topErr = d.Source + ": " + d.Summary
				}
				break
			}
		}
		items = append(items, promotionItem{
			cp:              cp,
			lvl:             lvl,
			topErr:          topErr,
			awaitingApprove: awaiting,
		})
	}
	slices.SortStableFunc(items, func(a, b promotionItem) int {
		if d := healthRank(a.lvl) - healthRank(b.lvl); d != 0 {
			return d
		}
		return strings.Compare(a.cp.Name, b.cp.Name)
	})
	out := make([]list.Item, len(items))
	for i := range items {
		out[i] = items[i]
	}
	return out
}

func buildReportItems(e *env) []list.Item {
	var entries []sveltosEntry

	for _, r := range e.snap.Reports {
		if e.namespace != "" && r.Namespace != e.namespace {
			continue
		}
		if e.clusterFilter != "" && sveltos.ClusterKey(r.ClusterType, r.ClusterNamespace, r.ClusterName) != e.clusterFilter {
			continue
		}
		c, u, d, conf, errN := sveltos.ReportSummary(r)
		lvl := sveltos.HealthHealthy
		switch {
		case conf > 0 || errN > 0:
			lvl = sveltos.HealthFailed
		case c+u+d > 0:
			lvl = sveltos.HealthWarning
		}
		if e.errorsOnly && lvl != sveltos.HealthFailed {
			continue
		}
		entries = append(entries, reportItem{
			report:    r,
			creates:   c,
			updates:   u,
			deletes:   d,
			conflicts: conf,
			err:       errN,
			lvl:       lvl,
		})
	}

	for _, cl := range e.snap.Classifiers {
		if e.clusterFilter != "" {
			matched := false
			for _, mc := range cl.MatchingClusters {
				if refClusterKey(mc.Cluster) == e.clusterFilter {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		lvl := sveltos.HealthHealthy
		topErr := ""
		for _, mc := range cl.MatchingClusters {
			if mc.FailureMessage != "" || strings.EqualFold(mc.Status, "Failed") {
				lvl = sveltos.HealthFailed
				topErr = mc.Cluster.Short() + ": " + mc.FailureMessage
				break
			}
		}
		if e.errorsOnly && lvl != sveltos.HealthFailed {
			continue
		}
		entries = append(entries, classifierItem{cl: cl, lvl: lvl, topErr: topErr})
	}

	for _, es := range e.snap.EventSources {
		if e.errorsOnly {
			continue
		}
		entries = append(entries, eventSourceItem{es: es})
	}

	for _, hc := range e.snap.HealthChecks {
		if e.clusterFilter != "" {
			matched := false
			for _, cc := range hc.ClusterConditions {
				if refClusterKey(cc.Cluster) == e.clusterFilter {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		failing, total := 0, 0
		topErr := ""
		for _, cc := range hc.ClusterConditions {
			failing += cc.Failing
			total += cc.Total
			if cc.Failing > 0 && topErr == "" {
				if len(cc.Messages) > 0 {
					topErr = cc.Cluster.Short() + ": " + cc.Messages[0]
				} else {
					topErr = fmt.Sprintf("%s: %d failing", cc.Cluster.Short(), cc.Failing)
				}
			}
		}
		lvl := sveltos.HealthHealthy
		if failing > 0 {
			lvl = sveltos.HealthFailed
		}
		if e.errorsOnly && lvl != sveltos.HealthFailed {
			continue
		}
		entries = append(entries, healthCheckItem{
			hc:       hc,
			lvl:      lvl,
			failing:  failing,
			total:    total,
			topError: topErr,
		})
	}

	slices.SortStableFunc(entries, func(a, b sveltosEntry) int {
		if d := healthRank(a.health()) - healthRank(b.health()); d != 0 {
			return d
		}
		return strings.Compare(a.key(), b.key())
	})
	out := make([]list.Item, len(entries))
	for i := range entries {
		out[i] = entries[i]
	}
	return out
}

// --- listScreen Screen Implementation ---

func (l *listScreen) Init() tea.Cmd {
	l.onSnapshot()
	return nil
}

func (l *listScreen) markDirty() {
	l.dirty = true
	clear(l.rowCache)
	l.totalCount, l.failedCount, l.warnCount = l.quickCounts()
}

func (l *listScreen) ensureFresh() {
	if l.dirty {
		l.onSnapshot()
	}
}

func (l *listScreen) quickCounts() (total, failed, warn int) {
	e := l.env
	idx := e.index()
	switch l.kind {
	case listProfiles:
		for _, p := range e.snap.Profiles {
			if e.namespace != "" && !p.IsClusterScoped() && p.Namespace != e.namespace {
				continue
			}
			if e.clusterFilter != "" && !profileMatchesCluster(p, idx.SummariesByOwner[p.Key()], e.clusterFilter) {
				continue
			}
			h := idx.ProfileRollups[p.Key()].Health
			if e.errorsOnly && h != sveltos.HealthFailed && h != sveltos.HealthWarning {
				continue
			}
			total++
			if h == sveltos.HealthFailed {
				failed++
			} else if h == sveltos.HealthWarning {
				warn++
			}
		}
	case listSummaries:
		for _, cs := range e.snap.Summaries {
			if e.namespace != "" && cs.Namespace != e.namespace {
				continue
			}
			if e.clusterFilter != "" && cs.TargetClusterKey() != e.clusterFilter {
				continue
			}
			h := idx.SummaryHealth[cs.Key()].Health
			if e.errorsOnly && h != sveltos.HealthFailed && h != sveltos.HealthWarning {
				continue
			}
			total++
			if h == sveltos.HealthFailed {
				failed++
			} else if h == sveltos.HealthWarning {
				warn++
			}
		}
	case listClusters:
		for _, c := range e.snap.Clusters {
			if e.namespace != "" && c.Namespace != e.namespace {
				continue
			}
			if e.clusterFilter != "" && c.Key() != e.clusterFilter {
				continue
			}
			h, _ := sveltos.ClusterHealth(c)
			if h == sveltos.HealthHealthy {
				for _, cs := range idx.SummariesByCluster[c.Key()] {
					if idx.SummaryHealth[cs.Key()].Health == sveltos.HealthFailed {
						h = sveltos.HealthWarning
						break
					}
				}
			}
			if e.errorsOnly && h != sveltos.HealthFailed && h != sveltos.HealthWarning {
				continue
			}
			total++
			if h == sveltos.HealthFailed {
				failed++
			} else if h == sveltos.HealthWarning {
				warn++
			}
		}
	case listPromotions:
		for _, cp := range e.snap.Promotions {
			h, _ := sveltos.PromotionHealth(cp)
			if e.errorsOnly && h != sveltos.HealthFailed && h != sveltos.HealthWarning {
				continue
			}
			total++
			if h == sveltos.HealthFailed {
				failed++
			} else if h == sveltos.HealthWarning {
				warn++
			}
		}
	case listReports:
		items := l.build(e)
		total = len(items)
		for _, item := range items {
			if en, ok := item.(sveltosEntry); ok {
				if en.health() == sveltos.HealthFailed {
					failed++
				} else if en.health() == sveltos.HealthWarning {
					warn++
				}
			}
		}
	}
	return total, failed, warn
}

func (l *listScreen) badgeCounts() (total, failed, warn int) {
	if l.dirty {
		return l.totalCount, l.failedCount, l.warnCount
	}
	return len(l.list.Items()), l.failedCount, l.warnCount
}

func (l *listScreen) onSnapshot() {
	l.dirty = false
	clear(l.rowCache)
	prevKey := ""
	if sel, ok := l.list.SelectedItem().(sveltosEntry); ok && sel != nil {
		prevKey = sel.key()
	}
	items := l.build(l.env)
	failed, warn := 0, 0
	for _, item := range items {
		if e, ok := item.(sveltosEntry); ok {
			switch e.health() {
			case sveltos.HealthFailed:
				failed++
			case sveltos.HealthWarning:
				warn++
			}
		}
	}
	l.totalCount, l.failedCount, l.warnCount = len(items), failed, warn
	if filter := l.list.SetItems(items); filter != nil {
		l.list, _ = l.list.Update(filter())
	}
	l.reselect(prevKey)
	if l.peek.on {
		l.paintPeek()
	}
}

func (l *listScreen) reselect(prevKey string) {
	items := l.list.VisibleItems()
	if len(items) == 0 {
		return
	}
	idx := min(max(l.list.Index(), 0), len(items)-1)
	if prevKey != "" {
		for j, item := range items {
			if e, ok := item.(sveltosEntry); ok && e.key() == prevKey {
				idx = j
				break
			}
		}
	}
	l.list.Select(idx)
}

func (l *listScreen) issueCounts() (failed, warn int) {
	return l.failedCount, l.warnCount
}

func (l *listScreen) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.MouseClickMsg:
		if l.peek.on && !l.Typing() && msg.Button == tea.MouseLeft {
			l.peek.focus = l.beside() && msg.X > l.list.Width() || !l.beside() && msg.Y > l.list.Height()
		}
		i, ok := l.rowAt(msg.X, msg.Y)
		if l.Typing() || msg.Button != tea.MouseLeft || !ok {
			return nil
		}
		l.press, l.reopen = i, i == l.list.Index()
		l.list.Select(i)
		if l.peek.on {
			l.paintPeek()
		}
		return nil

	case tea.MouseReleaseMsg:
		i, ok := l.rowAt(msg.X, msg.Y)
		open := l.press >= 0 && l.reopen && ok && i == l.press && !l.Typing()
		l.press, l.reopen = -1, false
		if open {
			if sel, ok := l.list.SelectedItem().(sveltosEntry); ok && sel != nil {
				return push(sel.open(l.env))
			}
		}
		return nil

	case tea.KeyPressMsg:
		if !l.list.SettingFilter() {
			if cmd, ok := l.handleKey(msg); ok {
				if l.peek.on {
					l.paintPeek()
				}
				return cmd
			}
		}
	}

	var cmd tea.Cmd
	l.list, cmd = l.list.Update(msg)
	if l.peek.on {
		l.paintPeek()
	}
	return cmd
}

func (l *listScreen) handleKey(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	if cmd, ok := l.peekKey(msg); ok {
		return cmd, true
	}
	if l.move(msg) {
		return nil, true
	}
	if key.Matches(msg, keyMatch, keyMatchUp) && l.list.IsFiltered() {
		l.jumpFiltered(key.Matches(msg, keyMatchUp))
		return nil, true
	}
	if msg.String() == "esc" {
		if l.list.IsFiltered() {
			l.list.ResetFilter()
			return nil, true
		}
		if l.closesPeek(msg) {
			l.setPeek(false)
			l.SetSize(l.width, l.height)
			return nil, true
		}
		return nil, false
	}

	sel, _ := l.list.SelectedItem().(sveltosEntry)
	switch {
	case sel == nil && key.Matches(msg, keyEnter, keyYank, keyRedeploy, keyPause):
		return nil, true
	case key.Matches(msg, keyEnter):
		return push(sel.open(l.env)), true
	case key.Matches(msg, keyYank):
		label, cmdStr := sel.yankCmd()
		return yankText(label, cmdStr), true
	case key.Matches(msg, keyRedeploy):
		prompt, run, ok := sel.redeployAction(l.env)
		if !ok {
			return info("Redeploy is available for Profiles and ClusterSummaries"), true
		}
		return requestConfirm(prompt, run), true
	case key.Matches(msg, keyPause):
		prompt, run, ok := sel.pauseAction(l.env)
		if !ok {
			return info("Pause/Resume is available for Profiles and SveltosClusters"), true
		}
		return requestConfirm(prompt, run), true
	}
	return nil, false
}

func (l *listScreen) move(msg tea.KeyPressMsg) bool {
	km, n, rows := l.list.KeyMap, l.env.count, len(l.list.VisibleItems())
	first := l.list.Paginator.Page * l.list.Paginator.PerPage
	last := first + l.list.Paginator.ItemsOnPage(rows) - 1
	to := func(i int) {
		if rows > 0 {
			l.list.Select(min(max(i, 0), rows-1))
		}
	}
	switch {
	case n > 0 && key.Matches(msg, km.GoToStart, km.GoToEnd):
		to(n - 1)
	case key.Matches(msg, keyHigh):
		to(first + max(n, 1) - 1)
	case key.Matches(msg, keyMiddle):
		to((first + last) / 2)
	case key.Matches(msg, keyLow):
		to(last - max(n, 1) + 1)
	case key.Matches(msg, keyHalfDown):
		to(l.list.Index() + scrollStep(&l.scroll, n, max(l.list.Paginator.PerPage/2, 1)))
	case key.Matches(msg, keyHalfUp):
		to(l.list.Index() - scrollStep(&l.scroll, n, max(l.list.Paginator.PerPage/2, 1)))
	case key.Matches(msg, km.CursorDown):
		to(l.list.Index() + max(n, 1))
	case key.Matches(msg, km.CursorUp):
		to(l.list.Index() - max(n, 1))
	case key.Matches(msg, km.NextPage):
		to(l.list.Index() + max(n, 1)*max(l.list.Paginator.PerPage, 1))
	case key.Matches(msg, km.PrevPage):
		to(l.list.Index() - max(n, 1)*max(l.list.Paginator.PerPage, 1))
	case key.Matches(msg, km.GoToStart):
		to(0)
	case key.Matches(msg, km.GoToEnd):
		to(rows - 1)
	default:
		return false
	}
	return true
}

func (l *listScreen) jumpFiltered(back bool) {
	rows := len(l.list.VisibleItems())
	if rows == 0 {
		return
	}
	step := max(l.env.count, 1)
	if back {
		step = -step
	}
	l.list.Select(((l.list.Index()+step)%rows + rows) % rows)
}

func (l *listScreen) rowAt(x, y int) (int, bool) {
	y-- // subtract 1-line column header row
	p := l.list.Paginator
	if y < 0 || y >= p.ItemsOnPage(len(l.list.VisibleItems())) || x >= l.list.Width() {
		return 0, false
	}
	return p.Page*p.PerPage + y, true
}

func (l *listScreen) columnHeader() string {
	w := l.list.Width()
	if w <= 0 {
		return ""
	}
	digits := len(strconv.Itoa(max(len(l.list.VisibleItems()), 1)))
	rowW := max(w-digits-1, 10)
	numPad := strings.Repeat(" ", digits+1)
	var leftPrefix, leftLabel string
	var cols []string
	switch l.kind {
	case listProfiles:
		leftPrefix = "    " + dimStyle.Render("KIND ")
		leftLabel = "PROFILE / STATUS"
		cols = []string{
			dimStyle.Render(" AGE"),
			dimStyle.Render("TIER    "),
			dimStyle.Render("SYNC  "),
			dimStyle.Render("ROLLOUT   "),
		}
	case listSummaries:
		leftPrefix = "    "
		leftLabel = "PROFILE → CLUSTER / ISSUE"
		cols = []string{
			dimStyle.Render(" AGE"),
			dimStyle.Render("SYNC  "),
			dimStyle.Render("FEATURES"),
		}
	case listClusters:
		leftPrefix = "    " + dimStyle.Render("MODE   ")
		leftLabel = "CLUSTER / STATUS"
		cols = []string{
			dimStyle.Render(" AGE"),
			dimStyle.Render("VERSION "),
			dimStyle.Render("PROFILES "),
			dimStyle.Render("STATE   "),
		}
	case listPromotions:
		leftPrefix = "    "
		leftLabel = "PROMOTION / STAGE"
		cols = []string{
			dimStyle.Render(" AGE"),
			dimStyle.Render("SYNC  "),
			dimStyle.Render("STAGES "),
			dimStyle.Render("ROLLOUT   "),
		}
	case listReports:
		leftPrefix = "    " + dimStyle.Render("TYPE     ")
		leftLabel = "RESOURCE / DETAIL"
		cols = []string{
			dimStyle.Render(" AGE"),
			dimStyle.Render("SUMMARY    "),
		}
	}
	return numPad + renderRowLine(rowW, leftPrefix, leftLabel, dimStyle, "", cols, lipgloss.NewStyle())
}

func (l *listScreen) modeBar() string {
	w := l.list.Width()
	if l.list.SettingFilter() {
		return fill(l.list.FilterInput.View(), w)
	}

	var leftParts []string
	if l.list.IsFiltered() {
		leftParts = append(leftParts, on(barStyle, accentStyle, "/"+flat(l.list.FilterValue())))
	}
	if l.env.namespace != "" {
		leftParts = append(leftParts, on(barStyle, infoStyle, "ns:"+flat(l.env.namespace)))
	}
	if l.env.clusterLabel != "" {
		leftParts = append(leftParts, on(barStyle, purpleStyle, "cluster:"+flat(l.env.clusterLabel)))
	}
	if l.env.errorsOnly {
		leftParts = append(leftParts, on(barStyle, errStyle, "errors only"))
	}
	left := barStyle.Render(" ") + strings.Join(leftParts, on(barStyle, dimStyle, " · "))

	var rightParts []string
	failed, warn := l.issueCounts()
	if failed > 0 {
		rightParts = append(rightParts, on(barStyle, errStyle, fmt.Sprintf("✗ %d failing", failed)))
	} else if warn > 0 {
		rightParts = append(rightParts, on(barStyle, warnStyle, fmt.Sprintf("▲ %d warn", warn)))
	}
	if l.peek.on {
		rightParts = append(rightParts, on(barStyle, accentStyle, "d")+barStyle.Render(" preview"))
	}
	vis := len(l.list.VisibleItems())
	total := len(l.list.Items())
	if vis > 0 {
		pos := fmt.Sprintf("%d/%d", l.list.Index()+1, vis)
		if vis != total {
			pos += fmt.Sprintf(" (%d)", total)
		}
		rightParts = append(rightParts, on(barStyle, dimStyle, pos))
	} else {
		rightParts = append(rightParts, on(barStyle, dimStyle, "0/0"))
	}
	right := strings.Join(rightParts, on(barStyle, dimStyle, " · ")) + barStyle.Render(" ")

	room := max(w-cells(right), 0)
	if cells(left) > room {
		left = ansi.Truncate(left, max(room-1, 0), "") + barStyle.Render("…")
	}
	return fill(left, room) + right
}

func (l *listScreen) View() string {
	l.ensureFresh()
	switch {
	case !l.env.loaded && l.env.syncErr != nil:
		return errStyle.Render("Could not load Sveltos resources: "+clean(l.env.syncErr.Error())) +
			"\n\nPress R to retry, C to switch context, or m to toggle Watch/Pull mode."
	case !l.env.loaded:
		return mutedStyle.Render("Loading Sveltos resources…")
	}
	rows := l.columnHeader() + "\n" + l.list.View() + "\n" + l.modeBar()
	if l.peek.on {
		return l.withPeek(rows)
	}
	return rows
}

func (l *listScreen) SetSize(width, height int) {
	if width == l.width && height == l.height && l.sizedPeek == l.peek.on {
		return
	}
	l.width, l.height, l.sizedPeek = width, height, l.peek.on
	w, h := width, max(height-2, 0) // 1 line column header + 1 line mode bar
	if l.peek.on {
		w, h = l.sizePeek(width, height)
	}
	l.list.SetSize(max(w, 1), max(h, 1))
}

func (l *listScreen) Title() string { return l.title }

func (l *listScreen) Status() string {
	if !l.env.loaded {
		if l.env.syncErr != nil {
			return "sync failed"
		}
		return "loading…"
	}
	return countWord(len(l.list.Items()), l.noun) + " · " + ago(l.env.snap.FetchedAt)
}

func (l *listScreen) Typing() bool {
	return l.list.SettingFilter() || (l.peek.on && l.peek.focus && l.peek.vp.Typing())
}

func (l *listScreen) Keys() []key.Binding {
	km := l.list.KeyMap
	if l.list.SettingFilter() {
		return []key.Binding{km.AcceptWhileFiltering, km.CancelWhileFiltering}
	}
	if l.peek.on && l.peek.focus && l.peek.vp.Typing() {
		return []key.Binding{keyRunCmd, keyCancel}
	}
	keys := []key.Binding{keyEnter}
	keys = append(keys, l.peekKeys()...)
	if l.kind == listProfiles || l.kind == listSummaries {
		keys = append(keys, keyRedeploy)
	}
	if l.kind == listProfiles || l.kind == listClusters {
		keys = append(keys, keyPause)
	}
	keys = append(keys, km.Filter, keyYank)
	if l.list.IsFiltered() {
		keys = append(keys, km.ClearFilter)
	}
	return keys
}

func (l *listScreen) Help() []key.Binding {
	km := l.list.KeyMap
	keys := []key.Binding{keyEnter}
	keys = append(keys, l.peekKeys()...)
	keys = append(keys, keyRedeploy, keyPause, keyYank, km.Filter, keyMatch, km.ClearFilter, keyHigh)
	return keys
}
