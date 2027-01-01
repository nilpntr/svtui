// Package sveltos defines the pure domain model for Project Sveltos resources,
// independent of raw Kubernetes unstructured shapes or terminal rendering.
package sveltos

import (
	"fmt"
	"strings"
	"time"
)

// SyncMode mirrors Sveltos SyncMode values.
type SyncMode string

const (
	SyncModeOneTime                      SyncMode = "OneTime"
	SyncModeContinuous                   SyncMode = "Continuous"
	SyncModeContinuousWithDriftDetection SyncMode = "ContinuousWithDriftDetection"
	SyncModeDryRun                       SyncMode = "DryRun"
)

// FeatureStatus mirrors libsveltos FeatureStatus values.
type FeatureStatus string

const (
	StatusProvisioning       FeatureStatus = "Provisioning"
	StatusProvisioned        FeatureStatus = "Provisioned"
	StatusFailed             FeatureStatus = "Failed"
	StatusFailedNonRetriable FeatureStatus = "FailedNonRetriable"
	StatusRemoving           FeatureStatus = "Removing"
	StatusAgentRemoving      FeatureStatus = "AgentRemoving"
	StatusRemoved            FeatureStatus = "Removed"
	StatusBlocked            FeatureStatus = "Blocked"
	StatusUnknown            FeatureStatus = ""
)

// HealthLevel summarizes overall health for badges, sorting, and DAG coloring.
type HealthLevel int

const (
	HealthHealthy HealthLevel = iota
	HealthProgressing
	HealthWarning
	HealthFailed
	HealthPaused
	HealthUnknown
)

func (h HealthLevel) String() string {
	switch h {
	case HealthHealthy:
		return "Healthy"
	case HealthProgressing:
		return "Progressing"
	case HealthWarning:
		return "Warning"
	case HealthFailed:
		return "Failed"
	case HealthPaused:
		return "Paused"
	default:
		return "Unknown"
	}
}

// WatchMode indicates how svtui syncs with the Kubernetes API server.
type WatchMode string

const (
	ModeWatch WatchMode = "watch"
	ModePull  WatchMode = "pull"
)

// ObjectRef identifies a Kubernetes resource.
type ObjectRef struct {
	Kind       string
	APIVersion string
	Namespace  string
	Name       string
}

func (r ObjectRef) Key() string {
	if r.Namespace == "" {
		return r.Kind + "/" + r.Name
	}
	return r.Kind + "/" + r.Namespace + "/" + r.Name
}

func (r ObjectRef) Short() string {
	if r.Namespace == "" {
		return r.Name
	}
	return r.Namespace + "/" + r.Name
}

// ClusterKey uniquely identifies a managed cluster (SveltosCluster or CAPI Cluster).
func ClusterKey(clusterType, namespace, name string) string {
	return strings.ToLower(clusterType) + ":" + namespace + "/" + name
}

// ProfileKey uniquely identifies a ClusterProfile or Profile.
func ProfileKey(kind, namespace, name string) string {
	if kind == "ClusterProfile" || namespace == "" {
		return kind + "/" + name
	}
	return kind + "/" + namespace + "/" + name
}

// Profile represents either a ClusterProfile (cluster-scoped) or Profile (namespaced).
type Profile struct {
	Kind        string // "ClusterProfile" or "Profile"
	Namespace   string // empty for ClusterProfile
	Name        string
	UID         string
	CreatedAt   time.Time
	Labels      map[string]string
	Annotations map[string]string
	RawYAML     string

	// Spec
	ClusterSelector        string
	ClusterRefs            []ObjectRef
	SetRefs                []string
	SyncMode               SyncMode
	Tier                   int32
	ContinueOnConflict     bool
	ContinueOnError        bool
	MaxUpdate              string
	StopMatchingBehavior   string
	Reloader               bool
	MaxConsecutiveFailures *int64
	DependsOn              []string
	TransitionFrom         []string
	TemplateResourceRefs   []TemplateResourceRef
	PolicyRefs             []PolicyRef
	HelmCharts             []HelmChartSpec
	KustomizationRefs      []KustomizationRef
	PreDeployChecks        []ValidateHealth
	ValidateHealths        []ValidateHealth
	PreDeleteChecks        []ValidateHealth
	PostDeleteChecks       []ValidateHealth
	HealthMonitoring       *HealthMonitoring
	PatchesCount           int
	PatchesFrom            []ValueFrom
	DriftExclusionsCount   int

	// Status
	MatchingClusters        []ObjectRef
	UpdatingClusters        []ObjectRef
	UpdatedClusters         []ObjectRef
	FailedClusters          []FailedCluster
	ReconciliationSuspended bool
	SuspensionReason        string
	Paused                  bool // from annotation or status
}

func (p Profile) Key() string { return ProfileKey(p.Kind, p.Namespace, p.Name) }

func (p Profile) IsClusterScoped() bool { return p.Kind == "ClusterProfile" }

type FailedCluster struct {
	ClusterRef      ObjectRef
	FailureMessage  string
	LastFailureTime time.Time
}

type ValueFrom struct {
	Kind      string
	Namespace string
	Name      string
	Optional  bool
}

type TemplateResourceRef struct {
	Identifier          string
	Resource            ObjectRef
	Optional            bool
	IgnoreStatusChanges bool
	WatchFields         []string
}

type PolicyRef struct {
	Kind           string
	Namespace      string
	Name           string
	Path           string
	RemoteURL      string
	DeploymentType string
	Tier           int32
	Optional       bool
	Force          bool
}

func (r PolicyRef) Display() string {
	if r.RemoteURL != "" {
		return "URL:" + r.RemoteURL
	}
	base := r.Kind + "/"
	if r.Namespace != "" {
		base += r.Namespace + "/"
	}
	base += r.Name
	if r.Path != "" {
		base += " (" + r.Path + ")"
	}
	return base
}

type HelmChartSpec struct {
	RepositoryURL    string
	RepositoryName   string
	ChartName        string
	ChartVersion     string
	ReleaseName      string
	ReleaseNamespace string
	Action           string // Install / Uninstall
	HasValues        bool
	ValuesFrom       []ValueFrom
	Wait             bool
	Atomic           bool
	RunTests         bool
	SkipCRDs         bool
	HasCredentials   bool
}

type KustomizationRef struct {
	Kind            string
	Namespace       string
	Name            string
	Path            string
	TargetNamespace string
	RemoteURL       string
	DeploymentType  string
	Tier            int32
	Optional        bool
	Components      []string
	ValuesFrom      []ValueFrom
}

func (k KustomizationRef) Display() string {
	if k.RemoteURL != "" {
		return "URL:" + k.RemoteURL
	}
	base := k.Kind + "/"
	if k.Namespace != "" {
		base += k.Namespace + "/"
	}
	base += k.Name
	if k.Path != "" {
		base += ":" + k.Path
	}
	return base
}

type ValidateHealth struct {
	Name      string
	FeatureID string
	Kind      string
	Namespace string
	HasLua    bool
	HasCEL    bool
	HasJob    bool
	HasMetric bool
}

type HealthMonitoring struct {
	Enabled       bool
	DefaultChecks bool
	HealthChecks  []string
}

// ClusterSummary represents a Sveltos ClusterSummary (always namespaced, in cluster's namespace).
type ClusterSummary struct {
	Namespace   string
	Name        string
	UID         string
	CreatedAt   time.Time
	Labels      map[string]string
	Annotations map[string]string
	RawYAML     string

	// Owner Profile
	OwnerKind string // "ClusterProfile" or "Profile"
	OwnerName string

	// Spec
	ClusterNamespace     string
	ClusterName          string
	ClusterType          string // "Sveltos" or "Capi"
	SyncMode             SyncMode
	Tier                 int32
	DependsOn            []string
	TransitionFrom       []string
	HelmCharts           []HelmChartSpec
	PolicyRefs           []PolicyRef
	KustomizationRefs    []KustomizationRef
	TemplateResourceRefs []TemplateResourceRef
	PreDeployChecks      []ValidateHealth
	ValidateHealths      []ValidateHealth

	// Status
	Dependencies            string
	FeatureSummaries        []FeatureSummary
	HelmReleaseSummaries    []HelmReleaseSummary
	DeployedGVKs            map[string][]string // featureID -> GVKs
	PendingFeatures         []PendingFeature
	FailureMessage          string
	ReconciliationSuspended bool
	SuspensionReason        string
	LastHandledRequest      string
	NextReconcileTime       time.Time
	Paused                  bool
}

func (cs ClusterSummary) Key() string { return cs.Namespace + "/" + cs.Name }

func (cs ClusterSummary) OwnerKey() string {
	ns := ""
	if cs.OwnerKind == "Profile" {
		ns = cs.Namespace
	}
	return ProfileKey(cs.OwnerKind, ns, cs.OwnerName)
}

func (cs ClusterSummary) TargetClusterKey() string {
	return ClusterKey(cs.ClusterType, cs.ClusterNamespace, cs.ClusterName)
}

type FeatureSummary struct {
	FeatureID           string // "Resources", "Helm", "Kustomize"
	Status              FeatureStatus
	Hash                string
	ConsecutiveFailures uint64
	FailureReason       string
	FailureMessage      string
	LastAppliedTime     time.Time
	DriftHistory        *DriftHistory
	ReferenceHashes     []ReferenceHash
}

type ReferenceHash struct {
	Source    string
	Kind      string
	Namespace string
	Name      string
	Hash      string
}

type DriftHistory struct {
	LastDetectedTime time.Time
	Resources        []DriftedResource
	Truncated        bool
}

type DriftedResource struct {
	Group                string
	Kind                 string
	Namespace            string
	Name                 string
	HelmReleaseNamespace string
	HelmReleaseName      string
	DetectedTime         time.Time
}

type HelmReleaseSummary struct {
	ReleaseName        string
	ReleaseNamespace   string
	Status             string // "Managing" or "Conflict"
	ConflictMessage    string
	FailureMessage     string
	ChartName          string
	RepositoryName     string
	RepoURL            string
	ChartVersion       string
	LatestVersion      string
	LatestPatchVersion string
	NeedsRedeploy      bool
}

type PendingFeature struct {
	FeatureID      string
	Reason         string
	Message        string
	Items          []PendingItem
	ItemsTruncated bool
}

type PendingItem struct {
	Kind      string
	Namespace string
	Name      string
	Change    string // Added, Removed, Changed
	Detail    string
}

// ManagedCluster represents a SveltosCluster or ClusterAPI Cluster.
type ManagedCluster struct {
	Kind        string // "SveltosCluster" or "Cluster" (CAPI)
	ClusterType string // "Sveltos" or "Capi"
	Namespace   string
	Name        string
	CreatedAt   time.Time
	Labels      map[string]string
	Annotations map[string]string
	RawYAML     string

	// Spec
	Paused           bool
	PullMode         bool
	Shard            string
	KubeconfigName   string
	WorkloadIdentity string // AWS/GCP/Azure/OIDC
	ActiveWindowFrom string
	ActiveWindowTo   string
	TokenRenewal     string

	// Status
	Version             string
	Ready               bool
	ConnectionStatus    string // "Healthy", "Down", ""
	ConnectionFailures  int
	FailureMessage      string
	AgentLastReportTime time.Time
	NextPause           time.Time
	NextUnpause         time.Time
}

func (c ManagedCluster) Key() string { return ClusterKey(c.ClusterType, c.Namespace, c.Name) }
func (c ManagedCluster) Short() string {
	if c.Namespace == "" {
		return c.Name
	}
	return c.Namespace + "/" + c.Name
}

// ClusterConfiguration tracks deployed resources and Helm charts in a cluster.
type ClusterConfiguration struct {
	Namespace   string
	Name        string
	ClusterName string
	ClusterType string
	Profiles    map[string][]DeployedFeature // ProfileKey -> features
}

type DeployedFeature struct {
	FeatureID string
	Resources []DeployedResource
	Charts    []DeployedChart
}

type DeployedResource struct {
	Group           string
	Version         string
	Kind            string
	Namespace       string
	Name            string
	DeploymentType  string
	LastAppliedTime time.Time
}

type DeployedChart struct {
	RepoURL         string
	ReleaseName     string
	Namespace       string
	ChartVersion    string
	AppVersion      string
	LastAppliedTime time.Time
}

// ClusterReport holds DryRun reports for a profile on a cluster.
type ClusterReport struct {
	Namespace        string
	Name             string
	CreatedAt        time.Time
	OwnerKind        string
	OwnerName        string
	ClusterNamespace string
	ClusterName      string
	ClusterType      string
	RawYAML          string

	ReleaseReports           []ReleaseReport
	HelmResourceReports      []ResourceReport
	ResourceReports          []ResourceReport
	KustomizeResourceReports []ResourceReport
}

func (r ClusterReport) Key() string { return r.Namespace + "/" + r.Name }

type ReleaseReport struct {
	ReleaseName      string
	ReleaseNamespace string
	ChartVersion     string
	Action           string
	Message          string
}

type ResourceReport struct {
	Group     string
	Version   string
	Kind      string
	Namespace string
	Name      string
	Action    string // No Action, Create, Update, Delete, Conflict, Error
	Message   string
}

// ClusterPromotion represents a progressive multi-stage rollout pipeline.
type ClusterPromotion struct {
	Name        string
	CreatedAt   time.Time
	Labels      map[string]string
	Annotations map[string]string
	RawYAML     string

	SyncMode          SyncMode
	Tier              int32
	HelmCharts        []HelmChartSpec
	PolicyRefs        []PolicyRef
	KustomizationRefs []KustomizationRef

	Stages            []PromotionStage
	CurrentStageName  string
	LastPromotionTime time.Time
}

type PromotionStage struct {
	Name              string
	ClusterSelector   string
	TriggerType       string // "auto", "manual", ""
	ManualApproved    bool
	Delay             string
	PromotionWindow   string
	MaxFailedClusters string

	// Status
	StatusDescription     string
	FailureMessage        string
	LastUpdateReconciled  time.Time
	LastSuccessfulApplied time.Time
	LastStatusCheck       time.Time
	Matching              int32
	Provisioned           int32
	Provisioning          int32
	Pending               int32
	Failed                int32
	FailedClusters        []FailedCluster
	ProvisioningClusters  []ObjectRef
	PendingClusters       []ObjectRef
}

// Classifier represents a Sveltos Classifier (cluster-scoped).
type Classifier struct {
	Name             string
	CreatedAt        time.Time
	Labels           map[string]string
	ClassifierLabels map[string]string
	K8sConstraints   []string
	MatchingClusters []ClusterInfo
	RawYAML          string
}

type ClusterInfo struct {
	Cluster        ObjectRef
	Status         string
	FailureMessage string
}

// EventSource represents a Sveltos EventSource (cluster-scoped).
type EventSource struct {
	Name              string
	CreatedAt         time.Time
	CollectResources  bool
	SelectorCount     int
	HasAggregatedLua  bool
	MessagingCriteria int
	RawYAML           string
}

// ClusterHealthCheck represents a Sveltos ClusterHealthCheck (cluster-scoped).
type ClusterHealthCheck struct {
	Name              string
	CreatedAt         time.Time
	ClusterSelector   string
	LivenessCount     int
	Notifications     []string
	ClusterConditions []ClusterConditionSummary
	RawYAML           string
}

type ClusterConditionSummary struct {
	Cluster  ObjectRef
	Failing  int
	Total    int
	Messages []string
}

// ContextInfo describes a kubeconfig context.
type ContextInfo struct {
	Name      string
	Cluster   string
	Server    string
	Namespace string
	Current   bool
}

// NamespaceInfo summarizes resources in a namespace for the namespace switcher.
type NamespaceInfo struct {
	Name      string // "" for All Namespaces
	Profiles  int
	Summaries int
	Clusters  int
	Errors    int
}

func (n NamespaceInfo) Total() int { return n.Profiles + n.Summaries + n.Clusters }

// Snapshot holds a consistent view of all Sveltos resources from the cluster.
type Snapshot struct {
	Context      string
	FetchedAt    time.Time
	Mode         WatchMode
	WatchState   string // "connected", "reconnecting", "disconnected", "pull"
	WatchEvents  int64
	Namespaces   []string
	Profiles     []Profile
	Summaries    []ClusterSummary
	Clusters     []ManagedCluster
	Configs      []ClusterConfiguration
	Reports      []ClusterReport
	Promotions   []ClusterPromotion
	Classifiers  []Classifier
	EventSources []EventSource
	HealthChecks []ClusterHealthCheck
	MissingCRDs  []string
}

// SummaryRollup aggregates the health of a Profile across its ClusterSummaries & FailedClusters.
type ProfileRollup struct {
	Matching     int
	Provisioned  int
	Provisioning int
	Failed       int
	Blocked      int
	Paused       int
	Drifted      int
	Pending      int
	Conflicts    int
	OutdatedHelm int
	Health       HealthLevel
	TopError     string
	Diagnostics  []Diagnostic
}

// Diagnostic is an actionable issue detected on a Profile, ClusterSummary, Cluster, or Promotion.
type Diagnostic struct {
	Severity string // "ERROR", "WARN", "INFO"
	Source   string // e.g. "Helm/cert-manager", "Resources", "Cluster/prod-eu", "DependsOn"
	Summary  string
	Detail   string
}

func (d Diagnostic) Line() string {
	if d.Detail != "" && d.Detail != d.Summary {
		return fmt.Sprintf("[%s] %s: %s — %s", d.Severity, d.Source, d.Summary, d.Detail)
	}
	return fmt.Sprintf("[%s] %s: %s", d.Severity, d.Source, d.Summary)
}
