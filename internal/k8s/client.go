// Package k8s implements the Kubernetes Watch and Pull client for Project Sveltos CRDs.
package k8s

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/nilpntr/svtui/internal/sveltos"
)

// WatchUpdate is emitted by a live Watch stream whenever the cluster state or connection changes.
type WatchUpdate struct {
	Snapshot sveltos.Snapshot
	Err      error
}

// Client is the interface the UI uses to read, watch, switch contexts, and perform Sveltos operations.
type Client interface {
	Context() string
	Contexts() ([]sveltos.ContextInfo, error)
	SwitchContext(ctx context.Context, name string) error
	Fetch(ctx context.Context, namespace string) (sveltos.Snapshot, error)
	Watch(ctx context.Context, namespace string) (<-chan WatchUpdate, error)
	Redeploy(ctx context.Context, kind, namespace, name string) error
	TogglePause(ctx context.Context, kind, namespace, name string, pause bool) error
	ApprovePromotion(ctx context.Context, name, stageName string) error
}

// Sveltos and Kubernetes GVRs watched/fetched by svtui.
var (
	gvrNamespaces         = schema.GroupVersionResource{Group: "", Version: "v1", Resource: "namespaces"}
	gvrClusterProfiles    = schema.GroupVersionResource{Group: "config.projectsveltos.io", Version: "v1beta1", Resource: "clusterprofiles"}
	gvrProfiles           = schema.GroupVersionResource{Group: "config.projectsveltos.io", Version: "v1beta1", Resource: "profiles"}
	gvrClusterSummaries   = schema.GroupVersionResource{Group: "config.projectsveltos.io", Version: "v1beta1", Resource: "clustersummaries"}
	gvrClusterConfigs     = schema.GroupVersionResource{Group: "config.projectsveltos.io", Version: "v1beta1", Resource: "clusterconfigurations"}
	gvrClusterReports     = schema.GroupVersionResource{Group: "config.projectsveltos.io", Version: "v1beta1", Resource: "clusterreports"}
	gvrClusterPromotions  = schema.GroupVersionResource{Group: "config.projectsveltos.io", Version: "v1beta1", Resource: "clusterpromotions"}
	gvrSveltosClusters    = schema.GroupVersionResource{Group: "lib.projectsveltos.io", Version: "v1beta1", Resource: "sveltosclusters"}
	gvrClassifiers        = schema.GroupVersionResource{Group: "lib.projectsveltos.io", Version: "v1beta1", Resource: "classifiers"}
	gvrEventSources       = schema.GroupVersionResource{Group: "lib.projectsveltos.io", Version: "v1beta1", Resource: "eventsources"}
	gvrClusterHealthCheck = schema.GroupVersionResource{Group: "lib.projectsveltos.io", Version: "v1beta1", Resource: "clusterhealthchecks"}
	gvrCAPIClusters       = schema.GroupVersionResource{Group: "cluster.x-k8s.io", Version: "v1beta2", Resource: "clusters"}
)

type resourceSpec struct {
	gvr        schema.GroupVersionResource
	namespaced bool
	label      string
	optional   bool
}

var watchedResources = []resourceSpec{
	{gvr: gvrNamespaces, namespaced: false, label: "Namespace", optional: true},
	{gvr: gvrClusterProfiles, namespaced: false, label: "ClusterProfile"},
	{gvr: gvrProfiles, namespaced: true, label: "Profile"},
	{gvr: gvrClusterSummaries, namespaced: true, label: "ClusterSummary"},
	{gvr: gvrSveltosClusters, namespaced: true, label: "SveltosCluster"},
	{gvr: gvrClusterConfigs, namespaced: true, label: "ClusterConfiguration", optional: true},
	{gvr: gvrClusterReports, namespaced: true, label: "ClusterReport", optional: true},
	{gvr: gvrClusterPromotions, namespaced: false, label: "ClusterPromotion", optional: true},
	{gvr: gvrClassifiers, namespaced: false, label: "Classifier", optional: true},
	{gvr: gvrEventSources, namespaced: false, label: "EventSource", optional: true},
	{gvr: gvrClusterHealthCheck, namespaced: false, label: "ClusterHealthCheck", optional: true},
	{gvr: gvrCAPIClusters, namespaced: true, label: "Cluster (CAPI)", optional: true},
}

// KubeClient connects to real Kubernetes clusters via kubeconfig or in-cluster config.
type KubeClient struct {
	mu          sync.RWMutex
	kubeconfig  string
	contextName string
	dyn         dynamic.Interface
	restCfg     *rest.Config
	readOnly    bool
}

// NewKubeClient constructs a Kubernetes client using the given kubeconfig path (optional) and context (optional).
func NewKubeClient(kubeconfig, contextName string, readOnly bool) (*KubeClient, error) {
	c := &KubeClient{
		kubeconfig: kubeconfig,
		readOnly:   readOnly,
	}
	if err := c.connect(contextName); err != nil {
		return nil, err
	}
	return c, nil
}

// NewFromConfig builds a KubeClient directly from a rest.Config (used in envtest integration tests).
func NewFromConfig(cfg *rest.Config, contextName string, readOnly bool) (*KubeClient, error) {
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &KubeClient{
		contextName: contextName,
		dyn:         dyn,
		restCfg:     cfg,
		readOnly:    readOnly,
	}, nil
}

func (c *KubeClient) loadingRules() *clientcmd.ClientConfigLoadingRules {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if c.kubeconfig != "" {
		rules.ExplicitPath = c.kubeconfig
	}
	return rules
}

func (c *KubeClient) connect(contextName string) error {
	rules := c.loadingRules()
	overrides := &clientcmd.ConfigOverrides{}
	if contextName != "" {
		overrides.CurrentContext = contextName
	}
	cc := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, overrides)
	rawCfg, err := cc.RawConfig()
	if err != nil {
		return fmt.Errorf("load kubeconfig: %w", err)
	}
	activeCtx := contextName
	if activeCtx == "" {
		activeCtx = rawCfg.CurrentContext
	}
	cfg, err := cc.ClientConfig()
	if err != nil {
		// Fall back to in-cluster config if kubeconfig has no current context.
		if ic, icErr := rest.InClusterConfig(); icErr == nil {
			cfg = ic
			activeCtx = "in-cluster"
		} else {
			return fmt.Errorf("build kubernetes rest config (context %q): %w", activeCtx, err)
		}
	}
	cfg.QPS = 50
	cfg.Burst = 100
	cfg.WarningHandler = rest.NoWarnings{}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return fmt.Errorf("create dynamic client: %w", err)
	}
	c.mu.Lock()
	c.contextName = activeCtx
	c.dyn = dyn
	c.restCfg = cfg
	c.mu.Unlock()
	return nil
}

func (c *KubeClient) Context() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.contextName
}

func (c *KubeClient) dynamicClient() dynamic.Interface {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.dyn
}

func (c *KubeClient) Contexts() ([]sveltos.ContextInfo, error) {
	if c.kubeconfig == "" && c.restCfg != nil && c.contextName == "in-cluster" {
		return []sveltos.ContextInfo{{Name: "in-cluster", Server: c.restCfg.Host, Current: true}}, nil
	}
	rules := c.loadingRules()
	rawCfg, err := rules.Load()
	if err != nil {
		return nil, err
	}
	cur := c.Context()
	names := make([]string, 0, len(rawCfg.Contexts))
	for name := range rawCfg.Contexts {
		names = append(names, name)
	}
	slices.Sort(names)
	out := make([]sveltos.ContextInfo, 0, len(names))
	for _, name := range names {
		ctxObj := rawCfg.Contexts[name]
		server := ""
		if cl, ok := rawCfg.Clusters[ctxObj.Cluster]; ok {
			server = cl.Server
		}
		out = append(out, sveltos.ContextInfo{
			Name:      name,
			Cluster:   ctxObj.Cluster,
			Server:    server,
			Namespace: ctxObj.Namespace,
			Current:   name == cur,
		})
	}
	return out, nil
}

func (c *KubeClient) SwitchContext(_ context.Context, name string) error {
	return c.connect(name)
}

// Fetch performs a full one-shot pull of all Sveltos resources (Pull/Poll mode).
func (c *KubeClient) Fetch(ctx context.Context, namespace string) (sveltos.Snapshot, error) {
	dyn := c.dynamicClient()
	if dyn == nil {
		return sveltos.Snapshot{}, fmt.Errorf("kubernetes client not initialized")
	}

	store := newObjectStore()
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
		missing  []string
	)

	for _, spec := range watchedResources {
		spec := spec
		wg.Add(1)
		go func() {
			defer wg.Done()
			list, err := listResource(ctx, dyn, spec, namespace)
			if err != nil {
				if isMissingOrForbidden(err) {
					mu.Lock()
					if apierrors.IsNotFound(err) {
						missing = append(missing, spec.label)
					}
					mu.Unlock()
					return
				}
				mu.Lock()
				if firstErr == nil && !spec.optional {
					firstErr = fmt.Errorf("list %s: %w", spec.label, err)
				}
				mu.Unlock()
				return
			}
			items := make([]*unstructured.Unstructured, len(list.Items))
			for i := range list.Items {
				items[i] = &list.Items[i]
			}
			store.replaceAll(spec.gvr, items)
		}()
	}
	wg.Wait()

	if firstErr != nil {
		return sveltos.Snapshot{}, firstErr
	}

	slices.Sort(missing)
	snap := store.snapshot(c.Context(), sveltos.ModePull, "pull", 0, missing)
	return snap, nil
}

func listResource(ctx context.Context, dyn dynamic.Interface, spec resourceSpec, namespace string) (*unstructured.UnstructuredList, error) {
	ri := resourceInterface(dyn, spec, namespace)
	return ri.List(ctx, metav1.ListOptions{})
}

func resourceInterface(dyn dynamic.Interface, spec resourceSpec, namespace string) dynamic.ResourceInterface {
	if spec.namespaced && namespace != "" {
		return dyn.Resource(spec.gvr).Namespace(namespace)
	}
	return dyn.Resource(spec.gvr)
}

func isMissingOrForbidden(err error) bool {
	if err == nil {
		return false
	}
	if apierrors.IsNotFound(err) || apierrors.IsForbidden(err) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "the server could not find the requested resource") ||
		strings.Contains(msg, "no matches for kind")
}

// Redeploy sets profile.projectsveltos.io/redeploy annotation to trigger immediate reconciliation.
func (c *KubeClient) Redeploy(ctx context.Context, kind, namespace, name string) error {
	if c.readOnly {
		return fmt.Errorf("svtui is running in --read-only mode")
	}
	gvr, namespaced, err := gvrForKind(kind)
	if err != nil {
		return err
	}
	patch := map[string]any{
		"metadata": map[string]any{
			"annotations": map[string]any{
				sveltos.AnnotationRedeploy: time.Now().UTC().Format(time.RFC3339Nano),
			},
		},
	}
	data, err := json.Marshal(patch)
	if err != nil {
		return err
	}
	dyn := c.dynamicClient()
	var ri dynamic.ResourceInterface = dyn.Resource(gvr)
	if namespaced {
		ri = dyn.Resource(gvr).Namespace(namespace)
	}
	_, err = ri.Patch(ctx, name, types.MergePatchType, data, metav1.PatchOptions{})
	return err
}

// TogglePause pauses or resumes a ClusterProfile, Profile, or SveltosCluster.
func (c *KubeClient) TogglePause(ctx context.Context, kind, namespace, name string, pause bool) error {
	if c.readOnly {
		return fmt.Errorf("svtui is running in --read-only mode")
	}
	gvr, namespaced, err := gvrForKind(kind)
	if err != nil {
		return err
	}
	var patch map[string]any
	if kind == "SveltosCluster" {
		patch = map[string]any{
			"spec": map[string]any{
				"paused": pause,
			},
		}
	} else {
		var val any = "true"
		if !pause {
			val = nil
		}
		patch = map[string]any{
			"metadata": map[string]any{
				"annotations": map[string]any{
					sveltos.AnnotationPaused: val,
				},
			},
		}
	}
	data, err := json.Marshal(patch)
	if err != nil {
		return err
	}
	dyn := c.dynamicClient()
	var ri dynamic.ResourceInterface = dyn.Resource(gvr)
	if namespaced {
		ri = dyn.Resource(gvr).Namespace(namespace)
	}
	_, err = ri.Patch(ctx, name, types.MergePatchType, data, metav1.PatchOptions{})
	return err
}

// ApprovePromotion sets spec.stages[i].trigger.manual.approved = true on a ClusterPromotion.
func (c *KubeClient) ApprovePromotion(ctx context.Context, name, stageName string) error {
	if c.readOnly {
		return fmt.Errorf("svtui is running in --read-only mode")
	}
	dyn := c.dynamicClient()
	obj, err := dyn.Resource(gvrClusterPromotions).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	stages, found, err := unstructured.NestedSlice(obj.Object, "spec", "stages")
	if err != nil || !found {
		return fmt.Errorf("clusterpromotion %s has no stages", name)
	}
	updated := false
	for i, s := range stages {
		sm, ok := s.(map[string]any)
		if !ok {
			continue
		}
		if sm["name"] == stageName {
			trig, _ := sm["trigger"].(map[string]any)
			man, _ := trig["manual"].(map[string]any)
			if man == nil {
				return fmt.Errorf("stage %q does not have a manual trigger", stageName)
			}
			man["approved"] = true
			trig["manual"] = man
			sm["trigger"] = trig
			stages[i] = sm
			updated = true
			break
		}
	}
	if !updated {
		return fmt.Errorf("stage %q not found in ClusterPromotion %s", stageName, name)
	}
	if err := unstructured.SetNestedSlice(obj.Object, stages, "spec", "stages"); err != nil {
		return err
	}
	_, err = dyn.Resource(gvrClusterPromotions).Update(ctx, obj, metav1.UpdateOptions{})
	return err
}

func gvrForKind(kind string) (schema.GroupVersionResource, bool, error) {
	switch kind {
	case "ClusterProfile":
		return gvrClusterProfiles, false, nil
	case "Profile":
		return gvrProfiles, true, nil
	case "ClusterSummary":
		return gvrClusterSummaries, true, nil
	case "SveltosCluster":
		return gvrSveltosClusters, true, nil
	case "ClusterPromotion":
		return gvrClusterPromotions, false, nil
	default:
		return schema.GroupVersionResource{}, false, fmt.Errorf("unsupported resource kind %q", kind)
	}
}
