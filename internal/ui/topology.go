package ui

import (
	"fmt"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
)

var (
	keyTopoToggle = key.NewBinding(key.WithKeys("t"), key.WithHelp("t", "toggle clusters"))
)

// topologyScreen displays the interactive fleet-wide Sveltos Profile & Cluster DAG.
type topologyScreen struct {
	env           *env
	dag           *dagView
	showClusters  bool
	width, height int
}

var (
	_ screen   = (*topologyScreen)(nil)
	_ animator = (*topologyScreen)(nil)
	_ syncable = (*topologyScreen)(nil)
)

func newTopologyScreen(e *env) *topologyScreen {
	t := &topologyScreen{
		env:          e,
		showClusters: true,
	}
	nodes, edges := buildFleetDAGWithClusters(e, t.showClusters)
	t.dag = newDagView(t.dagTitle(), nodes, edges)
	return t
}

func (t *topologyScreen) dagTitle() string {
	if t.showClusters {
		return "Fleet Topology · Profiles + Clusters"
	}
	return "Fleet Topology · Profiles Only"
}

func (t *topologyScreen) rebuild() {
	nodes, edges := buildFleetDAGWithClusters(t.env, t.showClusters)
	t.dag.title = t.dagTitle()
	t.dag.setData(nodes, edges)
}

func (t *topologyScreen) Init() tea.Cmd { return nil }

func (t *topologyScreen) onSnapshot() {
	t.rebuild()
}

func (t *topologyScreen) animating() bool {
	return t.env.loaded && t.dag.animating()
}

func (t *topologyScreen) SetSize(width, height int) {
	t.width = width
	t.height = height
	t.dag.setSize(width, height)
}

func (t *topologyScreen) Title() string { return "Topology" }

func (t *topologyScreen) Status() string {
	mode := "profiles+clusters"
	if !t.showClusters {
		mode = "profiles only"
	}
	return fmt.Sprintf("%d nodes · %d edges · %s", len(t.dag.nodes), len(t.dag.edges), mode)
}

func (t *topologyScreen) Typing() bool { return false }

func (t *topologyScreen) Keys() []key.Binding {
	return append(t.dag.Keys(), keyTopoToggle)
}

func (t *topologyScreen) Help() []key.Binding {
	return append(t.dag.Help(), keyTopoToggle)
}

func (t *topologyScreen) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case frameMsg:
		t.dag.tick()
		return nil
	case tea.KeyPressMsg:
		if msg.String() == "t" {
			t.showClusters = !t.showClusters
			t.rebuild()
			if t.showClusters {
				return info("Topology: showing Profiles + Clusters")
			}
			return info("Topology: showing Profiles only")
		}
		if cmd, handled := t.dag.handleKey(msg, t.env.count); handled {
			return cmd
		}
	case tea.MouseClickMsg:
		m := msg.Mouse()
		if m.Button == tea.MouseLeft {
			t.dag.handleClick(m.X, m.Y)
		}
	}
	return nil
}

func (t *topologyScreen) View() string {
	if !t.env.loaded {
		return "\n  " + mutedStyle.Render("Loading Sveltos fleet topology…")
	}
	return t.dag.View()
}
