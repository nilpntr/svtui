package k8s

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/nilpntr/svtui/internal/sveltos"
)

// DemoClient implements Client backed by an in-memory Sveltos fleet for --demo mode.
// It supports live simulated Watch events, Pull mode, context switching, namespace filtering, and mutations!
type DemoClient struct {
	mu       sync.Mutex
	ctxName  string
	readOnly bool
	snap     sveltos.Snapshot
	events   int64
	subs     []chan WatchUpdate
}

func NewDemoClient(readOnly bool) *DemoClient {
	return &DemoClient{
		ctxName:  "demo-mgmt-eu",
		readOnly: readOnly,
		snap:     sveltos.DemoSnapshot("demo-mgmt-eu", sveltos.ModeWatch),
	}
}

func (d *DemoClient) Context() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.ctxName
}

func (d *DemoClient) Contexts() ([]sveltos.ContextInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return []sveltos.ContextInfo{
		{Name: "demo-mgmt-eu", Cluster: "sveltos-mgmt-eu", Server: "https://mgmt-eu.demo.local:6443", Namespace: "prod", Current: d.ctxName == "demo-mgmt-eu"},
		{Name: "demo-mgmt-us", Cluster: "sveltos-mgmt-us", Server: "https://mgmt-us.demo.local:6443", Namespace: "staging", Current: d.ctxName == "demo-mgmt-us"},
	}, nil
}

func (d *DemoClient) SwitchContext(_ context.Context, name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ctxName = name
	d.snap = sveltos.DemoSnapshot(name, sveltos.ModeWatch)
	return nil
}

func (d *DemoClient) filteredLocked(namespace string, mode sveltos.WatchMode) sveltos.Snapshot {
	s := d.snap
	s.Context = d.ctxName
	s.FetchedAt = time.Now()
	s.Mode = mode
	s.WatchEvents = d.events
	if mode == sveltos.ModePull {
		s.WatchState = "pull"
	} else {
		s.WatchState = "connected"
	}
	if namespace == "" {
		return s
	}
	s.Profiles = slices.DeleteFunc(slices.Clone(s.Profiles), func(p sveltos.Profile) bool {
		return !p.IsClusterScoped() && p.Namespace != namespace
	})
	s.Summaries = slices.DeleteFunc(slices.Clone(s.Summaries), func(cs sveltos.ClusterSummary) bool {
		return cs.Namespace != namespace
	})
	s.Clusters = slices.DeleteFunc(slices.Clone(s.Clusters), func(c sveltos.ManagedCluster) bool {
		return c.Namespace != namespace
	})
	s.Reports = slices.DeleteFunc(slices.Clone(s.Reports), func(r sveltos.ClusterReport) bool {
		return r.Namespace != namespace
	})
	return s
}

func (d *DemoClient) Fetch(_ context.Context, namespace string) (sveltos.Snapshot, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.filteredLocked(namespace, sveltos.ModePull), nil
}

func (d *DemoClient) Watch(ctx context.Context, namespace string) (<-chan WatchUpdate, error) {
	ch := make(chan WatchUpdate, 8)
	d.mu.Lock()
	initial := d.filteredLocked(namespace, sveltos.ModeWatch)
	d.subs = append(d.subs, ch)
	d.mu.Unlock()

	ch <- WatchUpdate{Snapshot: initial}

	go func() {
		<-ctx.Done()
		d.mu.Lock()
		d.subs = slices.DeleteFunc(d.subs, func(c chan WatchUpdate) bool { return c == ch })
		d.mu.Unlock()
		close(ch)
	}()
	return ch, nil
}

func (d *DemoClient) broadcastLocked() {
	d.events++
	snap := d.filteredLocked("", sveltos.ModeWatch)
	for _, ch := range d.subs {
		select {
		case ch <- WatchUpdate{Snapshot: snap}:
		default:
		}
	}
}

func (d *DemoClient) Redeploy(_ context.Context, kind, namespace, name string) error {
	if d.readOnly {
		return fmt.Errorf("svtui is running in --read-only mode")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	ts := time.Now().UTC().Format(time.RFC3339)
	for i := range d.snap.Profiles {
		p := &d.snap.Profiles[i]
		if p.Kind == kind && p.Namespace == namespace && p.Name == name {
			if p.Annotations == nil {
				p.Annotations = map[string]string{}
			}
			p.Annotations[sveltos.AnnotationRedeploy] = ts
		}
	}
	d.broadcastLocked()
	return nil
}

func (d *DemoClient) TogglePause(_ context.Context, kind, namespace, name string, pause bool) error {
	if d.readOnly {
		return fmt.Errorf("svtui is running in --read-only mode")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	switch kind {
	case "SveltosCluster":
		for i := range d.snap.Clusters {
			c := &d.snap.Clusters[i]
			if c.Namespace == namespace && c.Name == name {
				c.Paused = pause
			}
		}
	default:
		for i := range d.snap.Profiles {
			p := &d.snap.Profiles[i]
			if p.Kind == kind && p.Namespace == namespace && p.Name == name {
				p.Paused = pause
				p.ReconciliationSuspended = pause
			}
		}
	}
	d.broadcastLocked()
	return nil
}

func (d *DemoClient) ApprovePromotion(_ context.Context, name, stageName string) error {
	if d.readOnly {
		return fmt.Errorf("svtui is running in --read-only mode")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := range d.snap.Promotions {
		cp := &d.snap.Promotions[i]
		if cp.Name != name {
			continue
		}
		for j := range cp.Stages {
			if cp.Stages[j].Name == stageName {
				cp.Stages[j].ManualApproved = true
				cp.Stages[j].StatusDescription = "Approved — promoting to next stage"
			}
		}
	}
	d.broadcastLocked()
	return nil
}
