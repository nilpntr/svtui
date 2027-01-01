package sveltos

import (
	"fmt"
	"slices"
)

// SummaryHealthResult caches the computed health, top error, and diagnostics for one ClusterSummary.
type SummaryHealthResult struct {
	Health      HealthLevel
	TopError    string
	Diagnostics []Diagnostic
}

// SnapshotIndex provides O(1) lookups and precomputed rollups built in a single O(P+S+C) pass.
type SnapshotIndex struct {
	ProfilesByKey      map[string]Profile
	SummariesByOwner   map[string][]ClusterSummary
	SummariesByCluster map[string][]ClusterSummary
	SummaryHealth      map[string]SummaryHealthResult
	ProfileRollups     map[string]ProfileRollup
	ConfigsByCluster   map[string]*ClusterConfiguration
	ReportsByKey       map[string]*ClusterReport
	Namespaces         []NamespaceInfo
}

// BuildIndex constructs a SnapshotIndex in O(P + S + C) time.
func BuildIndex(snap Snapshot) *SnapshotIndex {
	idx := &SnapshotIndex{
		ProfilesByKey:      make(map[string]Profile, len(snap.Profiles)),
		SummariesByOwner:   make(map[string][]ClusterSummary, len(snap.Profiles)),
		SummariesByCluster: make(map[string][]ClusterSummary, len(snap.Clusters)),
		SummaryHealth:      make(map[string]SummaryHealthResult, len(snap.Summaries)),
		ProfileRollups:     make(map[string]ProfileRollup, len(snap.Profiles)),
		ConfigsByCluster:   make(map[string]*ClusterConfiguration, len(snap.Configs)),
		ReportsByKey:       make(map[string]*ClusterReport, len(snap.Reports)),
	}

	for _, p := range snap.Profiles {
		idx.ProfilesByKey[p.Key()] = p
	}

	for i := range snap.Configs {
		cc := &snap.Configs[i]
		idx.ConfigsByCluster[ClusterKey(cc.ClusterType, cc.Namespace, cc.ClusterName)] = cc
	}

	for i := range snap.Reports {
		r := &snap.Reports[i]
		idx.ReportsByKey[reportLookupKey(r.OwnerKind, r.Namespace, r.OwnerName, r.ClusterType, r.ClusterNamespace, r.ClusterName)] = r
	}

	// Single pass over ClusterSummaries: compute health once and bucket by owner & target cluster.
	for _, cs := range snap.Summaries {
		lvl, diags := SummaryHealth(cs)
		topErr := topDiagError(diags)
		idx.SummaryHealth[cs.Key()] = SummaryHealthResult{
			Health:      lvl,
			TopError:    topErr,
			Diagnostics: diags,
		}
		ownerKey := cs.OwnerKey()
		idx.SummariesByOwner[ownerKey] = append(idx.SummariesByOwner[ownerKey], cs)
		cKey := cs.TargetClusterKey()
		idx.SummariesByCluster[cKey] = append(idx.SummariesByCluster[cKey], cs)
	}

	// Single pass over Profiles using pre-bucketed SummariesByOwner: O(P + S) total.
	byNS := make(map[string]*NamespaceInfo, len(snap.Namespaces)+4)
	ensureNS := func(ns string) *NamespaceInfo {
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
		ensureNS(ns)
	}

	totalErrors := 0
	for _, p := range snap.Profiles {
		owned := idx.SummariesByOwner[p.Key()]
		rollup := rollupProfileIndexed(p, owned, idx.ProfilesByKey, idx.SummaryHealth)
		idx.ProfileRollups[p.Key()] = rollup
		if rollup.Health == HealthFailed {
			totalErrors++
		}
		if p.Namespace != "" {
			info := ensureNS(p.Namespace)
			info.Profiles++
			if rollup.Health == HealthFailed {
				info.Errors++
			}
		}
	}

	for _, cs := range snap.Summaries {
		if info := ensureNS(cs.Namespace); info != nil {
			info.Summaries++
			if idx.SummaryHealth[cs.Key()].Health == HealthFailed {
				info.Errors++
			}
		}
	}

	for _, c := range snap.Clusters {
		if info := ensureNS(c.Namespace); info != nil {
			info.Clusters++
			if lvl, _ := ClusterHealth(c); lvl == HealthFailed {
				info.Errors++
			}
		}
	}

	nsOut := make([]NamespaceInfo, 0, len(byNS)+1)
	nsOut = append(nsOut, NamespaceInfo{
		Name:      "",
		Profiles:  len(snap.Profiles),
		Summaries: len(snap.Summaries),
		Clusters:  len(snap.Clusters),
		Errors:    totalErrors,
	})
	names := make([]string, 0, len(byNS))
	for k := range byNS {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, name := range names {
		nsOut = append(nsOut, *byNS[name])
	}
	idx.Namespaces = nsOut

	return idx
}

func reportLookupKey(ownerKind, ownerNS, ownerName, clusterType, clusterNS, clusterName string) string {
	ns := ownerNS
	if ownerKind == "ClusterProfile" {
		ns = ""
	}
	return ProfileKey(ownerKind, ns, ownerName) + "|" + ClusterKey(clusterType, clusterNS, clusterName)
}

// FindReport returns the matching DryRun ClusterReport in O(1).
func (idx *SnapshotIndex) FindReport(ownerKind, ownerNS, ownerName, clusterType, clusterNS, clusterName string) *ClusterReport {
	if idx == nil {
		return nil
	}
	return idx.ReportsByKey[reportLookupKey(ownerKind, ownerNS, ownerName, clusterType, clusterNS, clusterName)]
}

func topDiagError(diags []Diagnostic) string {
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

func rollupProfileIndexed(p Profile, owned []ClusterSummary, allProfiles map[string]Profile, healthMap map[string]SummaryHealthResult) ProfileRollup {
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

	for _, dep := range p.DependsOn {
		depKey := ProfileKey(p.Kind, p.Namespace, dep)
		if _, ok := allProfiles[depKey]; !ok {
			r.Diagnostics = append(r.Diagnostics, Diagnostic{
				Severity: "ERROR",
				Source:   "DependsOn/" + dep,
				Summary:  fmt.Sprintf("Referenced %s %q not found", p.Kind, dep),
			})
		}
	}

	var seenFailedCluster map[string]bool
	if len(p.FailedClusters) > 0 {
		seenFailedCluster = make(map[string]bool, len(p.FailedClusters))
		for _, fc := range p.FailedClusters {
			r.Failed++
			seenFailedCluster[fc.ClusterRef.Short()] = true
			r.Diagnostics = append(r.Diagnostics, Diagnostic{
				Severity: "ERROR",
				Source:   "Cluster/" + fc.ClusterRef.Short(),
				Summary:  "ClusterSummary sync failed",
				Detail:   fc.FailureMessage,
			})
		}
	}

	for _, cs := range owned {
		hr := healthMap[cs.Key()]
		clusterShort := cs.ClusterNamespace + "/" + cs.ClusterName
		switch hr.Health {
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
			if fs.DriftHistory != nil && len(fs.DriftHistory.Resources) > 0 {
				r.Drifted++
			}
		}
		if len(cs.PendingFeatures) > 0 {
			r.Pending++
		}
		for _, rel := range cs.HelmReleaseSummaries {
			if rel.Status == "Conflict" {
				r.Conflicts++
			}
			if rel.LatestVersion != "" && rel.ChartVersion != "" && rel.LatestVersion != rel.ChartVersion {
				r.OutdatedHelm++
			}
		}
		for _, d := range hr.Diagnostics {
			if d.Severity == "ERROR" || d.Severity == "WARN" {
				d.Source = clusterShort + " · " + d.Source
				r.Diagnostics = append(r.Diagnostics, d)
			}
		}
	}

	r.TopError = topDiagError(r.Diagnostics)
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
