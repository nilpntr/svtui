package ui

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nilpntr/svtui/internal/k8s"
	"github.com/nilpntr/svtui/internal/sveltos"
	"github.com/nilpntr/svtui/internal/update"
)

type fakeClient struct {
	mu       sync.Mutex
	ctxName  string
	contexts []sveltos.ContextInfo
	snap     sveltos.Snapshot
	watchCh  chan k8s.WatchUpdate
	calls    []string
	readOnly bool
}

func newFakeClient(snap sveltos.Snapshot) *fakeClient {
	return &fakeClient{
		ctxName: snap.Context,
		contexts: []sveltos.ContextInfo{
			{Name: snap.Context, Cluster: "mgmt-a", Server: "https://a.local:6443", Namespace: "prod", Current: true},
			{Name: "mgmt-b", Cluster: "mgmt-b", Server: "https://b.local:6443", Namespace: "staging"},
		},
		snap: snap,
	}
}

func (f *fakeClient) record(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func (f *fakeClient) callLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.calls))
	copy(out, f.calls)
	return out
}

func (f *fakeClient) Context() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ctxName
}

func (f *fakeClient) Contexts() ([]sveltos.ContextInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]sveltos.ContextInfo, len(f.contexts))
	copy(out, f.contexts)
	return out, nil
}

func (f *fakeClient) SwitchContext(_ context.Context, name string) error {
	f.record("SwitchContext:" + name)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ctxName = name
	f.snap.Context = name
	for i := range f.contexts {
		f.contexts[i].Current = f.contexts[i].Name == name
	}
	return nil
}

func (f *fakeClient) Fetch(_ context.Context, namespace string) (sveltos.Snapshot, error) {
	f.record("Fetch:" + namespace)
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.snap
	s.Mode = sveltos.ModePull
	s.WatchState = "pull"
	s.Context = f.ctxName
	return filterSnap(s, namespace), nil
}

func (f *fakeClient) Watch(ctx context.Context, namespace string) (<-chan k8s.WatchUpdate, error) {
	f.record("Watch:" + namespace)
	ch := make(chan k8s.WatchUpdate, 8)
	f.mu.Lock()
	f.watchCh = ch
	s := f.snap
	s.Mode = sveltos.ModeWatch
	s.WatchState = "connected"
	s.Context = f.ctxName
	f.mu.Unlock()
	ch <- k8s.WatchUpdate{Snapshot: filterSnap(s, namespace)}
	go func() {
		<-ctx.Done()
		close(ch)
	}()
	return ch, nil
}

func (f *fakeClient) pushWatch(snap sveltos.Snapshot) {
	f.mu.Lock()
	ch := f.watchCh
	f.mu.Unlock()
	if ch != nil {
		ch <- k8s.WatchUpdate{Snapshot: snap}
	}
}

func (f *fakeClient) Redeploy(_ context.Context, kind, namespace, name string) error {
	f.record("Redeploy:" + kind + "/" + namespace + "/" + name)
	return nil
}

func (f *fakeClient) TogglePause(_ context.Context, kind, namespace, name string, pause bool) error {
	mode := "resume"
	if pause {
		mode = "pause"
	}
	f.record("TogglePause:" + mode + ":" + kind + "/" + namespace + "/" + name)
	return nil
}

func (f *fakeClient) ApprovePromotion(_ context.Context, name, stageName string) error {
	f.record("ApprovePromotion:" + name + ":" + stageName)
	return nil
}

func filterSnap(s sveltos.Snapshot, ns string) sveltos.Snapshot {
	if ns == "" {
		return s
	}
	var profs []sveltos.Profile
	for _, p := range s.Profiles {
		if p.IsClusterScoped() || p.Namespace == ns {
			profs = append(profs, p)
		}
	}
	var sums []sveltos.ClusterSummary
	for _, cs := range s.Summaries {
		if cs.Namespace == ns {
			sums = append(sums, cs)
		}
	}
	var cls []sveltos.ManagedCluster
	for _, c := range s.Clusters {
		if c.Namespace == ns {
			cls = append(cls, c)
		}
	}
	s.Profiles, s.Summaries, s.Clusters = profs, sums, cls
	return s
}

// driver runs App commands synchronously one by one, matching tuig's deterministic test harness.
type driver struct {
	t   *testing.T
	app *App
	fc  *fakeClient
}

func startApp(t *testing.T, opts Options, fc *fakeClient) *driver {
	t.Helper()
	oldFrame, oldWheel := frameEvery, wheelEvery
	frameEvery, wheelEvery = 0, 0
	oldCopy := copyText
	copyText = func(string) error { return nil }
	t.Cleanup(func() {
		frameEvery, wheelEvery = oldFrame, oldWheel
		copyText = oldCopy
	})
	if opts.Client == nil {
		opts.Client = fc
	}
	app := New(opts)
	t.Cleanup(app.Close)
	d := &driver{t: t, app: app, fc: fc}
	d.step(tea.WindowSizeMsg{Width: 160, Height: 48})
	d.drain(app.Init())
	return d
}

func (d *driver) step(msg tea.Msg) {
	d.t.Helper()
	_, cmd := d.app.Update(msg)
	d.drain(cmd)
}

func (d *driver) drain(cmd tea.Cmd) {
	d.t.Helper()
	if cmd == nil {
		return
	}
	queue := []tea.Cmd{cmd}
	for steps := 0; len(queue) > 0 && steps < 64; steps++ {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		// Run cmd with a short timeout so blocking watch waits do not hang synchronous tests.
		ch := make(chan tea.Msg, 1)
		go func() { ch <- c() }()
		var msg tea.Msg
		select {
		case msg = <-ch:
		case <-time.After(150 * time.Millisecond):
			// Blocking waitWatchEvent waiting for future events: stop draining this branch.
			continue
		}
		if msg == nil {
			continue
		}
		if batch, ok := msg.(tea.BatchMsg); ok {
			queue = append(queue, batch...)
			continue
		}
		if _, isQuit := msg.(tea.QuitMsg); isQuit {
			return
		}
		_, next := d.app.Update(msg)
		if next != nil {
			queue = append(queue, next)
		}
	}
}

func (d *driver) press(k string) {
	d.t.Helper()
	switch k {
	case "tab":
		d.step(tea.KeyPressMsg{Code: tea.KeyTab})
	case "shift+tab":
		d.step(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	case "enter":
		d.step(tea.KeyPressMsg{Code: tea.KeyEnter})
	case "esc":
		d.step(tea.KeyPressMsg{Code: tea.KeyEscape})
	case "backspace":
		d.step(tea.KeyPressMsg{Code: tea.KeyBackspace})
	case "ctrl+c":
		d.step(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	case "ctrl+d":
		d.step(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	case "ctrl+u":
		d.step(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	case "ctrl+s":
		d.step(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	default:
		for _, r := range k {
			d.step(tea.KeyPressMsg{Code: r, Text: string(r)})
		}
	}
}

func (d *driver) plainView() string {
	return ansi.Strip(d.app.View().Content)
}

func TestTabsWatchPullAndDiagnostics(t *testing.T) {
	snap := sveltos.DemoSnapshot("mgmt-eu", sveltos.ModeWatch)
	fc := newFakeClient(snap)
	d := startApp(t, Options{IsDark: true, Mode: sveltos.ModeWatch, PollInterval: 0}, fc)

	v := d.plainView()
	for _, want := range []string{"svtui", "WATCH", "Profiles", "Summaries", "Clusters", "Promotions", "Topology", "Reports", "cert-manager-stack"} {
		if !strings.Contains(v, want) {
			t.Fatalf("expected %q in initial view, got:\n%s", want, v)
		}
	}

	// Toggle split peek preview on Profiles tab.
	d.press("d")
	v = d.plainView()
	if !strings.Contains(v, "Preview") && !strings.Contains(v, "base-cni-cilium") {
		t.Fatalf("expected peek preview content after pressing d, got:\n%s", v)
	}
	d.press("d")

	// Toggle Watch -> Pull mode and back.
	d.press("m")
	if d.app.env.mode != sveltos.ModePull {
		t.Fatalf("expected ModePull after pressing m, got %v", d.app.env.mode)
	}
	if !strings.Contains(d.plainView(), "PULL") {
		t.Fatalf("expected PULL badge in header")
	}
	d.press("m")
	if d.app.env.mode != sveltos.ModeWatch {
		t.Fatalf("expected ModeWatch after pressing m again, got %v", d.app.env.mode)
	}

	// Switch tabs with tab, 2gt, and navigate to Topology DAG tab (tab 5).
	d.press("2gt")
	v = d.plainView()
	if !strings.Contains(v, "ingress-gateway → prod/eu-west-1") || !strings.Contains(v, "6 summaries") {
		t.Fatalf("expected Summaries tab with failing summary first after 2gt, got:\n%s", v)
	}
	d.press("5gt")
	v = d.plainView()
	if !strings.Contains(v, "Fleet") && !strings.Contains(v, "Topology") {
		t.Fatalf("expected Topology tab after 5gt, got:\n%s", v)
	}
	if !strings.Contains(v, "╭") && !strings.Contains(v, "┏") {
		t.Fatalf("expected DAG box borders in Topology tab, got:\n%s", v)
	}

	// Toggle clusters in Topology DAG.
	d.press("t")
	if !strings.Contains(d.plainView(), "Profiles") {
		t.Fatalf("expected Topology DAG to render after toggling clusters")
	}
}

func TestProfileSummaryPromotionDetailDAGAndActions(t *testing.T) {
	snap := sveltos.DemoSnapshot("mgmt-eu", sveltos.ModeWatch)
	fc := newFakeClient(snap)
	d := startApp(t, Options{IsDark: true, Mode: sveltos.ModeWatch}, fc)

	// Filter to errors only (e) -> failing profiles stay visible.
	d.press("e")
	v := d.plainView()
	if !strings.Contains(v, "ERRORS") {
		t.Fatalf("expected ERRORS badge in header")
	}
	if !strings.Contains(v, "cert-manager-stack") && !strings.Contains(v, "ingress-gateway") {
		t.Fatalf("expected failing profiles when errorsOnly is active, got:\n%s", v)
	}

	// Open Profile detail (enter).
	d.press("enter")
	v = d.plainView()
	if !strings.Contains(v, "Diagnostics & Failures") {
		t.Fatalf("expected diagnostics banner on failing profile detail, got:\n%s", v)
	}

	// Switch to Workflow DAG mode (f).
	d.press("f")
	v = d.plainView()
	if !strings.Contains(v, "╭") && !strings.Contains(v, "┏") {
		t.Fatalf("expected profile workflow DAG boxes after pressing f, got:\n%s", v)
	}
	// Move inside DAG with l/h/j/k.
	d.press("l")
	d.press("j")
	d.press("h")

	// Toggle Raw YAML view (Y).
	d.press("Y")
	if !strings.Contains(d.plainView(), "apiVersion:") {
		t.Fatalf("expected raw YAML after pressing Y")
	}
	d.press("Y")

	// Trigger Redeploy (r) -> confirm (y).
	d.press("r")
	if d.app.confirm == nil {
		t.Fatalf("expected confirmation dialog on redeploy")
	}
	d.press("y")
	foundRedeploy := false
	for _, c := range fc.callLog() {
		if strings.HasPrefix(c, "Redeploy:") {
			foundRedeploy = true
		}
	}
	if !foundRedeploy {
		t.Fatalf("expected Redeploy call on client, calls=%v", fc.callLog())
	}

	// Jump to failing ClusterSummary (s) from Profile detail!
	d.press("s")
	v = d.plainView()
	if !strings.Contains(v, "Feature") && !strings.Contains(v, "ClusterSummary") {
		t.Fatalf("expected ClusterSummary detail after pressing s, got:\n%s", v)
	}
	// Open ClusterSummary Reconciliation Pipeline DAG (f).
	d.press("f")
	v = d.plainView()
	if !strings.Contains(v, "╭") && !strings.Contains(v, "┏") {
		t.Fatalf("expected ClusterSummary DAG boxes after pressing f")
	}

	// Back to Home, turn off errors filter, open Promotions tab (4gt).
	// Row 1 is the failed promotion (security-policies-q1); move down with j to row 2 (platform-mesh-rollout, awaiting manual approval).
	d.press("q")
	d.press("q")
	d.press("e")
	d.press("4gt")
	d.press("j")
	d.press("enter")
	v = d.plainView()
	if !strings.Contains(v, "platform-mesh-rollout") {
		t.Fatalf("expected ClusterPromotion detail, got:\n%s", v)
	}
	d.press("f")
	if !strings.Contains(d.plainView(), "staging") {
		t.Fatalf("expected promotion stages in Promotion DAG")
	}
	d.press("f")
	d.press("a")
	if d.app.confirm == nil {
		t.Fatalf("expected confirm prompt for manual promotion approval")
	}
	d.press("y")
	foundApprove := false
	for _, c := range fc.callLog() {
		if strings.HasPrefix(c, "ApprovePromotion:platform-mesh-rollout:staging") {
			foundApprove = true
		}
	}
	if !foundApprove {
		t.Fatalf("expected ApprovePromotion call, got %v", fc.callLog())
	}
}

func TestNamespaceContextAndCommandLine(t *testing.T) {
	snap := sveltos.DemoSnapshot("mgmt-eu", sveltos.ModeWatch)
	fc := newFakeClient(snap)
	d := startApp(t, Options{IsDark: true, Mode: sveltos.ModeWatch}, fc)

	// Switch namespace via :ns prod command.
	d.press(":")
	d.press("ns prod")
	d.press("enter")
	if d.app.env.namespace != "prod" {
		t.Fatalf("expected namespace prod, got %q", d.app.env.namespace)
	}
	if !strings.Contains(d.plainView(), "ns:prod") {
		t.Fatalf("expected ns:prod in header")
	}

	// Reset to all namespaces with 0.
	d.press("0")
	if d.app.env.namespace != "" {
		t.Fatalf("expected all namespaces after 0, got %q", d.app.env.namespace)
	}

	// Open Namespace picker overlay with N, type staging, press enter.
	d.press("N")
	if d.app.picker == nil {
		t.Fatalf("expected namespace picker to open on N")
	}
	d.press("staging")
	d.press("enter")
	if d.app.env.namespace != "staging" {
		t.Fatalf("expected namespace staging from picker, got %q", d.app.env.namespace)
	}

	// Open Context picker with C, select mgmt-b.
	d.press("C")
	if d.app.picker == nil {
		t.Fatalf("expected context picker to open on C")
	}
	d.press("mgmt-b")
	d.press("enter")
	if fc.Context() != "mgmt-b" {
		t.Fatalf("expected switched context mgmt-b, got %q", fc.Context())
	}

	// Help overlay (?) opens and closes on any key.
	d.press("?")
	if !d.app.helpOpen || !strings.Contains(d.plainView(), "svtui Keys") {
		t.Fatalf("expected help box on ?")
	}
	d.press("esc")
	if d.app.helpOpen {
		t.Fatalf("expected help box closed on esc")
	}

	// Switch sync mode via :pull and :watch.
	d.press(":")
	d.press("pull")
	d.press("enter")
	if d.app.env.mode != sveltos.ModePull {
		t.Fatalf("expected pull mode via :pull")
	}
	d.press(":")
	d.press("watch")
	d.press("enter")
	if d.app.env.mode != sveltos.ModeWatch {
		t.Fatalf("expected watch mode via :watch")
	}
}

func TestNoEscapeReachesTheTerminal(t *testing.T) {
	// Poison every user/cluster-controlled string with hostile OSC/CSI/bidi escapes (tuig security pattern).
	poison := "\x1b]52;c;ZXZpbA==\x07" + string(rune(0x202e)) + "evil-payload"
	snap := sveltos.DemoSnapshot("ctx-"+poison, sveltos.ModeWatch)
	snap.Profiles[0].Name = "prof-" + poison
	snap.Profiles[1].FailedClusters[0].FailureMessage = "fail-" + poison
	snap.Summaries[3].FeatureSummaries[0].FailureMessage = "sumfail-" + poison
	snap.Clusters[2].FailureMessage = "clfail-" + poison
	snap.Promotions[1].Stages[1].FailureMessage = "promofail-" + poison

	fc := newFakeClient(snap)
	d := startApp(t, Options{IsDark: true, Mode: sveltos.ModeWatch}, fc)

	checkClean := func(label string) {
		raw := d.app.View().Content
		if strings.Contains(raw, "\x1b]52") || strings.Contains(raw, "ZXZpbA==") || strings.ContainsRune(raw, 0x202e) {
			t.Fatalf("hostile escape sequence leaked in %s view", label)
		}
	}

	checkClean("Profiles tab")
	d.press("d")
	checkClean("Profiles peek")
	d.press("enter")
	checkClean("Profile detail")
	d.press("f")
	checkClean("Profile DAG")
	d.press("q")
	d.press("2gt")
	checkClean("Summaries tab")
	d.press("enter")
	checkClean("Summary detail")
	d.press("f")
	checkClean("Summary DAG")
	d.press("q")
	d.press("3gt")
	checkClean("Clusters tab")
	d.press("4gt")
	checkClean("Promotions tab")
	d.press("5gt")
	checkClean("Topology tab")
}

func TestCellsMatchesAnsiWidth(t *testing.T) {
	// Verify every rune accepted by simple() matches ansi.StringWidth exactly (width == 1).
	for r := rune(0x20); r <= 0x28ff; r++ {
		s := string(r)
		if simple(s, 0) > 0 {
			if got := ansi.StringWidth(s); got != 1 {
				t.Fatalf("simple() fast-pathed rune U+%04X (%q) whose ansi.StringWidth is %d, want 1", r, s, got)
			}
		}
	}
}

type fakeUpdater struct {
	rel       *update.Release
	err       error
	installed string
	checks    int
	installs  int
}

func (f *fakeUpdater) Check(context.Context) (*update.Release, error) {
	f.checks++
	return f.rel, f.err
}

func (f *fakeUpdater) Install(_ context.Context, rel update.Release) (string, error) {
	f.installs++
	if f.err != nil {
		return "", f.err
	}
	return f.installed, nil
}

func TestAutoUpdatePromptAndInstall(t *testing.T) {
	oldUpdateEvery := updateEvery
	updateEvery = 0
	t.Cleanup(func() { updateEvery = oldUpdateEvery })

	snap := sveltos.DemoSnapshot("mgmt-eu", sveltos.ModeWatch)
	fc := newFakeClient(snap)
	fu := &fakeUpdater{
		rel: &update.Release{
			Version: "v0.2.0",
			Binary:  "svtui",
		},
		installed: "/usr/local/bin/svtui",
	}

	oldFrame, oldWheel := frameEvery, wheelEvery
	frameEvery, wheelEvery = 0, 0
	t.Cleanup(func() { frameEvery, wheelEvery = oldFrame, oldWheel })

	app := New(Options{Client: fc, IsDark: true, Mode: sveltos.ModeWatch})
	app.WithUpdater(context.Background(), fu)
	t.Cleanup(app.Close)
	d := &driver{t: t, app: app, fc: fc}
	d.step(tea.WindowSizeMsg{Width: 160, Height: 48})
	d.drain(app.Init())

	if fu.checks != 1 {
		t.Fatalf("expected 1 startup update check, got %d", fu.checks)
	}
	v := d.plainView()
	if !strings.Contains(v, "svtui v0.2.0 is available") || !strings.Contains(v, "press u to update and restart") {
		t.Fatalf("expected update notice in footer, got:\n%s", v)
	}

	// Press u to download, verify, install, and quit ready to restart.
	d.press("u")
	if fu.installs != 1 {
		t.Fatalf("expected 1 Install call on u, got %d", fu.installs)
	}
	if app.RestartPath() != "/usr/local/bin/svtui" {
		t.Fatalf("expected RestartPath /usr/local/bin/svtui, got %q", app.RestartPath())
	}
}

func TestNoLineOverflowAndSelectCopyMode(t *testing.T) {
	snap := sveltos.DemoSnapshot("mgmt-eu", sveltos.ModeWatch)
	fc := newFakeClient(snap)
	d := startApp(t, Options{IsDark: true, Mode: sveltos.ModeWatch}, fc)

	// Default mode allows native terminal text drag-select & copy.
	if got := d.app.View().MouseMode; got != tea.MouseModeNone {
		t.Fatalf("expected default MouseModeNone for drag-to-select text, got %v", got)
	}
	d.press("v")
	if got := d.app.View().MouseMode; got != tea.MouseModeCellMotion {
		t.Fatalf("expected MouseModeCellMotion after pressing v, got %v", got)
	}
	d.press("v")
	if got := d.app.View().MouseMode; got != tea.MouseModeNone {
		t.Fatalf("expected MouseModeNone after pressing v again, got %v", got)
	}
	d.press(":")
	d.press("mouse")
	d.press("enter")
	if got := d.app.View().MouseMode; got != tea.MouseModeCellMotion {
		t.Fatalf("expected MouseModeCellMotion after :mouse, got %v", got)
	}
	d.press("v")

	for _, sz := range [][2]int{{160, 48}, {96, 30}} {
		w, h := sz[0], sz[1]
		d.step(tea.WindowSizeMsg{Width: w, Height: h})
		check := func(name string) {
			t.Helper()
			content := d.app.View().Content
			lines := strings.Split(content, "\n")
			if len(lines) > h {
				t.Fatalf("[%dx%d] %s: rendered %d lines, exceeds terminal height %d", w, h, name, len(lines), h)
			}
			for i, line := range lines {
				if lw := ansi.StringWidth(line); lw > w {
					t.Fatalf("[%dx%d] %s: line %d width %d exceeds %d: %q", w, h, name, i+1, lw, w, ansi.Strip(line))
				}
			}
		}
		check("profiles")
		d.press("d")
		check("profiles-peek")
		d.press("d")
		d.press("enter")
		check("profile-detail")
		d.press("f")
		check("profile-dag")
		d.press("f")
		d.press("s")
		check("summary-detail")
		d.press("f")
		check("summary-dag")
		d.press("q")
		d.press("q")
		d.press("2gt")
		check("summaries")
		d.press("3gt")
		check("clusters")
		d.press("enter")
		check("cluster-detail")
		d.press("q")
		d.press("4gt")
		check("promotions")
		d.press("enter")
		check("promotion-detail")
		d.press("q")
		d.press("5gt")
		check("topology")
		d.press("6gt")
		check("reports")
		d.press("N")
		check("ns-picker")
		d.press("esc")
		d.press("?")
		check("help")
		d.press("esc")
		d.press("1gt")
	}

	// Verify last-used context callback and default context pinning (ctrl+s in C picker + :default-ctx).
	var switchedTo []string
	var pinnedDefault string
	d2 := startApp(t, Options{
		IsDark: true,
		Mode:   sveltos.ModeWatch,
		OnContextSwitch: func(name string) {
			switchedTo = append(switchedTo, name)
		},
		OnSetDefaultContext: func(name string) error {
			pinnedDefault = name
			return nil
		},
	}, newFakeClient(sveltos.DemoSnapshot("mgmt-eu", sveltos.ModeWatch)))

	// Pin via :default-ctx (uses current context).
	d2.press(":")
	d2.press("default-ctx")
	d2.press("enter")
	if pinnedDefault != "mgmt-eu" {
		t.Fatalf("expected :default-ctx to pin mgmt-eu, got %q", pinnedDefault)
	}

	// Open C picker, verify default badge renders, press ctrl+s to unpin mgmt-eu, then move to mgmt-b and pin it.
	d2.press("C")
	if !strings.Contains(d2.plainView(), "default") {
		t.Fatalf("expected default badge in context picker")
	}
	d2.press("ctrl+s")
	if pinnedDefault != "" {
		t.Fatalf("expected ctrl+s on pinned context to clear default, got %q", pinnedDefault)
	}

	// Switch to mgmt-b and verify OnContextSwitch recorded it.
	d2.press("C")
	d2.press("mgmt-b")
	d2.press("enter")
	if len(switchedTo) != 1 || switchedTo[0] != "mgmt-b" {
		t.Fatalf("expected OnContextSwitch([mgmt-b]), got %v", switchedTo)
	}

	// Clear via :default-ctx clear.
	d2.press(":")
	d2.press("default-ctx mgmt-b")
	d2.press("enter")
	if pinnedDefault != "mgmt-b" {
		t.Fatalf("expected :default-ctx mgmt-b to pin mgmt-b, got %q", pinnedDefault)
	}
	d2.press(":")
	d2.press("default-ctx clear")
	d2.press("enter")
	if pinnedDefault != "" {
		t.Fatalf("expected :default-ctx clear to clear default, got %q", pinnedDefault)
	}
}
