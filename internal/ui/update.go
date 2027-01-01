package ui

import (
	"context"
	"fmt"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/nilpntr/svtui/internal/update"
)

// Updater checks for new releases and installs verified binaries.
type Updater interface {
	Check(context.Context) (*update.Release, error)
	Install(context.Context, update.Release) (string, error)
}

var (
	updateEvery = time.Hour
	keyUpdate   = key.NewBinding(key.WithKeys("u"), key.WithHelp("u", "update and restart"))
)

type (
	updateTickMsg  struct{ gen int }
	updateCheckMsg struct {
		release *update.Release
		err     error
		manual  bool
	}
	updateInstalledMsg struct {
		path string
		err  error
	}
)

func updateTick(gen int) tea.Cmd {
	return tea.Tick(updateEvery, func(time.Time) tea.Msg { return updateTickMsg{gen: gen} })
}

// WithUpdater enables automatic background release checks and pressing u to update and restart.
func (a *App) WithUpdater(ctx context.Context, updater Updater) *App {
	a.updateContext, a.updater = ctx, updater
	return a
}

// RestartPath returns the path to the newly installed binary after an in-app update completes.
func (a *App) RestartPath() string { return a.restartPath }

func (a *App) checkUpdates(manual bool) tea.Cmd {
	if a.updater == nil || a.checking || a.updating {
		return nil
	}
	a.checking = true
	u, ctx := a.updater, a.updateContext
	if ctx == nil {
		ctx = context.Background()
	}
	return func() tea.Msg {
		release, err := u.Check(ctx)
		return updateCheckMsg{release: release, err: err, manual: manual}
	}
}

func (a *App) installUpdate() tea.Cmd {
	if a.updater == nil {
		return info("Update checks are disabled for this build (dev build or SVTUI_NO_UPDATE_CHECK=1)")
	}
	if a.release == nil {
		if a.checking {
			return info("Update check is already running…")
		}
		a.status = statusMsg{text: "Checking for svtui updates…"}
		return a.checkUpdates(true)
	}
	a.updating = true
	a.status = statusMsg{text: "Downloading and verifying " + clean(a.release.Binary) + " " + clean(a.release.Version) + "…"}
	u, ctx, release := a.updater, a.updateContext, *a.release
	if ctx == nil {
		ctx = context.Background()
	}
	return func() tea.Msg {
		path, err := u.Install(ctx, release)
		return updateInstalledMsg{path: path, err: err}
	}
}

func (a *App) updateNotice() string {
	if a.release == nil {
		return ""
	}
	name := a.release.Binary
	if name == "" {
		name = "svtui"
	}
	if a.updating {
		return "Updating " + clean(name) + " " + clean(a.release.Version) + "…"
	}
	return fmt.Sprintf("%s %s is available · press u to update and restart", clean(name), clean(a.release.Version))
}
