package sveltos

import "time"

// DemoSnapshot returns a rich, realistic Sveltos fleet snapshot for --demo mode and UI exploration.
func DemoSnapshot(ctxName string, mode WatchMode) Snapshot {
	now := time.Now()
	maxFails := int64(5)

	clusters := []ManagedCluster{
		{
			Kind: "SveltosCluster", ClusterType: "Sveltos", Namespace: "prod", Name: "eu-west-1",
			CreatedAt: now.Add(-14 * 24 * time.Hour), Version: "v1.31.4", Ready: true,
			ConnectionStatus: "Healthy", PullMode: false, Shard: "eu",
			Labels:  map[string]string{"env": "prod", "region": "eu-west", "tier": "gold"},
			RawYAML: "apiVersion: lib.projectsveltos.io/v1beta1\nkind: SveltosCluster\nmetadata:\n  name: eu-west-1\n  namespace: prod\n  labels:\n    env: prod\n    region: eu-west\nspec:\n  pullMode: false\nstatus:\n  ready: true\n  connectionStatus: Healthy\n  version: v1.31.4\n",
		},
		{
			Kind: "SveltosCluster", ClusterType: "Sveltos", Namespace: "prod", Name: "us-east-1",
			CreatedAt: now.Add(-10 * 24 * time.Hour), Version: "v1.31.4", Ready: true,
			ConnectionStatus: "Healthy", PullMode: true, Shard: "us",
			AgentLastReportTime: now.Add(-18 * time.Second),
			Labels:              map[string]string{"env": "prod", "region": "us-east", "tier": "gold"},
			RawYAML:             "apiVersion: lib.projectsveltos.io/v1beta1\nkind: SveltosCluster\nmetadata:\n  name: us-east-1\n  namespace: prod\nspec:\n  pullMode: true\nstatus:\n  ready: true\n  connectionStatus: Healthy\n  version: v1.31.4\n",
		},
		{
			Kind: "SveltosCluster", ClusterType: "Sveltos", Namespace: "prod", Name: "ap-south-1",
			CreatedAt: now.Add(-7 * 24 * time.Hour), Version: "v1.30.8", Ready: false,
			ConnectionStatus: "Down", ConnectionFailures: 6,
			FailureMessage: "dial tcp 10.42.8.12:6443: i/o timeout (certificate expired or API server unreachable)",
			Labels:         map[string]string{"env": "prod", "region": "ap-south"},
			RawYAML:        "apiVersion: lib.projectsveltos.io/v1beta1\nkind: SveltosCluster\nmetadata:\n  name: ap-south-1\n  namespace: prod\nstatus:\n  ready: false\n  connectionStatus: Down\n  connectionFailures: 6\n",
		},
		{
			Kind: "SveltosCluster", ClusterType: "Sveltos", Namespace: "staging", Name: "stg-eu-1",
			CreatedAt: now.Add(-20 * 24 * time.Hour), Version: "v1.31.4", Ready: true,
			ConnectionStatus: "Healthy", Paused: true,
			ActiveWindowFrom: "0 8 * * 1-5", ActiveWindowTo: "0 18 * * 1-5",
			NextUnpause: now.Add(2 * time.Hour),
			Labels:      map[string]string{"env": "staging", "region": "eu-west"},
			RawYAML:     "apiVersion: lib.projectsveltos.io/v1beta1\nkind: SveltosCluster\nmetadata:\n  name: stg-eu-1\n  namespace: staging\nspec:\n  paused: true\nstatus:\n  ready: true\n  connectionStatus: Healthy\n",
		},
		{
			Kind: "Cluster", ClusterType: "Capi", Namespace: "dev", Name: "dev-sandbox",
			CreatedAt: now.Add(-3 * 24 * time.Hour), Version: "v1.32.0", Ready: true,
			ConnectionStatus: "Healthy",
			Labels:           map[string]string{"env": "dev", "team": "platform"},
			RawYAML:          "apiVersion: cluster.x-k8s.io/v1beta1\nkind: Cluster\nmetadata:\n  name: dev-sandbox\n  namespace: dev\nstatus:\n  phase: Provisioned\n",
		},
	}

	profiles := []Profile{
		{
			Kind: "ClusterProfile", Name: "base-cni-cilium", CreatedAt: now.Add(-15 * 24 * time.Hour),
			ClusterSelector: "env in (prod,staging,dev)", SyncMode: SyncModeContinuousWithDriftDetection, Tier: 10,
			HelmCharts: []HelmChartSpec{
				{RepositoryURL: "https://helm.cilium.io/", RepositoryName: "cilium", ChartName: "cilium/cilium", ChartVersion: "1.16.4", ReleaseName: "cilium", ReleaseNamespace: "kube-system", Action: "Install", Wait: true},
			},
			ValidateHealths: []ValidateHealth{{Name: "cilium-ds-ready", FeatureID: "Helm", Kind: "DaemonSet", Namespace: "kube-system", HasLua: true}},
			MatchingClusters: []ObjectRef{
				{Kind: "SveltosCluster", Namespace: "prod", Name: "eu-west-1"},
				{Kind: "SveltosCluster", Namespace: "prod", Name: "us-east-1"},
				{Kind: "SveltosCluster", Namespace: "staging", Name: "stg-eu-1"},
			},
			RawYAML: "apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterProfile\nmetadata:\n  name: base-cni-cilium\nspec:\n  syncMode: ContinuousWithDriftDetection\n  tier: 10\n",
		},
		{
			Kind: "ClusterProfile", Name: "cert-manager-stack", CreatedAt: now.Add(-12 * 24 * time.Hour),
			ClusterSelector: "env=prod", SyncMode: SyncModeContinuousWithDriftDetection, Tier: 50,
			DependsOn: []string{"base-cni-cilium"}, MaxUpdate: "1",
			TemplateResourceRefs: []TemplateResourceRef{
				{Identifier: "DNSConfig", Resource: ObjectRef{Kind: "ConfigMap", Namespace: "platform", Name: "dns-zones"}},
			},
			HelmCharts: []HelmChartSpec{
				{RepositoryURL: "https://charts.jetstack.io", RepositoryName: "jetstack", ChartName: "jetstack/cert-manager", ChartVersion: "v1.16.1", ReleaseName: "cert-manager", ReleaseNamespace: "cert-manager", Action: "Install", Wait: true, Atomic: true},
			},
			PolicyRefs: []PolicyRef{
				{Kind: "ConfigMap", Namespace: "platform", Name: "cluster-issuers", DeploymentType: "Remote", Tier: 50},
			},
			HealthMonitoring: &HealthMonitoring{Enabled: true, DefaultChecks: true},
			MatchingClusters: []ObjectRef{
				{Kind: "SveltosCluster", Namespace: "prod", Name: "eu-west-1"},
				{Kind: "SveltosCluster", Namespace: "prod", Name: "us-east-1"},
				{Kind: "SveltosCluster", Namespace: "prod", Name: "ap-south-1"},
			},
			UpdatedClusters:  []ObjectRef{{Kind: "SveltosCluster", Namespace: "prod", Name: "eu-west-1"}},
			UpdatingClusters: []ObjectRef{{Kind: "SveltosCluster", Namespace: "prod", Name: "us-east-1"}},
			FailedClusters: []FailedCluster{
				{
					ClusterRef:      ObjectRef{Kind: "SveltosCluster", Namespace: "prod", Name: "ap-south-1"},
					FailureMessage:  "failed to get remote client: cluster connection is Down",
					LastFailureTime: now.Add(-2 * time.Minute),
				},
			},
			RawYAML: "apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterProfile\nmetadata:\n  name: cert-manager-stack\nspec:\n  dependsOn:\n    - base-cni-cilium\n  maxUpdate: 1\n",
		},
		{
			Kind: "ClusterProfile", Name: "ingress-gateway", CreatedAt: now.Add(-9 * 24 * time.Hour),
			ClusterSelector: "env=prod", SyncMode: SyncModeContinuous, Tier: 100,
			DependsOn:              []string{"cert-manager-stack"},
			MaxConsecutiveFailures: &maxFails,
			HelmCharts: []HelmChartSpec{
				{RepositoryURL: "oci://docker.io/envoyproxy/gateway-helm", RepositoryName: "envoy", ChartName: "gateway-helm", ChartVersion: "v1.2.0", ReleaseName: "envoy-gateway", ReleaseNamespace: "gateway-system", Action: "Install", RunTests: true},
			},
			KustomizationRefs: []KustomizationRef{
				{Kind: "GitRepository", Namespace: "flux-system", Name: "platform-infra", Path: "./overlays/gateway", TargetNamespace: "gateway-system", Tier: 100},
			},
			PreDeployChecks: []ValidateHealth{{Name: "crd-gateway-api", FeatureID: "Kustomize", Kind: "CustomResourceDefinition", HasCEL: true}},
			MatchingClusters: []ObjectRef{
				{Kind: "SveltosCluster", Namespace: "prod", Name: "eu-west-1"},
				{Kind: "SveltosCluster", Namespace: "prod", Name: "us-east-1"},
			},
			RawYAML: "apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterProfile\nmetadata:\n  name: ingress-gateway\nspec:\n  dependsOn:\n    - cert-manager-stack\n",
		},
		{
			Kind: "ClusterProfile", Name: "observability-v2", CreatedAt: now.Add(-4 * 24 * time.Hour),
			ClusterSelector: "env in (prod,staging)", SyncMode: SyncModeDryRun, Tier: 100,
			DependsOn:      []string{"base-cni-cilium"},
			TransitionFrom: []string{"observability-v1"},
			HelmCharts: []HelmChartSpec{
				{RepositoryURL: "https://prometheus-community.github.io/helm-charts", RepositoryName: "prom", ChartName: "prom/kube-prometheus-stack", ChartVersion: "65.1.0", ReleaseName: "monitoring", ReleaseNamespace: "monitoring", Action: "Install"},
			},
			MatchingClusters: []ObjectRef{
				{Kind: "SveltosCluster", Namespace: "prod", Name: "eu-west-1"},
				{Kind: "SveltosCluster", Namespace: "staging", Name: "stg-eu-1"},
			},
			RawYAML: "apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterProfile\nmetadata:\n  name: observability-v2\nspec:\n  syncMode: DryRun\n  transitionFrom:\n    - observability-v1\n",
		},
		{
			Kind: "Profile", Namespace: "prod", Name: "payments-app", CreatedAt: now.Add(-6 * 24 * time.Hour),
			ClusterSelector: "tier=gold", SyncMode: SyncModeContinuousWithDriftDetection, Tier: 100, Reloader: true,
			PolicyRefs: []PolicyRef{
				{Kind: "ConfigMap", Namespace: "prod", Name: "payments-manifests", DeploymentType: "Remote", Tier: 100},
				{Kind: "Secret", Namespace: "prod", Name: "payments-tls", DeploymentType: "Remote", Tier: 100},
			},
			MatchingClusters: []ObjectRef{
				{Kind: "SveltosCluster", Namespace: "prod", Name: "eu-west-1"},
				{Kind: "SveltosCluster", Namespace: "prod", Name: "us-east-1"},
			},
			RawYAML: "apiVersion: config.projectsveltos.io/v1beta1\nkind: Profile\nmetadata:\n  name: payments-app\n  namespace: prod\n",
		},
		{
			Kind: "Profile", Namespace: "staging", Name: "checkout-preview", CreatedAt: now.Add(-2 * 24 * time.Hour),
			ClusterSelector: "env=staging", SyncMode: SyncModeContinuous, Tier: 100, Paused: true,
			ReconciliationSuspended: true, SuspensionReason: "Paused by maintenance window",
			Annotations: map[string]string{AnnotationPaused: "true"},
			PolicyRefs:  []PolicyRef{{Kind: "ConfigMap", Namespace: "staging", Name: "checkout-cfg", DeploymentType: "Remote", Tier: 100}},
			MatchingClusters: []ObjectRef{
				{Kind: "SveltosCluster", Namespace: "staging", Name: "stg-eu-1"},
			},
			RawYAML: "apiVersion: config.projectsveltos.io/v1beta1\nkind: Profile\nmetadata:\n  name: checkout-preview\n  namespace: staging\n  annotations:\n    profile.projectsveltos.io/paused: \"true\"\n",
		},
	}

	summaries := []ClusterSummary{
		{
			Namespace: "prod", Name: "base-cni-cilium-sveltos-eu-west-1", CreatedAt: now.Add(-14 * 24 * time.Hour),
			OwnerKind: "ClusterProfile", OwnerName: "base-cni-cilium",
			ClusterNamespace: "prod", ClusterName: "eu-west-1", ClusterType: "Sveltos",
			SyncMode: SyncModeContinuousWithDriftDetection, Tier: 10,
			HelmCharts: profiles[0].HelmCharts, ValidateHealths: profiles[0].ValidateHealths,
			Dependencies: "no dependencies",
			FeatureSummaries: []FeatureSummary{
				{FeatureID: "Helm", Status: StatusProvisioned, Hash: "a1b2c3d4", LastAppliedTime: now.Add(-2 * time.Hour)},
			},
			HelmReleaseSummaries: []HelmReleaseSummary{
				{ReleaseName: "cilium", ReleaseNamespace: "kube-system", Status: "Managing", ChartName: "cilium", ChartVersion: "1.16.4", LatestVersion: "1.16.5"},
			},
			DeployedGVKs: map[string][]string{"Helm": {"DaemonSet.v1.apps", "ConfigMap.v1.", "ServiceAccount.v1."}},
			RawYAML:      "apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterSummary\nmetadata:\n  name: base-cni-cilium-sveltos-eu-west-1\n  namespace: prod\n",
		},
		{
			Namespace: "prod", Name: "cert-manager-stack-sveltos-eu-west-1", CreatedAt: now.Add(-12 * 24 * time.Hour),
			OwnerKind: "ClusterProfile", OwnerName: "cert-manager-stack",
			ClusterNamespace: "prod", ClusterName: "eu-west-1", ClusterType: "Sveltos",
			SyncMode: SyncModeContinuousWithDriftDetection, Tier: 50,
			DependsOn: []string{"base-cni-cilium"}, TemplateResourceRefs: profiles[1].TemplateResourceRefs,
			HelmCharts: profiles[1].HelmCharts, PolicyRefs: profiles[1].PolicyRefs,
			Dependencies: "All dependencies deployed",
			FeatureSummaries: []FeatureSummary{
				{FeatureID: "Helm", Status: StatusProvisioned, Hash: "99aa11bb", LastAppliedTime: now.Add(-40 * time.Minute)},
				{
					FeatureID: "Resources", Status: StatusProvisioned, Hash: "3344eeff", LastAppliedTime: now.Add(-15 * time.Minute),
					DriftHistory: &DriftHistory{
						LastDetectedTime: now.Add(-5 * time.Minute),
						Resources: []DriftedResource{
							{Group: "cert-manager.io", Kind: "ClusterIssuer", Name: "letsencrypt-prod", DetectedTime: now.Add(-5 * time.Minute)},
						},
					},
				},
			},
			HelmReleaseSummaries: []HelmReleaseSummary{
				{ReleaseName: "cert-manager", ReleaseNamespace: "cert-manager", Status: "Managing", ChartName: "cert-manager", ChartVersion: "v1.16.1", LatestVersion: "v1.16.2", NeedsRedeploy: true},
			},
			RawYAML: "apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterSummary\nmetadata:\n  name: cert-manager-stack-sveltos-eu-west-1\n  namespace: prod\n",
		},
		{
			Namespace: "prod", Name: "cert-manager-stack-sveltos-us-east-1", CreatedAt: now.Add(-10 * 24 * time.Hour),
			OwnerKind: "ClusterProfile", OwnerName: "cert-manager-stack",
			ClusterNamespace: "prod", ClusterName: "us-east-1", ClusterType: "Sveltos",
			SyncMode: SyncModeContinuousWithDriftDetection, Tier: 50,
			DependsOn: []string{"base-cni-cilium"}, HelmCharts: profiles[1].HelmCharts, PolicyRefs: profiles[1].PolicyRefs,
			Dependencies: "All dependencies deployed",
			FeatureSummaries: []FeatureSummary{
				{FeatureID: "Helm", Status: StatusProvisioning, Hash: "7788aa11", LastAppliedTime: now.Add(-12 * time.Second)},
				{FeatureID: "Resources", Status: StatusProvisioning, Hash: "12345678", LastAppliedTime: now.Add(-12 * time.Second)},
			},
			HelmReleaseSummaries: []HelmReleaseSummary{
				{ReleaseName: "cert-manager", ReleaseNamespace: "cert-manager", Status: "Managing", ChartName: "cert-manager", ChartVersion: "v1.16.1"},
			},
			RawYAML: "apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterSummary\nmetadata:\n  name: cert-manager-stack-sveltos-us-east-1\n  namespace: prod\n",
		},
		{
			Namespace: "prod", Name: "ingress-gateway-sveltos-eu-west-1", CreatedAt: now.Add(-9 * 24 * time.Hour),
			OwnerKind: "ClusterProfile", OwnerName: "ingress-gateway",
			ClusterNamespace: "prod", ClusterName: "eu-west-1", ClusterType: "Sveltos",
			SyncMode: SyncModeContinuous, Tier: 100,
			DependsOn: []string{"cert-manager-stack"}, HelmCharts: profiles[2].HelmCharts,
			KustomizationRefs: profiles[2].KustomizationRefs, PreDeployChecks: profiles[2].PreDeployChecks,
			Dependencies: "All dependencies deployed",
			FeatureSummaries: []FeatureSummary{
				{
					FeatureID: "Helm", Status: StatusFailed, ConsecutiveFailures: 4,
					FailureReason:   "Conflict",
					FailureMessage:  "helm release gateway-system/envoy-gateway is already managed by ClusterProfile/legacy-ingress (tier 50)",
					LastAppliedTime: now.Add(-1 * time.Minute),
				},
				{
					FeatureID: "Kustomize", Status: StatusFailedNonRetriable, ConsecutiveFailures: 3,
					FailureReason:   "PreDeployCheckFailed",
					FailureMessage:  "preDeployCheck \"crd-gateway-api\": CustomResourceDefinition gateways.gateway.networking.k8s.io not found",
					LastAppliedTime: now.Add(-1 * time.Minute),
				},
			},
			HelmReleaseSummaries: []HelmReleaseSummary{
				{
					ReleaseName: "envoy-gateway", ReleaseNamespace: "gateway-system", Status: "Conflict",
					ChartName: "gateway-helm", ChartVersion: "v1.2.0",
					ConflictMessage: "Release already managed by ClusterProfile legacy-ingress (tier 50 < 100)",
				},
			},
			RawYAML: "apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterSummary\nmetadata:\n  name: ingress-gateway-sveltos-eu-west-1\n  namespace: prod\n",
		},
		{
			Namespace: "prod", Name: "payments-app-sveltos-eu-west-1", CreatedAt: now.Add(-6 * 24 * time.Hour),
			OwnerKind: "Profile", OwnerName: "payments-app",
			ClusterNamespace: "prod", ClusterName: "eu-west-1", ClusterType: "Sveltos",
			SyncMode: SyncModeContinuousWithDriftDetection, Tier: 100,
			PolicyRefs: profiles[4].PolicyRefs, Dependencies: "no dependencies",
			FeatureSummaries: []FeatureSummary{
				{FeatureID: "Resources", Status: StatusProvisioned, Hash: "cafebabe", LastAppliedTime: now.Add(-3 * time.Hour)},
			},
			RawYAML: "apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterSummary\nmetadata:\n  name: payments-app-sveltos-eu-west-1\n  namespace: prod\n",
		},
		{
			Namespace: "staging", Name: "checkout-preview-sveltos-stg-eu-1", CreatedAt: now.Add(-2 * 24 * time.Hour),
			OwnerKind: "Profile", OwnerName: "checkout-preview",
			ClusterNamespace: "staging", ClusterName: "stg-eu-1", ClusterType: "Sveltos",
			SyncMode: SyncModeContinuous, Tier: 100, Paused: true,
			ReconciliationSuspended: true, SuspensionReason: "Cluster stg-eu-1 is paused (activeWindow)",
			PolicyRefs: profiles[5].PolicyRefs,
			FeatureSummaries: []FeatureSummary{
				{FeatureID: "Resources", Status: StatusProvisioned, Hash: "deadbeef", LastAppliedTime: now.Add(-24 * time.Hour)},
			},
			PendingFeatures: []PendingFeature{
				{
					FeatureID: "Resources", Reason: "ConfigurationChanged",
					Items: []PendingItem{
						{Kind: "ConfigMap", Namespace: "staging", Name: "checkout-cfg", Change: "Changed", Detail: "image tag v2.4.1 → v2.5.0"},
					},
				},
			},
			RawYAML: "apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterSummary\nmetadata:\n  name: checkout-preview-sveltos-stg-eu-1\n  namespace: staging\n",
		},
	}

	configs := []ClusterConfiguration{
		{
			Namespace: "prod", Name: "sveltos--eu-west-1", ClusterName: "eu-west-1", ClusterType: "Sveltos",
			Profiles: map[string][]DeployedFeature{
				ProfileKey("ClusterProfile", "", "base-cni-cilium"): {
					{
						FeatureID: "Helm",
						Charts:    []DeployedChart{{RepoURL: "https://helm.cilium.io/", ReleaseName: "cilium", Namespace: "kube-system", ChartVersion: "1.16.4", AppVersion: "1.16.4", LastAppliedTime: now.Add(-2 * time.Hour)}},
					},
				},
				ProfileKey("ClusterProfile", "", "cert-manager-stack"): {
					{
						FeatureID: "Helm",
						Charts:    []DeployedChart{{RepoURL: "https://charts.jetstack.io", ReleaseName: "cert-manager", Namespace: "cert-manager", ChartVersion: "v1.16.1", AppVersion: "v1.16.1", LastAppliedTime: now.Add(-40 * time.Minute)}},
					},
					{
						FeatureID: "Resources",
						Resources: []DeployedResource{
							{Group: "cert-manager.io", Version: "v1", Kind: "ClusterIssuer", Name: "letsencrypt-prod", DeploymentType: "Remote", LastAppliedTime: now.Add(-15 * time.Minute)},
							{Group: "", Version: "v1", Kind: "ConfigMap", Namespace: "cert-manager", Name: "issuer-ca-bundle", DeploymentType: "Remote", LastAppliedTime: now.Add(-15 * time.Minute)},
						},
					},
				},
				ProfileKey("Profile", "prod", "payments-app"): {
					{
						FeatureID: "Resources",
						Resources: []DeployedResource{
							{Group: "apps", Version: "v1", Kind: "Deployment", Namespace: "payments", Name: "payments-api", DeploymentType: "Remote", LastAppliedTime: now.Add(-3 * time.Hour)},
							{Group: "", Version: "v1", Kind: "Service", Namespace: "payments", Name: "payments-api", DeploymentType: "Remote", LastAppliedTime: now.Add(-3 * time.Hour)},
						},
					},
				},
			},
		},
	}

	reports := []ClusterReport{
		{
			Namespace: "prod", Name: "observability-v2-sveltos-eu-west-1", CreatedAt: now.Add(-1 * time.Hour),
			OwnerKind: "ClusterProfile", OwnerName: "observability-v2",
			ClusterNamespace: "prod", ClusterName: "eu-west-1", ClusterType: "Sveltos",
			ReleaseReports: []ReleaseReport{
				{ReleaseName: "monitoring", ReleaseNamespace: "monitoring", ChartVersion: "65.1.0", Action: "Upgrade", Message: "Values changed: retention 15d → 30d"},
			},
			ResourceReports: []ResourceReport{
				{Group: "monitoring.coreos.com", Version: "v1", Kind: "ServiceMonitor", Namespace: "monitoring", Name: "api-metrics", Action: "Create"},
				{Group: "", Version: "v1", Kind: "ConfigMap", Namespace: "monitoring", Name: "grafana-dashboards", Action: "Update"},
			},
			RawYAML: "apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterReport\nmetadata:\n  name: observability-v2-sveltos-eu-west-1\n  namespace: prod\n",
		},
	}

	promotions := []ClusterPromotion{
		{
			Name: "platform-mesh-rollout", CreatedAt: now.Add(-5 * time.Hour),
			SyncMode: SyncModeContinuous, Tier: 50, CurrentStageName: "staging",
			HelmCharts: []HelmChartSpec{{RepositoryName: "istio", ChartName: "istio/istiod", ChartVersion: "1.24.1", ReleaseName: "istiod", ReleaseNamespace: "istio-system", Action: "Install"}},
			Stages: []PromotionStage{
				{
					Name: "dev", ClusterSelector: "env=dev", TriggerType: "auto", Delay: "10m",
					Matching: 1, Provisioned: 1, LastSuccessfulApplied: now.Add(-3 * time.Hour),
					StatusDescription: "Stage completed",
				},
				{
					Name: "staging", ClusterSelector: "env=staging", TriggerType: "manual", ManualApproved: false,
					Matching: 1, Provisioned: 1, LastStatusCheck: now.Add(-30 * time.Second),
					StatusDescription: "Waiting for manual approval to promote to prod",
				},
				{
					Name: "prod", ClusterSelector: "env=prod", TriggerType: "",
					Matching: 3, Pending: 3,
					StatusDescription: "Waiting for staging stage",
				},
			},
			RawYAML: "apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterPromotion\nmetadata:\n  name: platform-mesh-rollout\n",
		},
		{
			Name: "security-policies-q1", CreatedAt: now.Add(-2 * 24 * time.Hour),
			SyncMode: SyncModeContinuousWithDriftDetection, Tier: 20, CurrentStageName: "prod-canary",
			PolicyRefs: []PolicyRef{{Kind: "ConfigMap", Namespace: "security", Name: "kyverno-baseline"}},
			Stages: []PromotionStage{
				{Name: "staging", ClusterSelector: "env=staging", TriggerType: "auto", Matching: 1, Provisioned: 1, LastSuccessfulApplied: now.Add(-20 * time.Hour)},
				{
					Name: "prod-canary", ClusterSelector: "env=prod,region=ap-south", TriggerType: "auto",
					Matching: 1, Failed: 1, FailureMessage: "Cluster prod/ap-south-1 failed: connection Down",
					FailedClusters: []FailedCluster{{ClusterRef: ObjectRef{Kind: "SveltosCluster", Namespace: "prod", Name: "ap-south-1"}, FailureMessage: "connection Down"}},
				},
				{Name: "prod-global", ClusterSelector: "env=prod", Matching: 2, Pending: 2},
			},
			RawYAML: "apiVersion: config.projectsveltos.io/v1beta1\nkind: ClusterPromotion\nmetadata:\n  name: security-policies-q1\n",
		},
	}

	classifiers := []Classifier{
		{
			Name: "k8s-1-31-plus", CreatedAt: now.Add(-30 * 24 * time.Hour),
			ClassifierLabels: map[string]string{"k8s-minor": "1.31+"},
			K8sConstraints:   []string{"GreaterThanOrEqualTo 1.31.0"},
			MatchingClusters: []ClusterInfo{
				{Cluster: ObjectRef{Kind: "SveltosCluster", Namespace: "prod", Name: "eu-west-1"}, Status: "Matched"},
				{Cluster: ObjectRef{Kind: "SveltosCluster", Namespace: "prod", Name: "us-east-1"}, Status: "Matched"},
			},
			RawYAML: "apiVersion: lib.projectsveltos.io/v1beta1\nkind: Classifier\nmetadata:\n  name: k8s-1-31-plus\n",
		},
	}

	eventSources := []EventSource{
		{
			Name: "new-namespace-watcher", CreatedAt: now.Add(-15 * 24 * time.Hour),
			CollectResources: true, SelectorCount: 1, HasAggregatedLua: true,
			RawYAML: "apiVersion: lib.projectsveltos.io/v1beta1\nkind: EventSource\nmetadata:\n  name: new-namespace-watcher\n",
		},
	}

	healthChecks := []ClusterHealthCheck{
		{
			Name: "prod-addon-health", CreatedAt: now.Add(-10 * 24 * time.Hour),
			ClusterSelector: "env=prod", LivenessCount: 3, Notifications: []string{"Slack:ops-alerts"},
			ClusterConditions: []ClusterConditionSummary{
				{Cluster: ObjectRef{Kind: "SveltosCluster", Namespace: "prod", Name: "eu-west-1"}, Total: 3, Failing: 0},
				{Cluster: ObjectRef{Kind: "SveltosCluster", Namespace: "prod", Name: "ap-south-1"}, Total: 3, Failing: 2, Messages: []string{"addon-check: cluster unreachable"}},
			},
			RawYAML: "apiVersion: lib.projectsveltos.io/v1beta1\nkind: ClusterHealthCheck\nmetadata:\n  name: prod-addon-health\n",
		},
	}

	watchState := "connected"
	if mode == ModePull {
		watchState = "pull"
	}

	return Snapshot{
		Context:      ctxName,
		FetchedAt:    now,
		Mode:         mode,
		WatchState:   watchState,
		WatchEvents:  42,
		Namespaces:   []string{"default", "dev", "prod", "projectsveltos", "staging"},
		Profiles:     profiles,
		Summaries:    summaries,
		Clusters:     clusters,
		Configs:      configs,
		Reports:      reports,
		Promotions:   promotions,
		Classifiers:  classifiers,
		EventSources: eventSources,
		HealthChecks: healthChecks,
	}
}
