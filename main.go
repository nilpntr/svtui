// Command svtui is a terminal interface for Project Sveltos.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/nilpntr/svtui/internal/k8s"
	"github.com/nilpntr/svtui/internal/sveltos"
	"github.com/nilpntr/svtui/internal/ui"
	"github.com/nilpntr/svtui/internal/update"
)

var (
	version = "0.1.0-dev"
	commit  = "none"
	date    = "unknown"
)

const usage = `Usage: %s [flags]

Terminal interface for Project Sveltos with live Kubernetes Watch mode,
switchable Pull mode, Profile/ClusterSummary diagnostics, interactive
workflow DAGs, namespace and context switching, and vim keybindings.

Can be run standalone as "svtui" or as a kubectl plugin via "kubectl sveltos".

Flags:
  --kubeconfig PATH       Path to kubeconfig file (defaults to $KUBECONFIG or ~/.kube/config)
  --context NAME          Kubeconfig context to use on startup
  -n, --namespace NS      Initial namespace scope (default: all namespaces)
  -A, --all-namespaces    Show resources across all namespaces (default)
  --mode MODE             Sync mode: watch (default) or pull
  --interval DUR          Polling interval in pull mode (default: 5s)
  --mouse                 Enable mouse click/wheel capture on startup (default: off so drag-select works)
  --read-only             Disable redeploy, pause, and promotion approval actions
  --demo                  Launch with an interactive offline demo Sveltos fleet
  --version               Print version and exit
  -h, --help              Show this help`

func invokedAs() string {
	base := filepath.Base(os.Args[0])
	if strings.HasPrefix(base, "kubectl-") {
		return "kubectl " + strings.ReplaceAll(strings.TrimPrefix(base, "kubectl-"), "_", "-")
	}
	if base == "" {
		return "svtui"
	}
	return base
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, invokedAs()+":", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cmdName := invokedAs()
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprintf(os.Stderr, usage+"\n", cmdName) }

	var (
		kubeconfig    string
		contextName   string
		namespace     string
		allNamespaces bool
		modeStr       string
		interval      time.Duration
		mouseCapture  bool
		readOnly      bool
		demo          bool
		showVersion   bool
	)
	fs.StringVar(&kubeconfig, "kubeconfig", "", "path to kubeconfig")
	fs.StringVar(&contextName, "context", "", "kubeconfig context")
	fs.StringVar(&namespace, "namespace", "", "initial namespace")
	fs.StringVar(&namespace, "n", "", "initial namespace (shorthand)")
	fs.BoolVar(&allNamespaces, "all-namespaces", false, "all namespaces")
	fs.BoolVar(&allNamespaces, "A", false, "all namespaces (shorthand)")
	fs.StringVar(&modeStr, "mode", "watch", "sync mode: watch or pull")
	fs.DurationVar(&interval, "interval", 5*time.Second, "poll interval in pull mode")
	fs.BoolVar(&mouseCapture, "mouse", false, "enable mouse click/wheel capture on startup")
	fs.BoolVar(&readOnly, "read-only", false, "disable write mutations")
	fs.BoolVar(&demo, "demo", false, "run with offline demo fleet")
	fs.BoolVar(&showVersion, "version", false, "print version")

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if showVersion {
		fmt.Printf("svtui %s (commit %s, built %s)\n", update.CurrentVersion(version), commit, date)
		return nil
	}
	if allNamespaces {
		namespace = ""
	}

	var mode sveltos.WatchMode
	switch modeStr {
	case "watch", "":
		mode = sveltos.ModeWatch
	case "pull", "poll":
		mode = sveltos.ModePull
	default:
		return fmt.Errorf("invalid --mode %q: use watch or pull", modeStr)
	}
	if interval < time.Second {
		return fmt.Errorf("invalid --interval %s: must be at least 1s", interval)
	}

	var (
		client k8s.Client
		status string
		err    error
	)
	if demo {
		client = k8s.NewDemoClient(readOnly)
		status = "Demo fleet active (press ? for keys, f for DAG, m for watch/pull, N/C/c to switch)"
	} else {
		client, err = k8s.NewKubeClient(kubeconfig, contextName, readOnly)
		if err != nil {
			return err
		}
		status = "Connected to " + client.Context() + " (" + string(mode) + " mode)"
	}

	isDark := lipgloss.HasDarkBackground(os.Stdin, os.Stdout)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	app := ui.New(ui.Options{
		Client:       client,
		IsDark:       isDark,
		Mode:         mode,
		PollInterval: interval,
		Namespace:    namespace,
		ReadOnly:     readOnly,
		MouseCapture: mouseCapture,
		Status:       status,
	})
	if u := update.New(version, os.Args[0]); u != nil {
		app.WithUpdater(ctx, u)
	}

	p := tea.NewProgram(app)
	hangup := make(chan os.Signal, 1)
	signal.Notify(hangup, syscall.SIGHUP)
	go func() {
		<-hangup
		p.Kill()
	}()

	_, err = p.Run()
	app.Close()
	if err == nil && app.RestartPath() != "" {
		cancel()
		return update.Restart(app.RestartPath(), args)
	}
	return err
}
