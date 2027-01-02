package ui

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/atotto/clipboard"
	"github.com/charmbracelet/x/ansi"

	"github.com/nilpntr/svtui/internal/k8s"
	"github.com/nilpntr/svtui/internal/sveltos"
	"github.com/nilpntr/svtui/internal/update"
)

// Options configures a new App instance.
type Options struct {
	Client              k8s.Client
	IsDark              bool
	Mode                sveltos.WatchMode
	PollInterval        time.Duration
	Namespace           string // "" means all namespaces
	ReadOnly            bool
	MouseCapture        bool // false by default so native terminal drag-select & copy works immediately
	Status              string
	DefaultContext      string
	OnContextSwitch     func(name string)
	OnSetDefaultContext func(name string) error
}

// env holds shared application state read by screens in Update/View (never mutated in commands).
type env struct {
	client        k8s.Client
	isDark        bool
	readOnly      bool
	mode          sveltos.WatchMode
	pollInterval  time.Duration
	namespace     string // "" = all namespaces
	clusterFilter string // "" = all managed clusters, else ClusterKey
	clusterLabel  string // human-readable label for clusterFilter
	errorsOnly    bool
	snap          sveltos.Snapshot
	idx           *sveltos.SnapshotIndex
	loaded        bool
	syncErr       error
	count         int // vim repeat count while handling a key
}

func (e *env) index() *sveltos.SnapshotIndex {
	if e.idx == nil {
		e.idx = sveltos.BuildIndex(e.snap)
	}
	return e.idx
}

// screen is one page on the navigation stack (tuig architecture).
type screen interface {
	Init() tea.Cmd
	Update(msg tea.Msg) tea.Cmd
	View() string
	SetSize(width, height int)
	Title() string
	Status() string
	Keys() []key.Binding
	Help() []key.Binding
	Typing() bool
}

// animator screens receive frameMsg ticks while animating() is true.
type animator interface {
	animating() bool
}

// revealer screens get notified when they return to the top of the stack.
type revealer interface {
	reveal() tea.Cmd
}

// syncable screens refresh their derived view models whenever snapshot/filters change.
type syncable interface {
	onSnapshot()
}

type (
	navMsg struct {
		s       screen
		replace bool
		by      screen
	}
	statusMsg struct {
		text string
		err  bool
	}
	envelope struct {
		to  screen
		msg tea.Msg
	}
	frameMsg struct{}
	wheelMsg struct{}

	// Sync lifecycle messages
	watchStartedMsg struct {
		gen int
		ch  <-chan k8s.WatchUpdate
		err error
	}
	watchEventMsg struct {
		gen    int
		update k8s.WatchUpdate
		closed bool
	}
	pollTickMsg struct {
		gen int
	}
	fetchResultMsg struct {
		gen  int
		snap sveltos.Snapshot
		err  error
	}
	contextsLoadedMsg struct {
		ctxs []sveltos.ContextInfo
		err  error
	}
	contextSwitchedMsg struct {
		name string
		err  error
	}
	actionDoneMsg struct {
		text string
		err  error
	}
	// Global requests emitted by screens or pickers
	openPickerMsg struct {
		kind pickerKind
		by   screen
	}
	toggleModeMsg     struct{}
	forceRefreshMsg   struct{}
	toggleErrorsMsg   struct{}
	setNamespaceMsg   struct{ ns string }
	setClusterFiltMsg struct{ key, label string }
	switchContextMsg  struct{ name string }
	setDefaultCtxMsg  struct{ name string }
	confirmActionMsg  struct {
		prompt string
		run    func(ctx context.Context) (string, error)
	}
)

// Tunable timers; test harness sets them to zero to keep tests deterministic.
var (
	frameEvery = 100 * time.Millisecond
	wheelEvery = 16 * time.Millisecond
)

func push(s screen) tea.Cmd    { return func() tea.Msg { return navMsg{s: s} } }
func replace(s screen) tea.Cmd { return func() tea.Msg { return navMsg{s: s, replace: true} } }
func pop() tea.Msg             { return navMsg{} }
func info(text string) tea.Cmd { return func() tea.Msg { return statusMsg{text: text} } }
func fail(err error) tea.Cmd {
	return func() tea.Msg { return statusMsg{text: err.Error(), err: true} }
}

func requestPicker(kind pickerKind) tea.Cmd {
	return func() tea.Msg { return openPickerMsg{kind: kind} }
}

func requestConfirm(prompt string, run func(ctx context.Context) (string, error)) tea.Cmd {
	return func() tea.Msg { return confirmActionMsg{prompt: prompt, run: run} }
}

var copyText = clipboard.WriteAll

func yankText(label, content string) tea.Cmd {
	osc := tea.SetClipboard(content)
	local := func() tea.Msg {
		if err := copyText(content); err != nil {
			return statusMsg{text: "Copied " + label + " (terminal clipboard)"}
		}
		return statusMsg{text: "Copied " + label}
	}
	return tea.Batch(osc, local)
}

func quiet(cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		switch msg := cmd().(type) {
		case statusMsg:
			return nil
		case tea.BatchMsg:
			cmds := make(tea.BatchMsg, len(msg))
			for i, c := range msg {
				cmds[i] = quiet(c)
			}
			return cmds
		default:
			return msg
		}
	}
}

var teaPackage = reflect.TypeFor[tea.QuitMsg]().PkgPath()

// from routes messages back to the originating screen; app-level messages pass through.
func from(s screen, cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		switch msg := cmd().(type) {
		case nil:
			return nil
		case tea.BatchMsg:
			cmds := make(tea.BatchMsg, len(msg))
			for i, c := range msg {
				cmds[i] = from(s, c)
			}
			return cmds
		case navMsg:
			msg.by = s
			return msg
		case openPickerMsg:
			msg.by = s
			return msg
		case statusMsg, toggleModeMsg, forceRefreshMsg, toggleErrorsMsg,
			setNamespaceMsg, setClusterFiltMsg, switchContextMsg, setDefaultCtxMsg, confirmActionMsg, actionDoneMsg:
			return msg
		default:
			if reflect.TypeOf(msg).PkgPath() == teaPackage {
				return msg
			}
			return envelope{s, msg}
		}
	}
}

var (
	keyBack        = key.NewBinding(key.WithKeys("q"), key.WithHelp("q", "back"))
	keyQuit        = key.NewBinding(key.WithKeys("q"), key.WithHelp("q", "quit"))
	keyHelp        = key.NewBinding(key.WithKeys("?"), key.WithHelp("?", "help"))
	keyModeToggle  = key.NewBinding(key.WithKeys("m"), key.WithHelp("m", "watch/pull"))
	keyNSPick      = key.NewBinding(key.WithKeys("N"), key.WithHelp("N", "namespace"))
	keyCtxPick     = key.NewBinding(key.WithKeys("C"), key.WithHelp("C", "context"))
	keyClusterFlt  = key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "cluster"))
	keyErrorsOnly  = key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "errors only"))
	keyRefreshNow  = key.NewBinding(key.WithKeys("R"), key.WithHelp("R", "refresh"))
	keyMouseToggle = key.NewBinding(key.WithKeys("v"), key.WithHelp("v", "mouse/select"))
	keyRunCmd      = key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "run"))
	keyCancel      = key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel"))
)

var vimMoves = []key.Binding{
	key.NewBinding(key.WithHelp("j/k", "down/up")),
	key.NewBinding(key.WithHelp("gg/G", "top/bottom")),
	key.NewBinding(key.WithHelp("ctrl+d/u", "half page")),
	key.NewBinding(key.WithHelp("ctrl+f/b", "full page")),
	key.NewBinding(key.WithHelp("5j", "repeat count")),
	key.NewBinding(key.WithHelp(":ns / :ctx", "switch ns or ctx")),
	key.NewBinding(key.WithHelp(":watch/:pull", "switch sync mode")),
	key.NewBinding(key.WithHelp(":q / :qa", "back / quit")),
}

type confirmState struct {
	prompt string
	run    func(ctx context.Context) (string, error)
}

// App is the top-level Bubble Tea model managing the screen stack, vim prefix state,
// overlays (help, command line, namespace/context/cluster picker, confirmations), and Watch/Pull sync.
type App struct {
	env           *env
	stack         []screen
	help          help.Model
	helpOpen      bool
	status        statusMsg
	frame         lipgloss.Style
	width, height int
	shown         [3]int
	keys          string
	command       *textinput.Model
	picker        *pickerOverlay
	confirm       *confirmState
	interrupt     bool
	mouseCapture  bool
	wheel         int
	wheeling      bool
	frameWaiting  bool
	view          tea.View
	reuse         bool

	// Sync state
	syncGen     int
	watchCancel context.CancelFunc
	watchCh     <-chan k8s.WatchUpdate
	fetching    bool

	// Context preference hooks
	defaultContext      string
	onContextSwitch     func(name string)
	onSetDefaultContext func(name string) error

	// Self-update state
	updater        Updater
	updateContext  context.Context
	release        *update.Release
	checking       bool
	updating       bool
	restartPath    string
	updateTimerGen int
}

func New(opts Options) *App {
	setTheme(opts.IsDark)
	if opts.Mode == "" {
		opts.Mode = sveltos.ModeWatch
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = 5 * time.Second
	}
	e := &env{
		client:       opts.Client,
		isDark:       opts.IsDark,
		readOnly:     opts.ReadOnly,
		mode:         opts.Mode,
		pollInterval: opts.PollInterval,
		namespace:    opts.Namespace,
	}
	a := &App{
		env:                 e,
		stack:               []screen{newHome(e)},
		help:                help.New(),
		status:              statusMsg{text: opts.Status},
		mouseCapture:        opts.MouseCapture,
		defaultContext:      opts.DefaultContext,
		onContextSwitch:     opts.OnContextSwitch,
		onSetDefaultContext: opts.OnSetDefaultContext,
	}
	a.help.Styles = help.Styles{
		Ellipsis:       dimStyle,
		ShortKey:       accentStyle,
		ShortDesc:      mutedStyle,
		ShortSeparator: ruleStyle,
	}
	return a
}

// Close cancels active Kubernetes Watch streams cleanly on exit.
func (a *App) Close() {
	if a.watchCancel != nil {
		a.watchCancel()
		a.watchCancel = nil
	}
}

func (a *App) Init() tea.Cmd {
	var cmds []tea.Cmd
	for _, s := range a.stack {
		cmds = append(cmds, from(s, s.Init()))
	}
	cmds = append(cmds, a.startSync(), a.checkUpdates(false))
	return tea.Batch(cmds...)
}

func (a *App) top() screen { return a.stack[len(a.stack)-1] }

func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	a.reuse = false
	before := a.top()
	cmd := a.update(msg)
	if top := a.top(); top != before {
		if r, ok := top.(revealer); ok {
			cmd = tea.Batch(cmd, from(top, r.reveal()))
		}
	}
	a.layout()
	cmd = tea.Batch(cmd, a.planFrame())
	return a, cmd
}

func (a *App) planFrame() tea.Cmd {
	s, ok := a.top().(animator)
	if !ok || !s.animating() || a.frameWaiting || frameEvery <= 0 {
		return nil
	}
	a.frameWaiting = true
	return tea.Tick(frameEvery, func(time.Time) tea.Msg { return frameMsg{} })
}

func (a *App) startSync() tea.Cmd {
	if a.watchCancel != nil {
		a.watchCancel()
		a.watchCancel = nil
	}
	a.watchCh = nil
	a.syncGen++
	gen := a.syncGen
	client := a.env.client
	ns := a.env.namespace

	if a.env.mode == sveltos.ModeWatch {
		ctx, cancel := context.WithCancel(context.Background())
		a.watchCancel = cancel
		return func() tea.Msg {
			ch, err := client.Watch(ctx, ns)
			return watchStartedMsg{gen: gen, ch: ch, err: err}
		}
	}

	// Pull / Poll mode
	a.fetching = true
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		snap, err := client.Fetch(ctx, ns)
		return fetchResultMsg{gen: gen, snap: snap, err: err}
	}
}

func waitWatchEvent(gen int, ch <-chan k8s.WatchUpdate) tea.Cmd {
	return func() tea.Msg {
		upd, ok := <-ch
		if !ok {
			return watchEventMsg{gen: gen, closed: true}
		}
		return watchEventMsg{gen: gen, update: upd}
	}
}

func (a *App) schedulePoll(gen int) tea.Cmd {
	if a.env.mode != sveltos.ModePull || a.env.pollInterval <= 0 {
		return nil
	}
	d := a.env.pollInterval
	return tea.Tick(d, func(time.Time) tea.Msg { return pollTickMsg{gen: gen} })
}

func (a *App) applySnapshot(snap sveltos.Snapshot) {
	a.env.snap = snap
	a.env.idx = sveltos.BuildIndex(snap)
	a.env.loaded = true
	a.env.syncErr = nil
	for _, s := range a.stack {
		if sy, ok := s.(syncable); ok {
			sy.onSnapshot()
		}
	}
}

func (a *App) notifyScreens() {
	for _, s := range a.stack {
		if sy, ok := s.(syncable); ok {
			sy.onSnapshot()
		}
	}
}

func (a *App) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case wheelMsg:
		return a.scroll()
	case updateTickMsg:
		if msg.gen != a.updateTimerGen {
			return nil
		}
		return a.checkUpdates(false)
	case updateCheckMsg:
		a.checking = false
		var cmds []tea.Cmd
		if msg.err == nil {
			a.release = msg.release
			if msg.manual && msg.release == nil {
				cmds = append(cmds, info("svtui is up to date"))
			} else if msg.manual {
				cmds = append(cmds, info("svtui "+msg.release.Version+" is available; press u to update and restart"))
			}
		} else if msg.manual {
			cmds = append(cmds, fail(fmt.Errorf("check for updates: %w", msg.err)))
		}
		if updateEvery > 0 {
			a.updateTimerGen++
			cmds = append(cmds, updateTick(a.updateTimerGen))
		}
		return tea.Batch(cmds...)
	case updateInstalledMsg:
		a.updating = false
		if msg.err != nil {
			cmds := []tea.Cmd{fail(fmt.Errorf("update svtui: %w", msg.err))}
			if updateEvery > 0 {
				a.updateTimerGen++
				cmds = append(cmds, updateTick(a.updateTimerGen))
			}
			return tea.Batch(cmds...)
		}
		a.restartPath = msg.path
		return tea.Quit
	case tea.WindowSizeMsg:
		a.frame = lipgloss.NewStyle()
		if msg.Width >= 40 && msg.Height >= 10 {
			a.frame = a.frame.Padding(1, 2)
		}
		a.width = msg.Width - a.frame.GetHorizontalPadding()
		a.height = msg.Height - a.frame.GetVerticalPadding()
		a.help.SetWidth(a.width)
		return nil

	case watchStartedMsg:
		if msg.gen != a.syncGen {
			return nil
		}
		if msg.err != nil {
			a.env.syncErr = msg.err
			a.status = statusMsg{text: "Watch error: " + msg.err.Error() + " (press m for Pull mode or R to retry)", err: true}
			return nil
		}
		a.watchCh = msg.ch
		return waitWatchEvent(msg.gen, msg.ch)

	case watchEventMsg:
		if msg.gen != a.syncGen {
			return nil
		}
		if msg.closed {
			a.watchCh = nil
			return nil
		}
		if msg.update.Err != nil {
			a.env.syncErr = msg.update.Err
			a.status = statusMsg{text: "Watch warning: " + msg.update.Err.Error(), err: true}
		} else {
			a.applySnapshot(msg.update.Snapshot)
		}
		if a.watchCh != nil {
			return waitWatchEvent(msg.gen, a.watchCh)
		}
		return nil

	case fetchResultMsg:
		if msg.gen != a.syncGen {
			return nil
		}
		a.fetching = false
		if msg.err != nil {
			a.env.syncErr = msg.err
			a.status = statusMsg{text: "Pull failed: " + msg.err.Error(), err: true}
		} else {
			a.applySnapshot(msg.snap)
		}
		return a.schedulePoll(msg.gen)

	case pollTickMsg:
		if msg.gen != a.syncGen || a.env.mode != sveltos.ModePull || a.fetching {
			return nil
		}
		a.fetching = true
		gen := a.syncGen
		client, ns := a.env.client, a.env.namespace
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			snap, err := client.Fetch(ctx, ns)
			return fetchResultMsg{gen: gen, snap: snap, err: err}
		}

	case toggleModeMsg:
		if a.env.mode == sveltos.ModeWatch {
			a.env.mode = sveltos.ModePull
			a.status = statusMsg{text: fmt.Sprintf("Switched to Pull mode (polling every %s, R to pull now)", a.env.pollInterval)}
		} else {
			a.env.mode = sveltos.ModeWatch
			a.status = statusMsg{text: "Switched to live Kubernetes Watch mode"}
		}
		return a.startSync()

	case forceRefreshMsg:
		a.status = statusMsg{text: "Refreshing Sveltos resources…"}
		return a.startSync()

	case toggleErrorsMsg:
		a.env.errorsOnly = !a.env.errorsOnly
		a.notifyScreens()
		if a.env.errorsOnly {
			a.status = statusMsg{text: "Filter: showing only failing/degraded resources (press e to show all)"}
		} else {
			a.status = statusMsg{text: "Filter: showing all resources"}
		}
		return nil

	case setNamespaceMsg:
		a.env.namespace = msg.ns
		label := "all namespaces"
		if msg.ns != "" {
			label = "namespace " + msg.ns
		}
		a.status = statusMsg{text: "Switched to " + label}
		a.notifyScreens()
		return a.startSync()

	case setClusterFiltMsg:
		a.env.clusterFilter = msg.key
		a.env.clusterLabel = msg.label
		if msg.key == "" {
			a.status = statusMsg{text: "Cleared managed cluster filter (showing all clusters)"}
		} else {
			a.status = statusMsg{text: "Scoped to cluster " + msg.label + " (press c to change or clear)"}
		}
		a.notifyScreens()
		return nil

	case openPickerMsg:
		if msg.by != nil && msg.by != a.top() {
			return nil
		}
		return a.openPicker(msg.kind)

	case contextsLoadedMsg:
		if msg.err != nil {
			a.status = statusMsg{text: "List contexts: " + msg.err.Error(), err: true}
			return nil
		}
		a.picker = newContextPicker(a.env.isDark, msg.ctxs, a.defaultContext)
		return a.picker.Init()

	case switchContextMsg:
		client := a.env.client
		name := msg.name
		a.status = statusMsg{text: "Switching kubeconfig context to " + name + "…"}
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			err := client.SwitchContext(ctx, name)
			return contextSwitchedMsg{name: name, err: err}
		}

	case contextSwitchedMsg:
		if msg.err != nil {
			a.status = statusMsg{text: "Context switch failed: " + msg.err.Error(), err: true}
			return nil
		}
		a.env.namespace = ""
		a.env.clusterFilter = ""
		a.env.clusterLabel = ""
		a.env.loaded = false
		a.stack = a.stack[:1]
		a.status = statusMsg{text: "Connected to context " + msg.name}
		a.notifyScreens()
		syncCmd := a.startSync()
		if cb := a.onContextSwitch; cb != nil {
			name := msg.name
			return tea.Batch(syncCmd, func() tea.Msg {
				cb(name)
				return nil
			})
		}
		return syncCmd

	case setDefaultCtxMsg:
		if a.onSetDefaultContext == nil {
			a.status = statusMsg{text: "Default context persistence is disabled in this session", err: true}
			return nil
		}
		if err := a.onSetDefaultContext(msg.name); err != nil {
			a.status = statusMsg{text: "Save default context: " + err.Error(), err: true}
			return nil
		}
		a.defaultContext = msg.name
		if msg.name == "" {
			a.status = statusMsg{text: "Cleared pinned default context (svtui will reopen your last used context)"}
		} else {
			a.status = statusMsg{text: "Pinned " + msg.name + " as default svtui startup context"}
		}
		return nil

	case confirmActionMsg:
		if a.env.readOnly {
			a.status = statusMsg{text: "Read-only mode: mutations are disabled", err: true}
			return nil
		}
		a.confirm = &confirmState{prompt: msg.prompt, run: msg.run}
		return nil

	case actionDoneMsg:
		if msg.err != nil {
			a.status = statusMsg{text: msg.err.Error(), err: true}
			return nil
		}
		a.status = statusMsg{text: msg.text}
		if a.env.mode == sveltos.ModePull {
			return a.startSync()
		}
		return nil

	case navMsg:
		if msg.by != nil && msg.by != a.top() {
			return nil
		}
		switch {
		case msg.s == nil:
			if len(a.stack) > 1 {
				a.stack = a.stack[:len(a.stack)-1]
			}
			return nil
		case msg.replace:
			a.stack[len(a.stack)-1] = msg.s
		default:
			a.stack = append(a.stack, msg.s)
		}
		return from(msg.s, msg.s.Init())

	case statusMsg:
		a.status = msg
		return nil

	case frameMsg:
		a.frameWaiting = false
		if s, ok := a.top().(animator); !ok || !s.animating() {
			return nil
		}

	case envelope:
		for _, s := range a.stack {
			if s == msg.to {
				if s != a.top() {
					return quiet(from(s, s.Update(msg.msg)))
				}
				return from(s, s.Update(msg.msg))
			}
		}
		return nil

	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			if a.interrupt || a.idle() {
				return tea.Quit
			}
			cmd := a.update(tea.KeyPressMsg{Code: tea.KeyEscape})
			a.interrupt = true
			a.status = statusMsg{text: "Press ctrl+c again to quit"}
			return cmd
		}
		if a.updating {
			return nil
		}
		a.interrupt = false
		a.status = statusMsg{}
		switch {
		case a.confirm != nil:
			return a.updateConfirm(msg)
		case a.picker != nil:
			return a.updatePicker(msg)
		case a.helpOpen:
			a.helpOpen = false
			return nil
		case a.command != nil:
			return a.updateCommand(msg)
		case !a.top().Typing():
			return a.vim(msg)
		}

	case tea.PasteMsg:
		if a.picker != nil {
			return a.updatePicker(msg)
		}
		if a.command != nil {
			return a.updateCommand(msg)
		}

	case tea.MouseMsg:
		if a.updating {
			return nil
		}
		return a.mouse(msg)

	default:
		return nil
	}
	top := a.top()
	return from(top, top.Update(msg))
}

func (a *App) updateConfirm(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "y", "Y", "enter":
		run := a.confirm.run
		a.confirm = nil
		a.status = statusMsg{text: "Applying change…"}
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			text, err := run(ctx)
			return actionDoneMsg{text: text, err: err}
		}
	case "n", "N", "esc", "q":
		a.confirm = nil
		a.status = statusMsg{text: "Cancelled"}
		return nil
	}
	return nil
}

func (a *App) openPicker(kind pickerKind) tea.Cmd {
	switch kind {
	case pickNamespace:
		infos := a.env.index().Namespaces
		a.picker = newNamespacePicker(a.env.isDark, infos, a.env.namespace)
		return a.picker.Init()
	case pickCluster:
		a.picker = newClusterPicker(a.env.isDark, a.env.snap.Clusters, a.env.clusterFilter)
		return a.picker.Init()
	case pickContext:
		client := a.env.client
		return func() tea.Msg {
			ctxs, err := client.Contexts()
			return contextsLoadedMsg{ctxs: ctxs, err: err}
		}
	}
	return nil
}

func (a *App) updatePicker(msg tea.Msg) tea.Cmd {
	cmd, done, result := a.picker.Update(msg)
	if done {
		a.picker = nil
		if result != nil {
			return result
		}
	}
	return cmd
}

func (a *App) vim(msg tea.KeyPressMsg) tea.Cmd {
	k := msg.String()
	switch {
	case k == "esc" && a.keys != "":
		a.keys = ""
		return nil
	case strings.HasSuffix(a.keys, "g"), strings.HasSuffix(a.keys, "z"):
		msg = tea.KeyPressMsg{Text: a.keys[len(a.keys)-1:] + k}
	case len(k) == 1 && ('1' <= k[0] && k[0] <= '9' || k == "0" && a.keys != ""):
		if len(a.keys) < 4 {
			a.keys += k
		}
		return nil
	case k == "g", k == "z":
		a.keys += k
		return nil
	}
	n := 0
	for _, d := range strings.TrimRight(a.keys, "gz") {
		n = n*10 + int(d-'0')
	}
	a.keys = ""
	switch msg.String() {
	case "u":
		return a.installUpdate()
	case "q":
		return a.back()
	case "?":
		a.helpOpen = true
		return nil
	case "m":
		return func() tea.Msg { return toggleModeMsg{} }
	case "N":
		return a.openPicker(pickNamespace)
	case "C":
		return a.openPicker(pickContext)
	case "c":
		return a.openPicker(pickCluster)
	case "e":
		return func() tea.Msg { return toggleErrorsMsg{} }
	case "R":
		return func() tea.Msg { return forceRefreshMsg{} }
	case "v":
		a.mouseCapture = !a.mouseCapture
		if a.mouseCapture {
			return info("Mouse click mode ON (press v to switch back to drag-to-select text)")
		}
		return info("Text select mode ON: drag mouse to highlight & copy text (press v for mouse click)")
	case "0":
		if a.env.namespace != "" {
			return func() tea.Msg { return setNamespaceMsg{ns: ""} }
		}
	case ":":
		in := textinput.New()
		in.Prompt = ":"
		in.SetStyles(inputStyles(a.env.isDark))
		a.command = &in
		return a.command.Focus()
	}
	return a.send(msg, n)
}

func (a *App) send(msg tea.KeyPressMsg, n int) tea.Cmd {
	a.env.count = n
	defer func() { a.env.count = 0 }()
	top := a.top()
	return from(top, top.Update(msg))
}

func (a *App) back() tea.Cmd {
	if len(a.stack) == 1 {
		return tea.Quit
	}
	a.stack = a.stack[:len(a.stack)-1]
	return nil
}

func (a *App) updateCommand(msg tea.Msg) tea.Cmd {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch k.String() {
		case "esc":
			a.command = nil
			return nil
		case "enter":
			c := strings.TrimSpace(a.command.Value())
			a.command = nil
			return a.runCommand(c)
		case "backspace":
			if a.command.Value() == "" {
				a.command = nil
				return nil
			}
		}
	}
	var cmd tea.Cmd
	*a.command, cmd = a.command.Update(msg)
	return cmd
}

func (a *App) runCommand(c string) tea.Cmd {
	fields := strings.Fields(c)
	if len(fields) == 0 {
		return nil
	}
	switch fields[0] {
	case "q", "q!", "wq", "x":
		return a.back()
	case "qa", "qa!", "wqa", "xa":
		return tea.Quit
	case "h", "help":
		a.helpOpen = true
		return nil
	case "$":
		return a.send(tea.KeyPressMsg{Text: "G"}, 0)
	case "watch":
		if a.env.mode == sveltos.ModeWatch {
			return info("Already in Watch mode")
		}
		return func() tea.Msg { return toggleModeMsg{} }
	case "pull", "poll":
		if a.env.mode == sveltos.ModePull {
			return info("Already in Pull mode")
		}
		return func() tea.Msg { return toggleModeMsg{} }
	case "mode":
		if len(fields) == 2 && (fields[1] == "watch" || fields[1] == "pull" || fields[1] == "poll") {
			want := sveltos.ModeWatch
			if fields[1] != "watch" {
				want = sveltos.ModePull
			}
			if a.env.mode != want {
				return func() tea.Msg { return toggleModeMsg{} }
			}
			return info("Already in " + string(want) + " mode")
		}
		return func() tea.Msg { return toggleModeMsg{} }
	case "interval":
		if len(fields) != 2 {
			return fail(fmt.Errorf("usage: :interval 5s"))
		}
		d, err := time.ParseDuration(fields[1])
		if err != nil || d < time.Second {
			return fail(fmt.Errorf("interval must be a duration >= 1s (e.g. 5s)"))
		}
		a.env.pollInterval = d
		if a.env.mode == sveltos.ModePull {
			return tea.Batch(info("Pull interval set to "+d.String()), a.startSync())
		}
		return info("Pull interval set to " + d.String())
	case "ns", "namespace":
		if len(fields) == 1 {
			return a.openPicker(pickNamespace)
		}
		ns := fields[1]
		if ns == "all" || ns == "*" || ns == "-" {
			ns = ""
		}
		return func() tea.Msg { return setNamespaceMsg{ns: ns} }
	case "ctx", "context":
		if len(fields) == 1 {
			return a.openPicker(pickContext)
		}
		return func() tea.Msg { return switchContextMsg{name: fields[1]} }
	case "default-ctx", "default-context":
		target := a.env.client.Context()
		if len(fields) >= 2 {
			switch fields[1] {
			case "clear", "none", "-":
				target = ""
			default:
				target = fields[1]
			}
		}
		return func() tea.Msg { return setDefaultCtxMsg{name: target} }
	case "cluster":
		if len(fields) == 1 {
			return a.openPicker(pickCluster)
		}
		if fields[1] == "all" || fields[1] == "*" || fields[1] == "-" {
			return func() tea.Msg { return setClusterFiltMsg{} }
		}
		for _, cl := range a.env.snap.Clusters {
			if cl.Name == fields[1] || cl.Short() == fields[1] {
				return func() tea.Msg { return setClusterFiltMsg{key: cl.Key(), label: cl.Short()} }
			}
		}
		return fail(fmt.Errorf("cluster %q not found", fields[1]))
	case "errors", "err":
		return func() tea.Msg { return toggleErrorsMsg{} }
	case "refresh", "r":
		return func() tea.Msg { return forceRefreshMsg{} }
	case "mouse":
		a.mouseCapture = !a.mouseCapture
		if a.mouseCapture {
			return info("Mouse click mode ON (press v or :mouse to return to text select)")
		}
		return info("Text select mode ON: drag mouse to highlight & copy text")
	case "update":
		return a.installUpdate()
	}

	n, err := strconv.Atoi(c)
	switch {
	case err != nil:
		return fail(fmt.Errorf("unknown command: %s", c))
	case c[0] == '+':
		return a.send(tea.KeyPressMsg{Text: "j"}, min(n, 9999))
	case c[0] == '-':
		return a.send(tea.KeyPressMsg{Text: "k"}, min(-n, 9999))
	case n == 0:
		return a.send(tea.KeyPressMsg{Text: "gg"}, 0)
	}
	return a.send(tea.KeyPressMsg{Text: "G"}, min(n, 9999))
}

func (a *App) idle() bool {
	return !a.helpOpen && a.command == nil && a.picker == nil && a.confirm == nil && a.keys == "" && !a.top().Typing()
}

func (a *App) layout() {
	headerH := 1
	if a.height >= 24 {
		headerH = 3
	} else if a.height >= 20 {
		headerH = 2
	}
	footerH := 2
	if a.release != nil {
		footerH = 3
	}
	h := max(a.height-headerH-footerH, 0)
	a.top().SetSize(a.width, h)
	if a.picker != nil {
		a.picker.setSize(a.width, h)
	}
}

func (a *App) contentHeight(header, footer string) int {
	return max(a.height-lipgloss.Height(header)-lipgloss.Height(footer), 0)
}

func (a *App) syncBadge() string {
	if a.env.mode == sveltos.ModeWatch {
		switch a.env.snap.WatchState {
		case "reconnecting":
			return badge("◌ WATCH", cWarn)
		case "disconnected":
			return badge("✗ WATCH", cCrit)
		default:
			return badge("● WATCH", cOK)
		}
	}
	return badge("↻ PULL "+a.env.pollInterval.String(), cAccent)
}

func (a *App) header() string {
	var crumb string
	for _, s := range a.stack[:len(a.stack)-1] {
		crumb += clean(s.Title()) + " › "
	}
	boatTop, boatBottom := sveltosBoatLines()
	showBoat := a.height >= 24
	logo := badge("svtui", cAccent)
	if showBoat {
		logo = boatTop + logo
	} else {
		logo = barStyle.Render(" ") + sveltosBoatInline() + barStyle.Render(" ") + logo
	}
	ctxName := flat(a.env.client.Context())
	if ctxName == "" {
		ctxName = "default"
	}
	nsLabel := "all"
	if a.env.namespace != "" {
		nsLabel = flat(a.env.namespace)
	}
	scope := " " + on(barStyle, accentStyle, "ctx:"+ctxName) + barStyle.Render(" ") + on(barStyle, infoStyle, "ns:"+nsLabel)
	if a.env.clusterLabel != "" {
		scope += barStyle.Render(" ") + badge("cluster:"+flat(a.env.clusterLabel), cDone)
	}
	if a.env.errorsOnly {
		scope += barStyle.Render(" ") + badge("ERRORS", cCrit)
	}
	if a.mouseCapture {
		scope += barStyle.Render(" ") + badge("MOUSE", cInk3)
	}

	modeBadge := a.syncBadge()
	statusRight := a.top().Status()
	right := barStyle.Render(" ") + modeBadge
	if statusRight != "" {
		right = barStyle.Render(" "+clean(statusRight)+" ") + modeBadge
	}

	title := clean(a.top().Title())
	left := logo + scope + barStyle.Render(" · "+crumb) + on(barStyle, boldStyle, title)
	if a.width > 0 && cells(left)+cells(right) > a.width {
		// Keep ctx and ns visible by truncating the screen title first, so spatial context stays clear.
		prefix := logo + scope + barStyle.Render(" · ")
		availTitle := a.width - cells(prefix) - cells(right)
		if availTitle >= 12 {
			left = prefix + on(barStyle, boldStyle, ansi.Truncate(title, availTitle, "…"))
		} else {
			left = logo + barStyle.Render(" ") + on(barStyle, boldStyle, ansi.Truncate(title, max(a.width-cells(logo)-cells(modeBadge)-2, 8), "…"))
			if cells(left)+cells(right) > a.width {
				right = modeBadge
			}
		}
	}
	bar := fill(left, a.width-cells(right)) + right
	switch {
	case showBoat:
		bar += "\n" + boatBottom + "\n"
	case a.height >= 20:
		bar += "\n"
	}
	return bar
}

func (a *App) helpBox(height int) string {
	back := keyBack
	if len(a.stack) == 1 {
		back = keyQuit
	}
	formatBinding := func(k key.Binding) (string, bool) {
		h := k.Help()
		if h.Key == "" || (len(k.Keys()) > 0 && !k.Enabled()) {
			return "", false
		}
		return accentStyle.Render(pad(h.Key, 12)) + " " + mutedStyle.Render(h.Desc), true
	}

	section := func(heading string, bindings []key.Binding) []string {
		var rows []string
		for _, k := range bindings {
			if line, ok := formatBinding(k); ok {
				rows = append(rows, line)
			}
		}
		if len(rows) == 0 {
			return nil
		}
		return append([]string{boldStyle.Render(heading)}, rows...)
	}

	switching := []key.Binding{keyNSPick, keyCtxPick, keyClusterFlt, keyErrorsOnly, keyModeToggle, keyMouseToggle, keyRefreshNow}
	if a.updater != nil {
		switching = append(switching, keyUpdate)
	}
	switching = append(switching, back)

	leftCol := slices.Concat(
		section("Switching & Sync", switching),
		[]string{""},
		section("Vim Navigation", vimMoves),
	)
	rightCol := section("Current Screen ("+clean(a.top().Title())+")", a.top().Help())

	maxRows := max(height-boxStyle.GetVerticalFrameSize()-3, 4)
	if len(leftCol) > maxRows {
		leftCol = leftCol[:maxRows]
	}
	if len(rightCol) > maxRows {
		rightCol = rightCol[:maxRows]
	}
	colW := max((a.width-boxStyle.GetHorizontalFrameSize()-5)/2, 24)
	trim := func(lines []string) string {
		out := make([]string, len(lines))
		for i, l := range lines {
			out[i] = ansi.Truncate(l, colW, "…")
		}
		return strings.Join(out, "\n")
	}

	var body string
	if len(rightCol) > 0 && a.width >= 68 {
		body = lipgloss.JoinHorizontal(lipgloss.Top, trim(leftCol), "    ", trim(rightCol))
	} else {
		body = trim(slices.Concat(leftCol, []string{""}, rightCol))
	}
	title := spread(accentStyle.Render("svtui Keys"), dimStyle.Render("Press any key to close"), max(lipgloss.Width(body), 38))
	return boxStyle.Render(title + "\n\n" + body)
}

func (a *App) confirmBox() string {
	body := boldStyle.Render(flat(a.confirm.prompt)) + "\n\n" +
		okStyle.Render("enter/y") + mutedStyle.Render(" confirm   ") +
		errStyle.Render("esc/n") + mutedStyle.Render(" cancel")
	return warnBoxStyle.Padding(1, 3).Render(body)
}

func (a *App) footerKeys() []key.Binding {
	var keys []key.Binding
	switch {
	case a.confirm != nil:
		return []key.Binding{
			key.NewBinding(key.WithKeys("y"), key.WithHelp("y/enter", "confirm")),
			key.NewBinding(key.WithKeys("n"), key.WithHelp("n/esc", "cancel")),
		}
	case a.picker != nil:
		return []key.Binding{
			key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "select")),
			keyCancel,
		}
	case a.command != nil:
		return []key.Binding{keyRunCmd, keyCancel}
	case a.top().Typing():
		return a.top().Keys()
	case len(a.stack) == 1:
		keys = []key.Binding{keyQuit, keyHelp, keyNSPick, keyCtxPick, keyModeToggle, keyErrorsOnly}
	default:
		keys = []key.Binding{keyBack, keyHelp, keyModeToggle}
	}
	if a.updating {
		return nil
	}
	keys = append(keys, a.top().Keys()...)
	if a.release != nil && !a.top().Typing() {
		keys = append([]key.Binding{keyUpdate}, keys...)
	}
	return keys
}

func (a *App) footer() string {
	keys := a.footerKeys()
	style := infoStyle
	if a.status.err {
		style = errStyle
	}
	status := style.Render(flat(a.status.text))
	if a.command != nil {
		status = a.command.View()
	}
	if a.keys != "" {
		status = spread(status, accentStyle.Render(a.keys), a.width)
	}
	footer := status + "\n" + a.help.View(keyMap(keys))
	if notice := a.updateNotice(); notice != "" {
		footer = infoStyle.Render(ansi.Truncate(notice, a.width, "…")) + "\n" + footer
	}
	return footer
}

func (a *App) View() tea.View {
	if a.reuse && a.view.Content != "" {
		return a.view
	}
	header, footer := a.header(), a.footer()
	a.shown = [3]int{lipgloss.Height(header), a.contentHeight(header, footer), lipgloss.Height(footer)}
	lines := strings.Split(header, "\n")
	if h := a.shown[1]; h > 0 {
		body := a.top().View()
		switch {
		case a.confirm != nil:
			body = a.overlay(body, a.confirmBox(), h)
		case a.picker != nil:
			body = a.overlay(body, a.picker.View(), h)
		case a.helpOpen:
			body = a.overlay(body, a.helpBox(h), h)
		}
		rows := strings.Split(body, "\n")
		lines = append(append(lines, rows[:min(h, len(rows))]...), make([]string, max(h-len(rows), 0))...)
	}
	lines = append(lines, strings.Split(footer, "\n")...)
	v := tea.NewView(a.framed(lines))
	v.AltScreen = true
	if a.mouseCapture {
		v.MouseMode = tea.MouseModeCellMotion
	} else {
		v.MouseMode = tea.MouseModeNone
	}
	v.WindowTitle = "svtui · Sveltos TUI"
	a.view = v
	return v
}

func (a *App) framed(lines []string) string {
	widths, widest := make([]int, len(lines)), 0
	for i, l := range lines {
		widths[i] = cells(l)
		if a.width > 0 && widths[i] > a.width {
			lines[i] = ansi.Truncate(l, a.width, "")
			widths[i] = cells(lines[i])
		}
		widest = max(widest, widths[i])
	}
	if a.height > 0 {
		lines = lines[:min(a.height, len(lines))]
	}
	top, right, bottom, left := a.frame.GetPadding()
	blank := strings.Repeat(" ", left+widest+right)
	var b strings.Builder
	b.Grow((len(lines) + top + bottom) * (len(blank) + 64))
	b.WriteString(strings.Repeat(blank+"\n", top))
	for i, l := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(blank[:left] + l + blank[:widest-widths[i]+right])
	}
	b.WriteString(strings.Repeat("\n"+blank, bottom))
	return b.String()
}

func (a *App) overlay(body, box string, h int) string {
	bgLines := strings.Split(body, "\n")
	if len(bgLines) < h {
		extra := make([]string, h-len(bgLines))
		bgLines = append(bgLines, extra...)
	} else if len(bgLines) > h {
		bgLines = bgLines[:h]
	}
	boxLines := strings.Split(box, "\n")
	boxW := 0
	for _, bl := range boxLines {
		if w := cells(bl); w > boxW {
			boxW = w
		}
	}
	x := max((a.width-boxW)/2, 0)
	y := max((h-len(boxLines))/2, 0)
	for i, bl := range boxLines {
		row := y + i
		if row < 0 || row >= h {
			continue
		}
		bg := bgLines[row]
		leftPart := pad(cut(bg, 0, x), x)
		rightStart := x + boxW
		rightPart := ""
		if a.width > rightStart {
			rightPart = cut(bg, rightStart, a.width)
		}
		bgLines[row] = leftPart + "\x1b[0m" + pad(bl, boxW) + "\x1b[0m" + rightPart
	}
	return strings.Join(bgLines, "\n")
}

func (a *App) mouse(msg tea.MouseMsg) tea.Cmd {
	m := msg.Mouse()
	m.X, m.Y = m.X-a.frame.GetPaddingLeft(), m.Y-a.frame.GetPaddingTop()
	top, h := a.shown[0], a.shown[1]
	switch msg.(type) {
	case tea.MouseWheelMsg:
		if a.helpOpen || a.command != nil || a.picker != nil || a.confirm != nil || a.top().Typing() {
			return nil
		}
		switch m.Button {
		case tea.MouseWheelUp:
			a.wheel -= 3
		case tea.MouseWheelDown:
			a.wheel += 3
		default:
			a.reuse = true
			return nil
		}
		if wheelEvery == 0 {
			return a.scroll()
		}
		a.reuse = true
		if a.wheeling {
			return nil
		}
		a.wheeling = true
		return tea.Tick(wheelEvery, func(time.Time) tea.Msg { return wheelMsg{} })
	case tea.MouseClickMsg:
		if a.helpOpen {
			a.helpOpen = false
			return nil
		}
		if m.Button == tea.MouseLeft && a.release != nil && m.Y >= top+h && m.Y < top+h+a.shown[2] {
			// Clicking the update notice banner or the leading "u update" hint triggers the update.
			if m.Y == top+h || (m.Y == top+h+a.shown[2]-1 && m.X < 24) {
				return a.installUpdate()
			}
		}
	}
	if a.helpOpen || a.command != nil || a.picker != nil || a.confirm != nil || m.Y < top || m.Y >= top+h {
		return nil
	}
	s := a.top()
	return from(s, s.Update(below(msg, a.frame.GetPaddingLeft(), a.frame.GetPaddingTop()+top)))
}

func (a *App) scroll() tea.Cmd {
	n := a.wheel
	a.wheel, a.wheeling = 0, false
	if n == 0 || a.helpOpen || a.command != nil || a.picker != nil || a.confirm != nil || a.top().Typing() {
		return nil
	}
	a.keys, a.status, a.interrupt = "", statusMsg{}, false
	k := 'j'
	if n < 0 {
		k, n = 'k', -n
	}
	return a.send(tea.KeyPressMsg{Code: k, Text: string(k)}, n)
}

func below(msg tea.MouseMsg, x, y int) tea.Msg {
	m := msg.Mouse()
	m.X, m.Y = m.X-x, m.Y-y
	switch msg.(type) {
	case tea.MouseClickMsg:
		return tea.MouseClickMsg(m)
	case tea.MouseMotionMsg:
		return tea.MouseMotionMsg(m)
	case tea.MouseReleaseMsg:
		return tea.MouseReleaseMsg(m)
	}
	return tea.MouseWheelMsg(m)
}

type keyMap []key.Binding

func (k keyMap) ShortHelp() []key.Binding  { return k }
func (k keyMap) FullHelp() [][]key.Binding { return nil }
