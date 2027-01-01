package k8s

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/nilpntr/svtui/internal/sveltos"
)

// Watch starts real-time Kubernetes List+Watch streams for every installed Sveltos CRD
// and streams coalesced Snapshots over the returned channel until ctx is cancelled.
func (c *KubeClient) Watch(ctx context.Context, namespace string) (<-chan WatchUpdate, error) {
	dyn := c.dynamicClient()
	if dyn == nil {
		return nil, fmt.Errorf("kubernetes client not initialized")
	}

	store := newObjectStore()
	out := make(chan WatchUpdate, 8)
	dirty := make(chan struct{}, 1)
	var eventCount atomic.Int64

	type streamStatus struct {
		mu        sync.Mutex
		connected int
		total     int
		missing   []string
	}
	st := &streamStatus{}

	notify := func() {
		select {
		case dirty <- struct{}{}:
		default:
		}
	}

	// Perform initial List for each GVR concurrently so the first snapshot is complete and fast,
	// then immediately start resilient Watch loops from each List's ResourceVersion.
	type watchStart struct {
		spec resourceSpec
		rv   string
	}
	var (
		wg       sync.WaitGroup
		startMu  sync.Mutex
		starts   []watchStart
		firstErr error
	)

	for _, spec := range watchedResources {
		spec := spec
		wg.Add(1)
		go func() {
			defer wg.Done()
			list, err := listResource(ctx, dyn, spec, namespace)
			if err != nil {
				if isMissingOrForbidden(err) {
					if apierrors.IsNotFound(err) {
						st.mu.Lock()
						st.missing = append(st.missing, spec.label)
						st.mu.Unlock()
					}
					return
				}
				startMu.Lock()
				if firstErr == nil && !spec.optional {
					firstErr = fmt.Errorf("initial list %s: %w", spec.label, err)
				}
				startMu.Unlock()
				return
			}
			items := make([]*unstructured.Unstructured, len(list.Items))
			for i := range list.Items {
				items[i] = &list.Items[i]
			}
			store.replaceAll(spec.gvr, items)
			startMu.Lock()
			starts = append(starts, watchStart{spec: spec, rv: list.GetResourceVersion()})
			startMu.Unlock()
		}()
	}
	wg.Wait()

	if firstErr != nil {
		close(out)
		return nil, firstErr
	}

	st.mu.Lock()
	st.total = len(starts)
	st.connected = len(starts)
	slices.Sort(st.missing)
	missingCopy := slices.Clone(st.missing)
	st.mu.Unlock()

	watchState := func() string {
		st.mu.Lock()
		defer st.mu.Unlock()
		if st.total == 0 {
			return "connected"
		}
		if st.connected == st.total {
			return "connected"
		}
		if st.connected > 0 {
			return "reconnecting"
		}
		return "disconnected"
	}

	// Emit the initial complete snapshot right away.
	out <- WatchUpdate{
		Snapshot: store.snapshot(c.Context(), sveltos.ModeWatch, watchState(), 0, missingCopy),
	}

	// Start a watch goroutine per GVR.
	var watchWG sync.WaitGroup
	for _, ws := range starts {
		ws := ws
		watchWG.Add(1)
		go func() {
			defer watchWG.Done()
			rv := ws.rv
			backoff := 500 * time.Millisecond
			isUp := true

			setConnected := func(up bool) {
				if isUp == up {
					return
				}
				isUp = up
				st.mu.Lock()
				if up {
					st.connected++
				} else {
					st.connected--
				}
				st.mu.Unlock()
				notify()
			}

			for {
				if ctx.Err() != nil {
					return
				}
				ri := resourceInterface(dyn, ws.spec, namespace)
				watcher, err := ri.Watch(ctx, metav1.ListOptions{
					ResourceVersion:     rv,
					AllowWatchBookmarks: true,
				})
				if err != nil {
					if ctx.Err() != nil {
						return
					}
					setConnected(false)
					// Relist to refresh RV on 410 Gone or transient watch errors.
					if list, lerr := ri.List(ctx, metav1.ListOptions{}); lerr == nil {
						items := make([]*unstructured.Unstructured, len(list.Items))
						for i := range list.Items {
							items[i] = &list.Items[i]
						}
						store.replaceAll(ws.spec.gvr, items)
						rv = list.GetResourceVersion()
						setConnected(true)
						backoff = 500 * time.Millisecond
						notify()
						continue
					}
					select {
					case <-ctx.Done():
						return
					case <-time.After(backoff):
						backoff = min(backoff*2, 10*time.Second)
					}
					continue
				}

				setConnected(true)
				backoff = 500 * time.Millisecond
				relistNeeded := false

			watchLoop:
				for {
					select {
					case <-ctx.Done():
						watcher.Stop()
						return
					case ev, ok := <-watcher.ResultChan():
						if !ok {
							break watchLoop
						}
						switch ev.Type {
						case watch.Added, watch.Modified:
							if u, ok := ev.Object.(*unstructured.Unstructured); ok {
								if u.GetResourceVersion() != "" {
									rv = u.GetResourceVersion()
								}
								store.upsert(ws.spec.gvr, u)
								eventCount.Add(1)
								notify()
							}
						case watch.Deleted:
							if u, ok := ev.Object.(*unstructured.Unstructured); ok {
								if u.GetResourceVersion() != "" {
									rv = u.GetResourceVersion()
								}
								store.remove(ws.spec.gvr, u)
								eventCount.Add(1)
								notify()
							}
						case watch.Bookmark:
							if u, ok := ev.Object.(*unstructured.Unstructured); ok && u.GetResourceVersion() != "" {
								rv = u.GetResourceVersion()
							}
						case watch.Error:
							relistNeeded = true
							break watchLoop
						}
					}
				}
				watcher.Stop()

				if relistNeeded && ctx.Err() == nil {
					if list, lerr := ri.List(ctx, metav1.ListOptions{}); lerr == nil {
						items := make([]*unstructured.Unstructured, len(list.Items))
						for i := range list.Items {
							items[i] = &list.Items[i]
						}
						store.replaceAll(ws.spec.gvr, items)
						rv = list.GetResourceVersion()
						notify()
					} else {
						rv = ""
					}
				}
			}
		}()
	}

	// Coalescer goroutine: batches rapid watch events (50ms window) into clean Snapshot emissions.
	go func() {
		defer close(out)
		var timer *time.Timer
		var timerC <-chan time.Time

		flush := func() {
			snap := store.snapshot(c.Context(), sveltos.ModeWatch, watchState(), eventCount.Load(), missingCopy)
			select {
			case out <- WatchUpdate{Snapshot: snap}:
			case <-ctx.Done():
			default:
				// Replace stale unread snapshot so UI always gets the newest state.
				select {
				case <-out:
				default:
				}
				select {
				case out <- WatchUpdate{Snapshot: snap}:
				case <-ctx.Done():
				}
			}
		}

		for {
			select {
			case <-ctx.Done():
				if timer != nil {
					timer.Stop()
				}
				watchWG.Wait()
				return
			case <-dirty:
				if timer == nil {
					timer = time.NewTimer(50 * time.Millisecond)
					timerC = timer.C
				}
			case <-timerC:
				timer = nil
				timerC = nil
				flush()
			}
		}
	}()

	return out, nil
}

// objectStore keeps the latest unstructured objects per GVR in a thread-safe map.
type objectStore struct {
	mu      sync.RWMutex
	objects map[schema.GroupVersionResource]map[string]*unstructured.Unstructured
}

func newObjectStore() *objectStore {
	return &objectStore{
		objects: map[schema.GroupVersionResource]map[string]*unstructured.Unstructured{},
	}
}

func objKey(u *unstructured.Unstructured) string {
	return u.GetNamespace() + "/" + u.GetName()
}

func (s *objectStore) replaceAll(gvr schema.GroupVersionResource, items []*unstructured.Unstructured) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := make(map[string]*unstructured.Unstructured, len(items))
	for _, u := range items {
		m[objKey(u)] = u.DeepCopy()
	}
	s.objects[gvr] = m
}

func (s *objectStore) upsert(gvr schema.GroupVersionResource, u *unstructured.Unstructured) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.objects[gvr] == nil {
		s.objects[gvr] = map[string]*unstructured.Unstructured{}
	}
	s.objects[gvr][objKey(u)] = u.DeepCopy()
}

func (s *objectStore) remove(gvr schema.GroupVersionResource, u *unstructured.Unstructured) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects[gvr], objKey(u))
}

func (s *objectStore) snapshot(ctxName string, mode sveltos.WatchMode, watchState string, events int64, missing []string) sveltos.Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	snap := sveltos.Snapshot{
		Context:     ctxName,
		FetchedAt:   time.Now(),
		Mode:        mode,
		WatchState:  watchState,
		WatchEvents: events,
		MissingCRDs: slices.Clone(missing),
	}

	for _, u := range s.objects[gvrNamespaces] {
		snap.Namespaces = append(snap.Namespaces, u.GetName())
	}
	slices.Sort(snap.Namespaces)

	for _, u := range s.objects[gvrClusterProfiles] {
		snap.Profiles = append(snap.Profiles, sveltos.ParseProfile(u))
	}
	for _, u := range s.objects[gvrProfiles] {
		snap.Profiles = append(snap.Profiles, sveltos.ParseProfile(u))
	}
	slices.SortFunc(snap.Profiles, func(a, b sveltos.Profile) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
	})

	for _, u := range s.objects[gvrClusterSummaries] {
		snap.Summaries = append(snap.Summaries, sveltos.ParseClusterSummary(u))
	}
	slices.SortFunc(snap.Summaries, func(a, b sveltos.ClusterSummary) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
	})

	for _, u := range s.objects[gvrSveltosClusters] {
		snap.Clusters = append(snap.Clusters, sveltos.ParseSveltosCluster(u))
	}
	for _, u := range s.objects[gvrCAPIClusters] {
		snap.Clusters = append(snap.Clusters, sveltos.ParseCAPICluster(u))
	}
	slices.SortFunc(snap.Clusters, func(a, b sveltos.ManagedCluster) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
	})

	for _, u := range s.objects[gvrClusterConfigs] {
		snap.Configs = append(snap.Configs, sveltos.ParseClusterConfiguration(u))
	}

	for _, u := range s.objects[gvrClusterReports] {
		snap.Reports = append(snap.Reports, sveltos.ParseClusterReport(u))
	}
	slices.SortFunc(snap.Reports, func(a, b sveltos.ClusterReport) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
	})

	for _, u := range s.objects[gvrClusterPromotions] {
		snap.Promotions = append(snap.Promotions, sveltos.ParseClusterPromotion(u))
	}
	slices.SortFunc(snap.Promotions, func(a, b sveltos.ClusterPromotion) int {
		return cmp.Compare(a.Name, b.Name)
	})

	for _, u := range s.objects[gvrClassifiers] {
		snap.Classifiers = append(snap.Classifiers, sveltos.ParseClassifier(u))
	}
	slices.SortFunc(snap.Classifiers, func(a, b sveltos.Classifier) int {
		return cmp.Compare(a.Name, b.Name)
	})

	for _, u := range s.objects[gvrEventSources] {
		snap.EventSources = append(snap.EventSources, sveltos.ParseEventSource(u))
	}
	slices.SortFunc(snap.EventSources, func(a, b sveltos.EventSource) int {
		return cmp.Compare(a.Name, b.Name)
	})

	for _, u := range s.objects[gvrClusterHealthCheck] {
		snap.HealthChecks = append(snap.HealthChecks, sveltos.ParseClusterHealthCheck(u))
	}
	slices.SortFunc(snap.HealthChecks, func(a, b sveltos.ClusterHealthCheck) int {
		return cmp.Compare(a.Name, b.Name)
	})

	return snap
}
