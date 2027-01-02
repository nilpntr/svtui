package sveltos

import (
	"testing"
	"time"
)

func TestDriftHistoryActiveVsResolved(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)

	t.Run("historical drift superseded by newer Provisioned apply is healthy", func(t *testing.T) {
		cs := ClusterSummary{
			Namespace:        "projectsveltos",
			Name:             "tenant-stores-platform-secrets",
			OwnerKind:        "ClusterProfile",
			OwnerName:        "platform-secrets",
			ClusterNamespace: "projectsveltos",
			ClusterName:      "testw-aks",
			ClusterType:      "Sveltos",
			FeatureSummaries: []FeatureSummary{
				{
					FeatureID:       "Resources",
					Status:          StatusProvisioned,
					LastAppliedTime: now.Add(-1 * time.Hour),
					DriftHistory: &DriftHistory{
						LastDetectedTime: now.Add(-22 * 24 * time.Hour),
						Resources: []DriftedResource{
							{Kind: "ServiceAccount", Namespace: "mimir", Name: "eso-platform-secrets", DetectedTime: now.Add(-22 * 24 * time.Hour)},
							{Kind: "SecretStore", Namespace: "mimir", Name: "test-kv-tp-we-tcp", DetectedTime: now.Add(-22 * 24 * time.Hour)},
						},
					},
				},
			},
		}

		if FeatureHasActiveDrift(cs.FeatureSummaries[0]) {
			t.Fatalf("expected stale drift history to not be active")
		}
		if got := FeatureActiveDriftedResources(cs.FeatureSummaries[0]); len(got) != 0 {
			t.Fatalf("expected 0 active drifted resources, got %d", len(got))
		}
		lvl, diags := SummaryHealth(cs)
		if lvl != HealthHealthy {
			t.Fatalf("expected HealthHealthy for resolved drift history, got %v (diags=%+v)", lvl, diags)
		}
		if len(diags) != 0 {
			t.Fatalf("expected no diagnostics for resolved drift history, got %+v", diags)
		}

		prof := Profile{
			Kind:             "ClusterProfile",
			Name:             "platform-secrets",
			MatchingClusters: []ObjectRef{{Kind: "SveltosCluster", Namespace: "projectsveltos", Name: "testw-aks"}},
		}
		snap := Snapshot{Profiles: []Profile{prof}, Summaries: []ClusterSummary{cs}}
		idx := BuildIndex(snap)
		rollup := idx.ProfileRollups[prof.Key()]
		if rollup.Drifted != 0 || rollup.Health != HealthHealthy {
			t.Fatalf("expected indexed rollup Drifted=0 Health=Healthy, got Drifted=%d Health=%v", rollup.Drifted, rollup.Health)
		}
		direct := RollupProfile(prof, snap.Summaries, idx.ProfilesByKey)
		if direct.Drifted != 0 || direct.Health != HealthHealthy {
			t.Fatalf("expected direct rollup Drifted=0 Health=Healthy, got Drifted=%d Health=%v", direct.Drifted, direct.Health)
		}
	})

	t.Run("active drift detected after LastAppliedTime warns and reports only active resources", func(t *testing.T) {
		cs := ClusterSummary{
			Namespace:        "prod",
			Name:             "cert-manager-stack-eu-west-1",
			OwnerKind:        "ClusterProfile",
			OwnerName:        "cert-manager-stack",
			ClusterNamespace: "prod",
			ClusterName:      "eu-west-1",
			ClusterType:      "Sveltos",
			FeatureSummaries: []FeatureSummary{
				{
					FeatureID:       "Resources",
					Status:          StatusProvisioned,
					LastAppliedTime: now.Add(-15 * time.Minute),
					DriftHistory: &DriftHistory{
						LastDetectedTime: now.Add(-5 * time.Minute),
						Resources: []DriftedResource{
							{Kind: "ConfigMap", Namespace: "old-ns", Name: "resolved-cm", DetectedTime: now.Add(-24 * time.Hour)},
							{Kind: "ClusterIssuer", Name: "letsencrypt-prod", DetectedTime: now.Add(-5 * time.Minute)},
						},
					},
				},
			},
		}

		active := FeatureActiveDriftedResources(cs.FeatureSummaries[0])
		if len(active) != 1 || active[0].Name != "letsencrypt-prod" {
			t.Fatalf("expected only letsencrypt-prod as active drift, got %+v", active)
		}
		if DriftedResourceIsActive(cs.FeatureSummaries[0], cs.FeatureSummaries[0].DriftHistory.Resources[0]) {
			t.Fatalf("expected old ConfigMap drift entry to be marked resolved")
		}
		if !DriftedResourceIsActive(cs.FeatureSummaries[0], cs.FeatureSummaries[0].DriftHistory.Resources[1]) {
			t.Fatalf("expected recent ClusterIssuer drift entry to be marked active")
		}

		lvl, diags := SummaryHealth(cs)
		if lvl != HealthWarning {
			t.Fatalf("expected HealthWarning for active drift, got %v", lvl)
		}
		if len(diags) != 1 || diags[0].Detail != "ClusterIssuer letsencrypt-prod" {
			t.Fatalf("expected single active drift diagnostic naming letsencrypt-prod, got %+v", diags)
		}

		prof := Profile{
			Kind:             "ClusterProfile",
			Name:             "cert-manager-stack",
			MatchingClusters: []ObjectRef{{Kind: "SveltosCluster", Namespace: "prod", Name: "eu-west-1"}},
		}
		idx := BuildIndex(Snapshot{Profiles: []Profile{prof}, Summaries: []ClusterSummary{cs}})
		if got := idx.ProfileRollups[prof.Key()]; got.Drifted != 1 || got.Health != HealthWarning {
			t.Fatalf("expected Drifted=1 Health=Warning, got Drifted=%d Health=%v", got.Drifted, got.Health)
		}
	})

	t.Run("drift on non-Provisioned or missing LastAppliedTime stays active", func(t *testing.T) {
		fsProvisioning := FeatureSummary{
			FeatureID:       "Resources",
			Status:          StatusProvisioning,
			LastAppliedTime: now,
			DriftHistory: &DriftHistory{
				LastDetectedTime: now.Add(-10 * time.Minute),
				Resources:        []DriftedResource{{Kind: "ConfigMap", Namespace: "app", Name: "cfg", DetectedTime: now.Add(-10 * time.Minute)}},
			},
		}
		if !FeatureHasActiveDrift(fsProvisioning) {
			t.Fatalf("expected drift on Provisioning feature to remain active until re-applied")
		}

		fsZeroApplied := FeatureSummary{
			FeatureID: "Resources",
			Status:    StatusProvisioned,
			DriftHistory: &DriftHistory{
				LastDetectedTime: now.Add(-10 * time.Minute),
				Resources:        []DriftedResource{{Kind: "ConfigMap", Namespace: "app", Name: "cfg", DetectedTime: now.Add(-10 * time.Minute)}},
			},
		}
		if !FeatureHasActiveDrift(fsZeroApplied) {
			t.Fatalf("expected drift with missing LastAppliedTime to remain active")
		}
	})
}
