package sveltos

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// FeatureIsFailed reports whether a FeatureStatus represents a failure.
func FeatureIsFailed(s FeatureStatus) bool {
	return s == StatusFailed || s == StatusFailedNonRetriable
}

// FeatureIsActive reports whether a FeatureStatus is in-flight.
func FeatureIsActive(s FeatureStatus) bool {
	return s == StatusProvisioning || s == StatusRemoving || s == StatusAgentRemoving
}

// FeatureDriftLastDetected returns the most recent drift detection timestamp recorded on fs.
func FeatureDriftLastDetected(fs FeatureSummary) time.Time {
	if fs.DriftHistory == nil {
		return time.Time{}
	}
	latest := fs.DriftHistory.LastDetectedTime
	for _, dr := range fs.DriftHistory.Resources {
		if dr.DetectedTime.After(latest) {
			latest = dr.DetectedTime
		}
	}
	return latest
}

// DriftedResourceIsActive reports whether a recorded drift entry has not yet been
// corrected by a subsequent successful apply. Sveltos DriftHistory is append-only
// and retains resolved entries after redeploy.
func DriftedResourceIsActive(fs FeatureSummary, dr DriftedResource) bool {
	if fs.Status == StatusProvisioned && !fs.LastAppliedTime.IsZero() {
		ts := dr.DetectedTime
		if ts.IsZero() && fs.DriftHistory != nil {
			ts = fs.DriftHistory.LastDetectedTime
		}
		if !ts.IsZero() && !ts.After(fs.LastAppliedTime) {
			return false
		}
	}
	return true
}

// FeatureActiveDriftedResources returns only drift records that have not been
// superseded by a newer successful Provisioned apply.
func FeatureActiveDriftedResources(fs FeatureSummary) []DriftedResource {
	if fs.DriftHistory == nil || len(fs.DriftHistory.Resources) == 0 {
		return nil
	}
	if fs.Status != StatusProvisioned || fs.LastAppliedTime.IsZero() {
		return fs.DriftHistory.Resources
	}
	if last := FeatureDriftLastDetected(fs); !last.IsZero() && !last.After(fs.LastAppliedTime) {
		return nil
	}
	var active []DriftedResource
	for _, dr := range fs.DriftHistory.Resources {
		if DriftedResourceIsActive(fs, dr) {
			active = append(active, dr)
		}
	}
	return active
}

// FeatureHasActiveDrift reports whether fs has any uncorrected configuration drift.
func FeatureHasActiveDrift(fs FeatureSummary) bool {
	return len(FeatureActiveDriftedResources(fs)) > 0
}

// SummaryHealth computes the overall health level and structured diagnostics of a ClusterSummary.
func SummaryHealth(cs ClusterSummary) (HealthLevel, []Diagnostic) {
	var diags []Diagnostic
	failed := false
	progressing := false
	warn := false

	if cs.FailureMessage != "" {
		failed = true
		diags = append(diags, Diagnostic{
			Severity: "ERROR",
			Source:   "ClusterSummary",
			Summary:  "Reconciliation failed",
			Detail:   cs.FailureMessage,
		})
	}

	if cs.Dependencies != "" && !strings.EqualFold(cs.Dependencies, "no dependencies") &&
		!strings.Contains(strings.ToLower(cs.Dependencies), "all dependencies deployed") &&
		!strings.Contains(strings.ToLower(cs.Dependencies), "satisfied") {
		warn = true
		diags = append(diags, Diagnostic{
			Severity: "WARN",
			Source:   "Dependencies",
			Summary:  cs.Dependencies,
		})
	}

	if cs.ReconciliationSuspended || cs.Paused {
		reason := cs.SuspensionReason
		if reason == "" {
			reason = "Reconciliation is paused"
		}
		diags = append(diags, Diagnostic{
			Severity: "INFO",
			Source:   "Paused",
			Summary:  reason,
		})
	}

	for _, fs := range cs.FeatureSummaries {
		switch {
		case FeatureIsFailed(fs.Status):
			failed = true
			summary := string(fs.Status)
			if fs.FailureReason != "" {
				summary += " (" + fs.FailureReason + ")"
			}
			if fs.ConsecutiveFailures > 1 {
				summary += fmt.Sprintf(" ×%d", fs.ConsecutiveFailures)
			}
			diags = append(diags, Diagnostic{
				Severity: "ERROR",
				Source:   fs.FeatureID,
				Summary:  summary,
				Detail:   fs.FailureMessage,
			})
		case fs.Status == StatusBlocked:
			warn = true
			diags = append(diags, Diagnostic{
				Severity: "WARN",
				Source:   fs.FeatureID,
				Summary:  "Blocked by dependency or transition",
				Detail:   fs.FailureMessage,
			})
		case FeatureIsActive(fs.Status):
			progressing = true
		}

		if activeDrift := FeatureActiveDriftedResources(fs); len(activeDrift) > 0 {
			warn = true
			diags = append(diags, Diagnostic{
				Severity: "WARN",
				Source:   fs.FeatureID + "/Drift",
				Summary:  fmt.Sprintf("%d drifted resource(s) detected", len(activeDrift)),
				Detail:   driftResourcesSummary(activeDrift, fs.DriftHistory != nil && fs.DriftHistory.Truncated),
			})
		}
	}

	for _, hr := range cs.HelmReleaseSummaries {
		rel := hr.ReleaseNamespace + "/" + hr.ReleaseName
		if hr.Status == "Conflict" {
			failed = true
			diags = append(diags, Diagnostic{
				Severity: "ERROR",
				Source:   "Helm/" + rel,
				Summary:  "Ownership conflict",
				Detail:   hr.ConflictMessage,
			})
		}
		if hr.FailureMessage != "" {
			failed = true
			diags = append(diags, Diagnostic{
				Severity: "ERROR",
				Source:   "Helm/" + rel,
				Summary:  "Helm release failed",
				Detail:   hr.FailureMessage,
			})
		}
		if hr.NeedsRedeploy {
			warn = true
			diags = append(diags, Diagnostic{
				Severity: "WARN",
				Source:   "Helm/" + rel,
				Summary:  "Drift detected, redeploy pending",
			})
		}
		if hr.LatestVersion != "" && hr.ChartVersion != "" && hr.LatestVersion != hr.ChartVersion {
			diags = append(diags, Diagnostic{
				Severity: "INFO",
				Source:   "Helm/" + rel,
				Summary:  fmt.Sprintf("Chart update available: %s → %s", hr.ChartVersion, hr.LatestVersion),
			})
		}
	}

	for _, pf := range cs.PendingFeatures {
		warn = true
		detail := pf.Message
		if detail == "" && len(pf.Items) > 0 {
			parts := make([]string, 0, min(len(pf.Items), 3))
			for _, it := range pf.Items[:min(len(pf.Items), 3)] {
				parts = append(parts, fmt.Sprintf("%s %s/%s", it.Change, it.Kind, it.Name))
			}
			detail = strings.Join(parts, ", ")
		}
		diags = append(diags, Diagnostic{
			Severity: "WARN",
			Source:   "Pending/" + pf.FeatureID,
			Summary:  pf.Reason,
			Detail:   detail,
		})
	}

	switch {
	case failed:
		return HealthFailed, diags
	case cs.ReconciliationSuspended || cs.Paused:
		return HealthPaused, diags
	case progressing:
		return HealthProgressing, diags
	case warn:
		return HealthWarning, diags
	case len(cs.FeatureSummaries) > 0:
		return HealthHealthy, diags
	default:
		return HealthUnknown, diags
	}
}

func driftResourcesSummary(resources []DriftedResource, truncated bool) string {
	if len(resources) == 0 {
		return ""
	}
	parts := make([]string, 0, min(len(resources), 3))
	for _, r := range resources[:min(len(resources), 3)] {
		if r.Namespace != "" {
			parts = append(parts, fmt.Sprintf("%s %s/%s", r.Kind, r.Namespace, r.Name))
		} else {
			parts = append(parts, fmt.Sprintf("%s %s", r.Kind, r.Name))
		}
	}
	if len(resources) > 3 || truncated {
		parts = append(parts, "…")
	}
	return strings.Join(parts, ", ")
}

// SummaryTopError returns the most urgent error/warning line for list display.
func SummaryTopError(cs ClusterSummary) string {
	_, diags := SummaryHealth(cs)
	for _, d := range diags {
		if d.Severity == "ERROR" {
			if d.Detail != "" {
				return d.Source + ": " + d.Detail
			}
			return d.Source + ": " + d.Summary
		}
	}
	for _, d := range diags {
		if d.Severity == "WARN" {
			if d.Detail != "" {
				return d.Source + ": " + d.Detail
			}
			return d.Source + ": " + d.Summary
		}
	}
	return ""
}

// RollupProfile computes the aggregated status and diagnostics for a Profile across its ClusterSummaries.
func RollupProfile(p Profile, summaries []ClusterSummary, allProfiles map[string]Profile) ProfileRollup {
	r := ProfileRollup{
		Matching: len(p.MatchingClusters),
	}

	if p.Paused || p.ReconciliationSuspended {
		reason := p.SuspensionReason
		if reason == "" {
			reason = "Profile reconciliation is paused"
		}
		r.Diagnostics = append(r.Diagnostics, Diagnostic{
			Severity: "INFO",
			Source:   "Paused",
			Summary:  reason,
		})
	}

	// Check missing or unhealthy DependsOn references.
	for _, dep := range p.DependsOn {
		depKey := ProfileKey(p.Kind, p.Namespace, dep)
		if _, ok := allProfiles[depKey]; !ok && allProfiles != nil {
			r.Diagnostics = append(r.Diagnostics, Diagnostic{
				Severity: "ERROR",
				Source:   "DependsOn/" + dep,
				Summary:  fmt.Sprintf("Referenced %s %q not found", p.Kind, dep),
			})
		}
	}

	for _, fc := range p.FailedClusters {
		r.Failed++
		r.Diagnostics = append(r.Diagnostics, Diagnostic{
			Severity: "ERROR",
			Source:   "Cluster/" + fc.ClusterRef.Short(),
			Summary:  "ClusterSummary sync failed",
			Detail:   fc.FailureMessage,
		})
	}

	seenFailedCluster := map[string]bool{}
	for _, fc := range p.FailedClusters {
		seenFailedCluster[fc.ClusterRef.Short()] = true
	}

	for _, cs := range summaries {
		if cs.OwnerKind != p.Kind || cs.OwnerName != p.Name {
			continue
		}
		if p.Kind == "Profile" && cs.Namespace != p.Namespace {
			continue
		}
		lvl, diags := SummaryHealth(cs)
		clusterShort := cs.ClusterNamespace + "/" + cs.ClusterName
		switch lvl {
		case HealthFailed:
			if !seenFailedCluster[clusterShort] {
				r.Failed++
			}
		case HealthProgressing:
			r.Provisioning++
		case HealthPaused:
			r.Paused++
		case HealthHealthy:
			r.Provisioned++
		case HealthWarning:
			// Could be drifted or blocked; check whether features are provisioned.
			allProv := len(cs.FeatureSummaries) > 0
			for _, fs := range cs.FeatureSummaries {
				if fs.Status == StatusBlocked {
					r.Blocked++
					allProv = false
				} else if fs.Status != StatusProvisioned {
					allProv = false
				}
			}
			if allProv {
				r.Provisioned++
			}
		}
		for _, fs := range cs.FeatureSummaries {
			if FeatureHasActiveDrift(fs) {
				r.Drifted++
			}
		}
		if len(cs.PendingFeatures) > 0 {
			r.Pending++
		}
		for _, hr := range cs.HelmReleaseSummaries {
			if hr.Status == "Conflict" {
				r.Conflicts++
			}
			if hr.LatestVersion != "" && hr.ChartVersion != "" && hr.LatestVersion != hr.ChartVersion {
				r.OutdatedHelm++
			}
		}
		for _, d := range diags {
			if d.Severity == "ERROR" || d.Severity == "WARN" {
				d.Source = clusterShort + " · " + d.Source
				r.Diagnostics = append(r.Diagnostics, d)
			}
		}
	}

	// Determine top error.
	for _, d := range r.Diagnostics {
		if d.Severity == "ERROR" {
			if d.Detail != "" {
				r.TopError = d.Source + ": " + d.Detail
			} else {
				r.TopError = d.Source + ": " + d.Summary
			}
			break
		}
	}
	if r.TopError == "" {
		for _, d := range r.Diagnostics {
			if d.Severity == "WARN" {
				if d.Detail != "" {
					r.TopError = d.Source + ": " + d.Detail
				} else {
					r.TopError = d.Source + ": " + d.Summary
				}
				break
			}
		}
	}

	hasErr := slices.ContainsFunc(r.Diagnostics, func(d Diagnostic) bool { return d.Severity == "ERROR" })
	hasWarn := slices.ContainsFunc(r.Diagnostics, func(d Diagnostic) bool { return d.Severity == "WARN" })

	switch {
	case r.Failed > 0 || hasErr:
		r.Health = HealthFailed
	case p.Paused || p.ReconciliationSuspended:
		r.Health = HealthPaused
	case r.Provisioning > 0 || len(p.UpdatingClusters) > 0:
		r.Health = HealthProgressing
	case r.Blocked > 0 || r.Drifted > 0 || r.Pending > 0 || hasWarn:
		r.Health = HealthWarning
	case r.Matching == 0:
		r.Health = HealthUnknown
	case r.Provisioned >= r.Matching:
		r.Health = HealthHealthy
	default:
		r.Health = HealthProgressing
	}

	return r
}

// ClusterHealth computes the health level and diagnostics for a ManagedCluster.
func ClusterHealth(c ManagedCluster) (HealthLevel, []Diagnostic) {
	var diags []Diagnostic
	if c.FailureMessage != "" {
		diags = append(diags, Diagnostic{
			Severity: "ERROR",
			Source:   "Cluster",
			Summary:  "Cluster error",
			Detail:   c.FailureMessage,
		})
	}
	if strings.EqualFold(c.ConnectionStatus, "Down") {
		detail := fmt.Sprintf("Connection down (%d consecutive failures)", c.ConnectionFailures)
		if c.FailureMessage != "" {
			detail = c.FailureMessage
		}
		diags = append(diags, Diagnostic{
			Severity: "ERROR",
			Source:   "Connectivity",
			Summary:  "Connection Down",
			Detail:   detail,
		})
	}
	if !c.Ready {
		diags = append(diags, Diagnostic{
			Severity: "WARN",
			Source:   "Readiness",
			Summary:  "Cluster is not Ready",
		})
	}
	if c.Paused {
		diags = append(diags, Diagnostic{
			Severity: "INFO",
			Source:   "Paused",
			Summary:  "Cluster reconciliation is paused",
		})
	}

	switch {
	case strings.EqualFold(c.ConnectionStatus, "Down") || c.FailureMessage != "":
		return HealthFailed, diags
	case c.Paused:
		return HealthPaused, diags
	case !c.Ready:
		return HealthWarning, diags
	default:
		return HealthHealthy, diags
	}
}

// PromotionHealth computes health and diagnostics for a ClusterPromotion.
func PromotionHealth(cp ClusterPromotion) (HealthLevel, []Diagnostic) {
	var diags []Diagnostic
	failed := false
	progressing := false
	waitingApproval := false

	for _, st := range cp.Stages {
		if st.FailureMessage != "" {
			failed = true
			diags = append(diags, Diagnostic{
				Severity: "ERROR",
				Source:   "Stage/" + st.Name,
				Summary:  "Stage failed",
				Detail:   st.FailureMessage,
			})
		}
		for _, fc := range st.FailedClusters {
			failed = true
			diags = append(diags, Diagnostic{
				Severity: "ERROR",
				Source:   "Stage/" + st.Name + " · " + fc.ClusterRef.Short(),
				Summary:  "Deployment failed",
				Detail:   fc.FailureMessage,
			})
		}
		if st.Failed > 0 && len(st.FailedClusters) == 0 && st.FailureMessage == "" {
			failed = true
			diags = append(diags, Diagnostic{
				Severity: "ERROR",
				Source:   "Stage/" + st.Name,
				Summary:  fmt.Sprintf("%d failed cluster(s)", st.Failed),
			})
		}
		if st.TriggerType == "manual" && !st.ManualApproved && st.Name == cp.CurrentStageName && st.Matching > 0 && st.Provisioned == st.Matching {
			waitingApproval = true
			diags = append(diags, Diagnostic{
				Severity: "WARN",
				Source:   "Stage/" + st.Name,
				Summary:  "Waiting for manual approval to promote to next stage",
			})
		}
		if st.Provisioning > 0 || st.Pending > 0 {
			progressing = true
		}
	}

	switch {
	case failed:
		return HealthFailed, diags
	case waitingApproval:
		return HealthWarning, diags
	case progressing:
		return HealthProgressing, diags
	case !cp.LastPromotionTime.IsZero():
		return HealthHealthy, diags
	case len(cp.Stages) > 0:
		allDone := true
		for _, st := range cp.Stages {
			if st.LastSuccessfulApplied.IsZero() {
				allDone = false
				break
			}
		}
		if allDone {
			return HealthHealthy, diags
		}
		return HealthProgressing, diags
	default:
		return HealthUnknown, diags
	}
}

// ReportHasChanges reports whether a DryRun ClusterReport has any non-noop actions or conflicts/errors.
func ReportSummary(r ClusterReport) (creates, updates, deletes, conflicts, errs int) {
	for _, rr := range r.ReleaseReports {
		switch rr.Action {
		case "Install":
			creates++
		case "Upgrade", "Update Values":
			updates++
		case "Delete":
			deletes++
		case "Conflict":
			conflicts++
		}
	}
	countRes := func(list []ResourceReport) {
		for _, rr := range list {
			switch rr.Action {
			case "Create":
				creates++
			case "Update":
				updates++
			case "Delete":
				deletes++
			case "Conflict":
				conflicts++
			case "Error":
				errs++
			}
		}
	}
	countRes(r.HelmResourceReports)
	countRes(r.ResourceReports)
	countRes(r.KustomizeResourceReports)
	return
}

// SummariesForProfile returns all ClusterSummaries belonging to profile p.
func SummariesForProfile(p Profile, summaries []ClusterSummary) []ClusterSummary {
	var out []ClusterSummary
	for _, cs := range summaries {
		if cs.OwnerKind == p.Kind && cs.OwnerName == p.Name {
			if p.Kind == "ClusterProfile" || cs.Namespace == p.Namespace {
				out = append(out, cs)
			}
		}
	}
	return out
}

// SummariesForCluster returns all ClusterSummaries targeting cluster c.
func SummariesForCluster(c ManagedCluster, summaries []ClusterSummary) []ClusterSummary {
	key := c.Key()
	var out []ClusterSummary
	for _, cs := range summaries {
		if cs.TargetClusterKey() == key {
			out = append(out, cs)
		}
	}
	return out
}

// FindClusterConfig locates the ClusterConfiguration for a cluster.
func FindClusterConfig(clusterType, clusterNS, clusterName string, configs []ClusterConfiguration) *ClusterConfiguration {
	want := ClusterKey(clusterType, clusterNS, clusterName)
	for i := range configs {
		cc := &configs[i]
		if ClusterKey(cc.ClusterType, cc.Namespace, cc.ClusterName) == want {
			return cc
		}
	}
	return nil
}

// FindClusterReport locates the DryRun ClusterReport for a profile on a cluster.
func FindClusterReport(ownerKind, ownerNS, ownerName, clusterType, clusterNS, clusterName string, reports []ClusterReport) *ClusterReport {
	wantCluster := ClusterKey(clusterType, clusterNS, clusterName)
	for i := range reports {
		r := &reports[i]
		if r.OwnerKind == ownerKind && r.OwnerName == ownerName && ClusterKey(r.ClusterType, r.ClusterNamespace, r.ClusterName) == wantCluster {
			if ownerKind == "ClusterProfile" || r.Namespace == ownerNS {
				return r
			}
		}
	}
	return nil
}

// NamespacesInfo builds per-namespace counts for the namespace switcher overlay.
func NamespacesInfo(snap Snapshot) []NamespaceInfo {
	byNS := map[string]*NamespaceInfo{}
	ensure := func(ns string) *NamespaceInfo {
		if ns == "" {
			return nil
		}
		if info, ok := byNS[ns]; ok {
			return info
		}
		info := &NamespaceInfo{Name: ns}
		byNS[ns] = info
		return info
	}
	for _, ns := range snap.Namespaces {
		ensure(ns)
	}
	allProfiles := make(map[string]Profile, len(snap.Profiles))
	for _, p := range snap.Profiles {
		allProfiles[p.Key()] = p
	}
	totalErrors := 0
	for _, p := range snap.Profiles {
		rollup := RollupProfile(p, snap.Summaries, allProfiles)
		if rollup.Health == HealthFailed {
			totalErrors++
		}
		if p.Namespace != "" {
			info := ensure(p.Namespace)
			info.Profiles++
			if rollup.Health == HealthFailed {
				info.Errors++
			}
		}
	}
	for _, cs := range snap.Summaries {
		info := ensure(cs.Namespace)
		if info != nil {
			info.Summaries++
			if lvl, _ := SummaryHealth(cs); lvl == HealthFailed {
				info.Errors++
			}
		}
	}
	for _, c := range snap.Clusters {
		info := ensure(c.Namespace)
		if info != nil {
			info.Clusters++
			if lvl, _ := ClusterHealth(c); lvl == HealthFailed {
				info.Errors++
			}
		}
	}

	out := []NamespaceInfo{{
		Name:      "", // All Namespaces
		Profiles:  len(snap.Profiles),
		Summaries: len(snap.Summaries),
		Clusters:  len(snap.Clusters),
		Errors:    totalErrors,
	}}
	names := make([]string, 0, len(byNS))
	for k := range byNS {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, name := range names {
		out = append(out, *byNS[name])
	}
	return out
}
