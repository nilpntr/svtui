package sveltos

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

const (
	AnnotationPaused   = "profile.projectsveltos.io/paused"
	AnnotationRedeploy = "profile.projectsveltos.io/redeploy"
	AnnotationShard    = "sharding.projectsveltos.io/key"
	LabelClusterName   = "projectsveltos.io/cluster-name"
	LabelClusterType   = "projectsveltos.io/cluster-type"
)

// RenderYAML renders an unstructured object as clean YAML with managedFields stripped.
func RenderYAML(u *unstructured.Unstructured) string {
	if u == nil {
		return ""
	}
	cp := u.DeepCopy()
	unstructured.RemoveNestedField(cp.Object, "metadata", "managedFields")
	b, err := yaml.Marshal(cp.Object)
	if err != nil {
		return fmt.Sprintf("# yaml marshal error: %v", err)
	}
	return string(b)
}

func ParseProfile(u *unstructured.Unstructured) Profile {
	p := Profile{
		Kind:        u.GetKind(),
		Namespace:   u.GetNamespace(),
		Name:        u.GetName(),
		UID:         string(u.GetUID()),
		CreatedAt:   u.GetCreationTimestamp().Time,
		Labels:      copyMap(u.GetLabels()),
		Annotations: copyMap(u.GetAnnotations()),
		RawYAML:     RenderYAML(u),
		Tier:        100,
		SyncMode:    SyncModeContinuous,
	}
	if p.Kind == "" {
		if p.Namespace == "" {
			p.Kind = "ClusterProfile"
		} else {
			p.Kind = "Profile"
		}
	}
	if strings.EqualFold(p.Annotations[AnnotationPaused], "true") {
		p.Paused = true
	}

	spec, _ := nestedMap(u.Object, "spec")
	parseProfileSpec(spec, &p)

	status, _ := nestedMap(u.Object, "status")
	p.MatchingClusters = parseObjectRefs(status, "matchingClusters")
	p.UpdatingClusters = parseObjectRefs(nestedMapOrNil(status, "updatingClusters"), "clusters")
	p.UpdatedClusters = parseObjectRefs(nestedMapOrNil(status, "updatedClusters"), "clusters")
	p.FailedClusters = parseFailedClusters(status, "failedClusters")
	p.ReconciliationSuspended = nestedBool(status, "reconciliationSuspended")
	p.SuspensionReason = nestedString(status, "suspensionReason")
	if p.ReconciliationSuspended {
		p.Paused = true
	}
	return p
}

func parseProfileSpec(spec map[string]any, p *Profile) {
	if spec == nil {
		return
	}
	p.ClusterSelector = parseSelector(nestedMapOrNil(spec, "clusterSelector"))
	p.ClusterRefs = parseObjectRefs(spec, "clusterRefs")
	p.SetRefs = nestedStrings(spec, "setRefs")
	if sm := nestedString(spec, "syncMode"); sm != "" {
		p.SyncMode = SyncMode(sm)
	}
	if t, ok := nestedInt64(spec, "tier"); ok && t > 0 {
		p.Tier = int32(t)
	}
	p.ContinueOnConflict = nestedBool(spec, "continueOnConflict")
	p.ContinueOnError = nestedBool(spec, "continueOnError")
	p.MaxUpdate = intOrString(spec["maxUpdate"])
	p.StopMatchingBehavior = nestedString(spec, "stopMatchingBehavior")
	p.Reloader = nestedBool(spec, "reloader")
	if m, ok := nestedInt64(spec, "maxConsecutiveFailures"); ok {
		p.MaxConsecutiveFailures = &m
	}
	p.DependsOn = nestedStrings(spec, "dependsOn")
	p.TransitionFrom = nestedStrings(spec, "transitionFrom")
	p.TemplateResourceRefs = parseTemplateResourceRefs(spec, "templateResourceRefs")
	p.PolicyRefs = parsePolicyRefs(spec, "policyRefs")
	p.HelmCharts = parseHelmCharts(spec, "helmCharts")
	p.KustomizationRefs = parseKustomizationRefs(spec, "kustomizationRefs")
	p.PreDeployChecks = parseValidateHealths(spec, "preDeployChecks")
	p.ValidateHealths = parseValidateHealths(spec, "validateHealths")
	p.PreDeleteChecks = parseValidateHealths(spec, "preDeleteChecks")
	p.PostDeleteChecks = parseValidateHealths(spec, "postDeleteChecks")
	if hm := nestedMapOrNil(spec, "healthMonitoring"); hm != nil {
		defChecks := true
		if b, ok := hm["defaultChecks"].(bool); ok {
			defChecks = b
		}
		p.HealthMonitoring = &HealthMonitoring{
			Enabled:       nestedBool(hm, "enabled"),
			DefaultChecks: defChecks,
			HealthChecks:  nestedStrings(hm, "healthChecks"),
		}
	}
	if patches, ok := spec["patches"].([]any); ok {
		p.PatchesCount = len(patches)
	}
	p.PatchesFrom = parseValueFroms(spec, "patchesFrom")
	if de, ok := spec["driftExclusions"].([]any); ok {
		p.DriftExclusionsCount = len(de)
	}
}

func ParseClusterSummary(u *unstructured.Unstructured) ClusterSummary {
	cs := ClusterSummary{
		Namespace:    u.GetNamespace(),
		Name:         u.GetName(),
		UID:          string(u.GetUID()),
		CreatedAt:    u.GetCreationTimestamp().Time,
		Labels:       copyMap(u.GetLabels()),
		Annotations:  copyMap(u.GetAnnotations()),
		RawYAML:      RenderYAML(u),
		Tier:         100,
		SyncMode:     SyncModeContinuous,
		DeployedGVKs: map[string][]string{},
	}
	if strings.EqualFold(cs.Annotations[AnnotationPaused], "true") {
		cs.Paused = true
	}

	for _, ref := range u.GetOwnerReferences() {
		if ref.Kind == "ClusterProfile" || ref.Kind == "Profile" {
			cs.OwnerKind = ref.Kind
			cs.OwnerName = ref.Name
			break
		}
	}

	spec, _ := nestedMap(u.Object, "spec")
	cs.ClusterNamespace = nestedString(spec, "clusterNamespace")
	cs.ClusterName = nestedString(spec, "clusterName")
	cs.ClusterType = nestedString(spec, "clusterType")
	if cs.ClusterName == "" {
		cs.ClusterName = cs.Labels[LabelClusterName]
	}
	if cs.ClusterType == "" {
		cs.ClusterType = cs.Labels[LabelClusterType]
	}
	if cs.ClusterNamespace == "" {
		cs.ClusterNamespace = cs.Namespace
	}

	if cpSpec := nestedMapOrNil(spec, "clusterProfileSpec"); cpSpec != nil {
		var tmp Profile
		tmp.Tier = 100
		tmp.SyncMode = SyncModeContinuous
		parseProfileSpec(cpSpec, &tmp)
		cs.SyncMode = tmp.SyncMode
		cs.Tier = tmp.Tier
		cs.DependsOn = tmp.DependsOn
		cs.TransitionFrom = tmp.TransitionFrom
		cs.HelmCharts = tmp.HelmCharts
		cs.PolicyRefs = tmp.PolicyRefs
		cs.KustomizationRefs = tmp.KustomizationRefs
		cs.TemplateResourceRefs = tmp.TemplateResourceRefs
		cs.PreDeployChecks = tmp.PreDeployChecks
		cs.ValidateHealths = tmp.ValidateHealths
	}

	status, _ := nestedMap(u.Object, "status")
	cs.Dependencies = nestedString(status, "dependencies")
	cs.FailureMessage = nestedString(status, "failureMessage")
	cs.ReconciliationSuspended = nestedBool(status, "reconciliationSuspended")
	cs.SuspensionReason = nestedString(status, "suspensionReason")
	cs.LastHandledRequest = nestedString(status, "lastHandledRequest")
	cs.NextReconcileTime = nestedTime(status, "nextReconcileTime")
	if cs.ReconciliationSuspended {
		cs.Paused = true
	}

	for _, item := range nestedSlice(status, "featureSummaries") {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		fs := FeatureSummary{
			FeatureID:       nestedString(m, "featureID"),
			Status:          FeatureStatus(nestedString(m, "status")),
			Hash:            shortHash(nestedString(m, "hash")),
			FailureReason:   nestedString(m, "failureReason"),
			FailureMessage:  nestedString(m, "failureMessage"),
			LastAppliedTime: nestedTime(m, "lastAppliedTime"),
		}
		if cf, ok := nestedInt64(m, "consecutiveFailures"); ok && cf > 0 {
			fs.ConsecutiveFailures = uint64(cf)
		}
		if dh := nestedMapOrNil(m, "driftHistory"); dh != nil {
			d := &DriftHistory{
				LastDetectedTime: nestedTime(dh, "lastDetectedTime"),
				Truncated:        nestedBool(dh, "truncated"),
			}
			for _, ri := range nestedSlice(dh, "resources") {
				rm, ok := ri.(map[string]any)
				if !ok {
					continue
				}
				d.Resources = append(d.Resources, DriftedResource{
					Group:                nestedString(rm, "group"),
					Kind:                 nestedString(rm, "kind"),
					Namespace:            nestedString(rm, "namespace"),
					Name:                 nestedString(rm, "name"),
					HelmReleaseNamespace: nestedString(rm, "helmReleaseNamespace"),
					HelmReleaseName:      nestedString(rm, "helmReleaseName"),
					DetectedTime:         nestedTime(rm, "detectedTime"),
				})
			}
			fs.DriftHistory = d
		}
		for _, rh := range nestedSlice(m, "referenceHashes") {
			rm, ok := rh.(map[string]any)
			if !ok {
				continue
			}
			fs.ReferenceHashes = append(fs.ReferenceHashes, ReferenceHash{
				Source:    nestedString(rm, "source"),
				Kind:      nestedString(rm, "kind"),
				Namespace: nestedString(rm, "namespace"),
				Name:      nestedString(rm, "name"),
				Hash:      nestedString(rm, "hash"),
			})
		}
		cs.FeatureSummaries = append(cs.FeatureSummaries, fs)
	}

	for _, item := range nestedSlice(status, "helmReleaseSummaries") {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		cs.HelmReleaseSummaries = append(cs.HelmReleaseSummaries, HelmReleaseSummary{
			ReleaseName:        nestedString(m, "releaseName"),
			ReleaseNamespace:   nestedString(m, "releaseNamespace"),
			Status:             nestedString(m, "status"),
			ConflictMessage:    nestedString(m, "conflictMessage"),
			FailureMessage:     nestedString(m, "failureMessage"),
			ChartName:          nestedString(m, "chartName"),
			RepositoryName:     nestedString(m, "repositoryName"),
			RepoURL:            nestedString(m, "repoURL"),
			ChartVersion:       nestedString(m, "chartVersion"),
			LatestVersion:      nestedString(m, "latestVersion"),
			LatestPatchVersion: nestedString(m, "latestPatchVersion"),
			NeedsRedeploy:      nestedBool(m, "needsRedeploy"),
		})
	}

	for _, item := range nestedSlice(status, "deployedGVKs") {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		fid := nestedString(m, "featureID")
		gvks := nestedStrings(m, "deployedGroupVersionKind")
		if fid != "" {
			cs.DeployedGVKs[fid] = gvks
		}
	}

	for _, item := range nestedSlice(status, "pendingFeatures") {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		pf := PendingFeature{
			FeatureID:      nestedString(m, "featureID"),
			Reason:         nestedString(m, "reason"),
			Message:        nestedString(m, "message"),
			ItemsTruncated: nestedBool(m, "itemsTruncated"),
		}
		for _, pi := range nestedSlice(m, "items") {
			pm, ok := pi.(map[string]any)
			if !ok {
				continue
			}
			pf.Items = append(pf.Items, PendingItem{
				Kind:      nestedString(pm, "kind"),
				Namespace: nestedString(pm, "namespace"),
				Name:      nestedString(pm, "name"),
				Change:    nestedString(pm, "change"),
				Detail:    nestedString(pm, "detail"),
			})
		}
		cs.PendingFeatures = append(cs.PendingFeatures, pf)
	}

	return cs
}

func ParseSveltosCluster(u *unstructured.Unstructured) ManagedCluster {
	c := ManagedCluster{
		Kind:        "SveltosCluster",
		ClusterType: "Sveltos",
		Namespace:   u.GetNamespace(),
		Name:        u.GetName(),
		CreatedAt:   u.GetCreationTimestamp().Time,
		Labels:      copyMap(u.GetLabels()),
		Annotations: copyMap(u.GetAnnotations()),
		RawYAML:     RenderYAML(u),
	}
	c.Shard = c.Annotations[AnnotationShard]
	spec, _ := nestedMap(u.Object, "spec")
	c.Paused = nestedBool(spec, "paused")
	c.PullMode = nestedBool(spec, "pullMode")
	c.KubeconfigName = nestedString(spec, "kubeconfigName")
	if wi := nestedMapOrNil(spec, "workloadIdentity"); wi != nil {
		c.WorkloadIdentity = nestedString(wi, "provider")
	}
	if aw := nestedMapOrNil(spec, "activeWindow"); aw != nil {
		c.ActiveWindowFrom = nestedString(aw, "from")
		c.ActiveWindowTo = nestedString(aw, "to")
	}
	if tr := nestedMapOrNil(spec, "tokenRequestRenewalOption"); tr != nil {
		c.TokenRenewal = nestedString(tr, "renewTokenRequestInterval")
	}

	status, _ := nestedMap(u.Object, "status")
	c.Version = nestedString(status, "version")
	c.Ready = nestedBool(status, "ready")
	c.ConnectionStatus = nestedString(status, "connectionStatus")
	if cf, ok := nestedInt64(status, "connectionFailures"); ok {
		c.ConnectionFailures = int(cf)
	}
	c.FailureMessage = nestedString(status, "failureMessage")
	c.AgentLastReportTime = nestedTime(status, "agentLastReportTime")
	c.NextPause = nestedTime(status, "nextPause")
	c.NextUnpause = nestedTime(status, "nextUnpause")
	return c
}

func ParseCAPICluster(u *unstructured.Unstructured) ManagedCluster {
	c := ManagedCluster{
		Kind:        "Cluster",
		ClusterType: "Capi",
		Namespace:   u.GetNamespace(),
		Name:        u.GetName(),
		CreatedAt:   u.GetCreationTimestamp().Time,
		Labels:      copyMap(u.GetLabels()),
		Annotations: copyMap(u.GetAnnotations()),
		RawYAML:     RenderYAML(u),
	}
	c.Shard = c.Annotations[AnnotationShard]
	spec, _ := nestedMap(u.Object, "spec")
	c.Paused = nestedBool(spec, "paused")
	status, _ := nestedMap(u.Object, "status")
	phase := nestedString(status, "phase")
	c.Ready = strings.EqualFold(phase, "Provisioned") || nestedBool(status, "controlPlaneReady")
	if c.Ready {
		c.ConnectionStatus = "Healthy"
	}
	c.Version = nestedString(nestedMapOrNil(spec, "topology"), "version")
	return c
}

func ParseClusterConfiguration(u *unstructured.Unstructured) ClusterConfiguration {
	cc := ClusterConfiguration{
		Namespace:   u.GetNamespace(),
		Name:        u.GetName(),
		ClusterName: u.GetLabels()[LabelClusterName],
		ClusterType: u.GetLabels()[LabelClusterType],
		Profiles:    map[string][]DeployedFeature{},
	}
	if cc.ClusterName == "" {
		// Sveltos names ClusterConfiguration "<type>--<clusterName>"
		if parts := strings.SplitN(cc.Name, "--", 2); len(parts) == 2 {
			cc.ClusterType = parts[0]
			cc.ClusterName = parts[1]
		}
	}
	status, _ := nestedMap(u.Object, "status")
	parseFeatures := func(list []any) []DeployedFeature {
		var out []DeployedFeature
		for _, item := range list {
			fm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			df := DeployedFeature{FeatureID: nestedString(fm, "featureID")}
			for _, ri := range nestedSlice(fm, "resources") {
				rm, ok := ri.(map[string]any)
				if !ok {
					continue
				}
				df.Resources = append(df.Resources, DeployedResource{
					Group:           nestedString(rm, "group"),
					Version:         nestedString(rm, "version"),
					Kind:            nestedString(rm, "kind"),
					Namespace:       nestedString(rm, "namespace"),
					Name:            nestedString(rm, "name"),
					DeploymentType:  nestedString(rm, "deploymentType"),
					LastAppliedTime: nestedTime(rm, "lastAppliedTime"),
				})
			}
			for _, ci := range nestedSlice(fm, "charts") {
				cm, ok := ci.(map[string]any)
				if !ok {
					continue
				}
				df.Charts = append(df.Charts, DeployedChart{
					RepoURL:         nestedString(cm, "repoURL"),
					ReleaseName:     nestedString(cm, "releaseName"),
					Namespace:       nestedString(cm, "namespace"),
					ChartVersion:    nestedString(cm, "chartVersion"),
					AppVersion:      nestedString(cm, "appVersion"),
					LastAppliedTime: nestedTime(cm, "lastAppliedTime"),
				})
			}
			out = append(out, df)
		}
		return out
	}

	for _, item := range nestedSlice(status, "clusterProfileResources") {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name := nestedString(m, "clusterProfileName")
		feats := parseFeatures(nestedSlice(m, "Features"))
		if len(feats) == 0 {
			feats = parseFeatures(nestedSlice(m, "features"))
		}
		cc.Profiles[ProfileKey("ClusterProfile", "", name)] = feats
	}
	for _, item := range nestedSlice(status, "profileResources") {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name := nestedString(m, "profileName")
		feats := parseFeatures(nestedSlice(m, "Features"))
		if len(feats) == 0 {
			feats = parseFeatures(nestedSlice(m, "features"))
		}
		cc.Profiles[ProfileKey("Profile", cc.Namespace, name)] = feats
	}
	return cc
}

func ParseClusterReport(u *unstructured.Unstructured) ClusterReport {
	r := ClusterReport{
		Namespace:   u.GetNamespace(),
		Name:        u.GetName(),
		CreatedAt:   u.GetCreationTimestamp().Time,
		ClusterType: u.GetLabels()[LabelClusterType],
		RawYAML:     RenderYAML(u),
	}
	for _, ref := range u.GetOwnerReferences() {
		if ref.Kind == "ClusterProfile" || ref.Kind == "Profile" {
			r.OwnerKind = ref.Kind
			r.OwnerName = ref.Name
			break
		}
	}
	spec, _ := nestedMap(u.Object, "spec")
	r.ClusterNamespace = nestedString(spec, "clusterNamespace")
	r.ClusterName = nestedString(spec, "clusterName")
	if r.ClusterNamespace == "" {
		r.ClusterNamespace = r.Namespace
	}

	status, _ := nestedMap(u.Object, "status")
	for _, item := range nestedSlice(status, "releaseReports") {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		r.ReleaseReports = append(r.ReleaseReports, ReleaseReport{
			ReleaseName:      nestedString(m, "chartName"),
			ReleaseNamespace: nestedString(m, "releaseNamespace"),
			ChartVersion:     nestedString(m, "chartVersion"),
			Action:           nestedString(m, "action"),
			Message:          nestedString(m, "message"),
		})
	}
	r.HelmResourceReports = parseResourceReports(nestedSlice(status, "helmResourceReports"))
	r.ResourceReports = parseResourceReports(nestedSlice(status, "resourceReports"))
	r.KustomizeResourceReports = parseResourceReports(nestedSlice(status, "kustomizeResourceReports"))
	return r
}

func parseResourceReports(list []any) []ResourceReport {
	var out []ResourceReport
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		res := nestedMapOrNil(m, "resource")
		out = append(out, ResourceReport{
			Group:     nestedString(res, "group"),
			Version:   nestedString(res, "version"),
			Kind:      nestedString(res, "kind"),
			Namespace: nestedString(res, "namespace"),
			Name:      nestedString(res, "name"),
			Action:    nestedString(m, "action"),
			Message:   nestedString(m, "message"),
		})
	}
	return out
}

func ParseClusterPromotion(u *unstructured.Unstructured) ClusterPromotion {
	cp := ClusterPromotion{
		Name:        u.GetName(),
		CreatedAt:   u.GetCreationTimestamp().Time,
		Labels:      copyMap(u.GetLabels()),
		Annotations: copyMap(u.GetAnnotations()),
		RawYAML:     RenderYAML(u),
		SyncMode:    SyncModeContinuous,
		Tier:        100,
	}
	spec, _ := nestedMap(u.Object, "spec")
	if ps := nestedMapOrNil(spec, "profileSpec"); ps != nil {
		var tmp Profile
		tmp.Tier = 100
		tmp.SyncMode = SyncModeContinuous
		parseProfileSpec(ps, &tmp)
		cp.SyncMode = tmp.SyncMode
		cp.Tier = tmp.Tier
		cp.HelmCharts = tmp.HelmCharts
		cp.PolicyRefs = tmp.PolicyRefs
		cp.KustomizationRefs = tmp.KustomizationRefs
	}

	status, _ := nestedMap(u.Object, "status")
	cp.CurrentStageName = nestedString(status, "currentStageName")
	cp.LastPromotionTime = nestedTime(status, "lastPromotionTime")

	statusByName := map[string]map[string]any{}
	for _, s := range nestedSlice(status, "stages") {
		if sm, ok := s.(map[string]any); ok {
			statusByName[nestedString(sm, "name")] = sm
		}
	}

	for _, s := range nestedSlice(spec, "stages") {
		sm, ok := s.(map[string]any)
		if !ok {
			continue
		}
		st := PromotionStage{
			Name:              nestedString(sm, "name"),
			ClusterSelector:   parseSelector(nestedMapOrNil(sm, "clusterSelector")),
			MaxFailedClusters: intOrString(sm["maxFailedClusters"]),
		}
		if trig := nestedMapOrNil(sm, "trigger"); trig != nil {
			if auto := nestedMapOrNil(trig, "auto"); auto != nil {
				st.TriggerType = "auto"
				st.Delay = nestedString(auto, "delay")
				if pw := nestedMapOrNil(auto, "promotionWindow"); pw != nil {
					st.PromotionWindow = nestedString(pw, "from") + " → " + nestedString(pw, "to")
				}
			} else if man := nestedMapOrNil(trig, "manual"); man != nil {
				st.TriggerType = "manual"
				st.Delay = nestedString(man, "delay")
				st.ManualApproved = nestedBool(man, "approved")
			}
		}
		if stm := statusByName[st.Name]; stm != nil {
			st.StatusDescription = nestedString(stm, "currentStatusDescription")
			st.FailureMessage = nestedString(stm, "failureMessage")
			st.LastUpdateReconciled = nestedTime(stm, "lastUpdateReconciledTime")
			st.LastSuccessfulApplied = nestedTime(stm, "lastSuccessfulAppliedTime")
			st.LastStatusCheck = nestedTime(stm, "lastStatusCheckTime")
			if counts := nestedMapOrNil(stm, "clusterCounts"); counts != nil {
				if v, ok := nestedInt64(counts, "matching"); ok {
					st.Matching = int32(v)
				}
				if v, ok := nestedInt64(counts, "provisioned"); ok {
					st.Provisioned = int32(v)
				}
				if v, ok := nestedInt64(counts, "provisioning"); ok {
					st.Provisioning = int32(v)
				}
				if v, ok := nestedInt64(counts, "pending"); ok {
					st.Pending = int32(v)
				}
				if v, ok := nestedInt64(counts, "failed"); ok {
					st.Failed = int32(v)
				}
			}
			st.FailedClusters = parseFailedClusters(stm, "failedClusters")
			st.ProvisioningClusters = parseObjectRefs(stm, "provisioningClusters")
			st.PendingClusters = parseObjectRefs(stm, "pendingClusters")
		}
		cp.Stages = append(cp.Stages, st)
	}
	return cp
}

func ParseClassifier(u *unstructured.Unstructured) Classifier {
	c := Classifier{
		Name:             u.GetName(),
		CreatedAt:        u.GetCreationTimestamp().Time,
		Labels:           copyMap(u.GetLabels()),
		ClassifierLabels: map[string]string{},
		RawYAML:          RenderYAML(u),
	}
	spec, _ := nestedMap(u.Object, "spec")
	for _, cl := range nestedSlice(spec, "classifierLabels") {
		if m, ok := cl.(map[string]any); ok {
			c.ClassifierLabels[nestedString(m, "key")] = nestedString(m, "value")
		}
	}
	for _, kv := range nestedSlice(spec, "kubernetesVersionConstraints") {
		if m, ok := kv.(map[string]any); ok {
			c.K8sConstraints = append(c.K8sConstraints, nestedString(m, "comparison")+" "+nestedString(m, "version"))
		}
	}
	status, _ := nestedMap(u.Object, "status")
	for _, mc := range nestedSlice(status, "machingClusterStatuses") {
		parseClassifierStatus(mc, &c)
	}
	for _, mc := range nestedSlice(status, "matchingClusterStatuses") {
		parseClassifierStatus(mc, &c)
	}
	return c
}

func parseClassifierStatus(item any, c *Classifier) {
	m, ok := item.(map[string]any)
	if !ok {
		return
	}
	ref := parseObjectRef(nestedMapOrNil(m, "clusterRef"))
	c.MatchingClusters = append(c.MatchingClusters, ClusterInfo{
		Cluster: ref,
		Status:  "Matched",
	})
}

func ParseEventSource(u *unstructured.Unstructured) EventSource {
	es := EventSource{
		Name:      u.GetName(),
		CreatedAt: u.GetCreationTimestamp().Time,
		RawYAML:   RenderYAML(u),
	}
	spec, _ := nestedMap(u.Object, "spec")
	es.CollectResources = nestedBool(spec, "collectResources")
	es.SelectorCount = len(nestedSlice(spec, "resourceSelectors"))
	es.HasAggregatedLua = nestedString(spec, "aggregatedSelection") != ""
	es.MessagingCriteria = len(nestedSlice(spec, "messagingMatchCriteria"))
	return es
}

func ParseClusterHealthCheck(u *unstructured.Unstructured) ClusterHealthCheck {
	chc := ClusterHealthCheck{
		Name:      u.GetName(),
		CreatedAt: u.GetCreationTimestamp().Time,
		RawYAML:   RenderYAML(u),
	}
	spec, _ := nestedMap(u.Object, "spec")
	chc.ClusterSelector = parseSelector(nestedMapOrNil(spec, "clusterSelector"))
	chc.LivenessCount = len(nestedSlice(spec, "livenessChecks"))
	for _, n := range nestedSlice(spec, "notifications") {
		if m, ok := n.(map[string]any); ok {
			chc.Notifications = append(chc.Notifications, nestedString(m, "type")+":"+nestedString(m, "name"))
		}
	}
	status, _ := nestedMap(u.Object, "status")
	for _, cc := range nestedSlice(status, "clusterConditions") {
		m, ok := cc.(map[string]any)
		if !ok {
			continue
		}
		ccs := ClusterConditionSummary{
			Cluster: parseObjectRef(nestedMapOrNil(m, "clusterInfo")),
		}
		if ci := nestedMapOrNil(m, "clusterInfo"); ci != nil {
			if ref := nestedMapOrNil(ci, "cluster"); ref != nil {
				ccs.Cluster = parseObjectRef(ref)
			}
		}
		for _, cond := range nestedSlice(m, "conditions") {
			cm, ok := cond.(map[string]any)
			if !ok {
				continue
			}
			ccs.Total++
			if !strings.EqualFold(nestedString(cm, "status"), "True") {
				ccs.Failing++
				if msg := nestedString(cm, "message"); msg != "" {
					ccs.Messages = append(ccs.Messages, nestedString(cm, "name")+": "+msg)
				}
			}
		}
		chc.ClusterConditions = append(chc.ClusterConditions, ccs)
	}
	return chc
}

// --- low-level unstructured helpers ---

func nestedMap(m map[string]any, key string) (map[string]any, bool) {
	if m == nil {
		return nil, false
	}
	v, ok := m[key].(map[string]any)
	return v, ok
}

func nestedMapOrNil(m map[string]any, key string) map[string]any {
	v, _ := nestedMap(m, key)
	return v
}

func nestedSlice(m map[string]any, key string) []any {
	if m == nil {
		return nil
	}
	v, _ := m[key].([]any)
	return v
}

func nestedString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func nestedBool(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	b, _ := m[key].(bool)
	return b
}

func nestedInt64(m map[string]any, key string) (int64, bool) {
	if m == nil {
		return 0, false
	}
	switch v := m[key].(type) {
	case int64:
		return v, true
	case int:
		return int64(v), true
	case float64:
		return int64(v), true
	}
	return 0, false
}

func nestedStrings(m map[string]any, key string) []string {
	raw := nestedSlice(m, key)
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, x := range raw {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func nestedTime(m map[string]any, key string) time.Time {
	s := nestedString(m, key)
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

func intOrString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case int64:
		return fmt.Sprintf("%d", x)
	case float64:
		return fmt.Sprintf("%d", int64(x))
	}
	return ""
}

func copyMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	cp := make(map[string]string, len(m))
	for k, v := range m {
		cp[k] = v
	}
	return cp
}

func parseSelector(sel map[string]any) string {
	if len(sel) == 0 {
		return ""
	}
	var parts []string
	if ml := nestedMapOrNil(sel, "matchLabels"); len(ml) > 0 {
		keys := make([]string, 0, len(ml))
		for k := range ml {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%v", k, ml[k]))
		}
	}
	for _, expr := range nestedSlice(sel, "matchExpressions") {
		em, ok := expr.(map[string]any)
		if !ok {
			continue
		}
		k := nestedString(em, "key")
		op := nestedString(em, "operator")
		vals := nestedStrings(em, "values")
		if len(vals) > 0 {
			parts = append(parts, fmt.Sprintf("%s %s (%s)", k, op, strings.Join(vals, ",")))
		} else {
			parts = append(parts, fmt.Sprintf("%s %s", k, op))
		}
	}
	return strings.Join(parts, ", ")
}

func parseObjectRef(m map[string]any) ObjectRef {
	if m == nil {
		return ObjectRef{}
	}
	return ObjectRef{
		Kind:       nestedString(m, "kind"),
		APIVersion: nestedString(m, "apiVersion"),
		Namespace:  nestedString(m, "namespace"),
		Name:       nestedString(m, "name"),
	}
}

func parseObjectRefs(m map[string]any, key string) []ObjectRef {
	var out []ObjectRef
	for _, item := range nestedSlice(m, key) {
		if rm, ok := item.(map[string]any); ok {
			out = append(out, parseObjectRef(rm))
		}
	}
	return out
}

func parseFailedClusters(m map[string]any, key string) []FailedCluster {
	var out []FailedCluster
	for _, item := range nestedSlice(m, key) {
		fm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, FailedCluster{
			ClusterRef:      parseObjectRef(nestedMapOrNil(fm, "clusterRef")),
			FailureMessage:  nestedString(fm, "failureMessage"),
			LastFailureTime: nestedTime(fm, "lastFailureTime"),
		})
	}
	return out
}

func parseValueFroms(m map[string]any, key string) []ValueFrom {
	var out []ValueFrom
	for _, item := range nestedSlice(m, key) {
		vm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, ValueFrom{
			Kind:      nestedString(vm, "kind"),
			Namespace: nestedString(vm, "namespace"),
			Name:      nestedString(vm, "name"),
			Optional:  nestedBool(vm, "optional"),
		})
	}
	return out
}

func parseTemplateResourceRefs(m map[string]any, key string) []TemplateResourceRef {
	var out []TemplateResourceRef
	for _, item := range nestedSlice(m, key) {
		tm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, TemplateResourceRef{
			Identifier:          nestedString(tm, "identifier"),
			Resource:            parseObjectRef(nestedMapOrNil(tm, "resource")),
			Optional:            nestedBool(tm, "optional"),
			IgnoreStatusChanges: nestedBool(tm, "ignoreStatusChanges"),
			WatchFields:         nestedStrings(tm, "watchFields"),
		})
	}
	return out
}

func parsePolicyRefs(m map[string]any, key string) []PolicyRef {
	var out []PolicyRef
	for _, item := range nestedSlice(m, key) {
		pm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		pr := PolicyRef{
			Kind:           nestedString(pm, "kind"),
			Namespace:      nestedString(pm, "namespace"),
			Name:           nestedString(pm, "name"),
			Path:           nestedString(pm, "path"),
			DeploymentType: nestedString(pm, "deploymentType"),
			Optional:       nestedBool(pm, "optional"),
			Force:          nestedBool(pm, "force"),
			Tier:           100,
		}
		if t, ok := nestedInt64(pm, "tier"); ok && t > 0 {
			pr.Tier = int32(t)
		}
		if ru := nestedMapOrNil(pm, "remoteURL"); ru != nil {
			pr.RemoteURL = nestedString(ru, "url")
		}
		out = append(out, pr)
	}
	return out
}

func parseHelmCharts(m map[string]any, key string) []HelmChartSpec {
	var out []HelmChartSpec
	for _, item := range nestedSlice(m, key) {
		hm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		hc := HelmChartSpec{
			RepositoryURL:    nestedString(hm, "repositoryURL"),
			RepositoryName:   nestedString(hm, "repositoryName"),
			ChartName:        nestedString(hm, "chartName"),
			ChartVersion:     nestedString(hm, "chartVersion"),
			ReleaseName:      nestedString(hm, "releaseName"),
			ReleaseNamespace: nestedString(hm, "releaseNamespace"),
			Action:           nestedString(hm, "helmChartAction"),
			HasValues:        nestedString(hm, "values") != "",
			ValuesFrom:       parseValueFroms(hm, "valuesFrom"),
			HasCredentials:   nestedMapOrNil(hm, "registryCredentialsConfig") != nil,
		}
		if hc.Action == "" {
			hc.Action = "Install"
		}
		if opts := nestedMapOrNil(hm, "options"); opts != nil {
			hc.Wait = nestedBool(opts, "wait")
			hc.Atomic = nestedBool(opts, "atomic")
			hc.RunTests = nestedBool(opts, "runTests")
			hc.SkipCRDs = nestedBool(opts, "skipCRDs")
		}
		out = append(out, hc)
	}
	return out
}

func parseKustomizationRefs(m map[string]any, key string) []KustomizationRef {
	var out []KustomizationRef
	for _, item := range nestedSlice(m, key) {
		km, ok := item.(map[string]any)
		if !ok {
			continue
		}
		kr := KustomizationRef{
			Kind:            nestedString(km, "kind"),
			Namespace:       nestedString(km, "namespace"),
			Name:            nestedString(km, "name"),
			Path:            nestedString(km, "path"),
			TargetNamespace: nestedString(km, "targetNamespace"),
			DeploymentType:  nestedString(km, "deploymentType"),
			Optional:        nestedBool(km, "optional"),
			Components:      nestedStrings(km, "components"),
			ValuesFrom:      parseValueFroms(km, "valuesFrom"),
			Tier:            100,
		}
		if t, ok := nestedInt64(km, "tier"); ok && t > 0 {
			kr.Tier = int32(t)
		}
		if ru := nestedMapOrNil(km, "remoteURL"); ru != nil {
			kr.RemoteURL = nestedString(ru, "url")
		}
		out = append(out, kr)
	}
	return out
}

func parseValidateHealths(m map[string]any, key string) []ValidateHealth {
	var out []ValidateHealth
	for _, item := range nestedSlice(m, key) {
		vm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, ValidateHealth{
			Name:      nestedString(vm, "name"),
			FeatureID: nestedString(vm, "featureID"),
			Kind:      nestedString(vm, "kind"),
			Namespace: nestedString(vm, "namespace"),
			HasLua:    nestedString(vm, "script") != "",
			HasCEL:    len(nestedSlice(vm, "evaluateCEL")) > 0,
			HasJob:    nestedMapOrNil(vm, "jobCheck") != nil,
			HasMetric: nestedMapOrNil(vm, "metricSource") != nil,
		})
	}
	return out
}

func shortHash(b64 string) string {
	if b64 == "" {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		if len(b64) > 8 {
			return b64[:8]
		}
		return b64
	}
	h := hex.EncodeToString(raw)
	if len(h) > 8 {
		return h[:8]
	}
	return h
}
