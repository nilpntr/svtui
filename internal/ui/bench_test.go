package ui

import (
	"fmt"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/nilpntr/svtui/internal/sveltos"
)

// makeLargeFleet builds a heavy production-scale Sveltos fleet:
// 200 Profiles (100 ClusterProfiles + 100 namespaced Profiles),
// 100 ManagedClusters across 10 namespaces,
// 2,000 ClusterSummaries (10 clusters per profile),
// 100 ClusterConfigurations, 20 ClusterReports, 10 ClusterPromotions.
func makeLargeFleet() sveltos.Snapshot {
	now := time.Now()
	namespaces := make([]string, 10)
	for i := range namespaces {
		namespaces[i] = fmt.Sprintf("tenant-%02d", i)
	}

	clusters := make([]sveltos.ManagedCluster, 100)
	for i := range clusters {
		ns := namespaces[i%len(namespaces)]
		ready := i%15 != 0
		conn := "Healthy"
		failMsg := ""
		if !ready {
			conn = "Down"
			failMsg = "dial tcp 10.0.0.1:6443: i/o timeout"
		}
		clusters[i] = sveltos.ManagedCluster{
			Kind:             "SveltosCluster",
			ClusterType:      "Sveltos",
			Namespace:        ns,
			Name:             fmt.Sprintf("cluster-%03d", i),
			CreatedAt:        now.Add(-time.Duration(i+1) * time.Hour),
			Version:          "v1.31.4",
			Ready:            ready,
			ConnectionStatus: conn,
			PullMode:         i%3 == 0,
			Paused:           i%20 == 0,
			FailureMessage:   failMsg,
			Labels:           map[string]string{"env": "prod", "tenant": ns},
		}
	}

	profiles := make([]sveltos.Profile, 200)
	summaries := make([]sveltos.ClusterSummary, 0, 2000)

	for i := range profiles {
		kind := "ClusterProfile"
		ns := ""
		if i >= 100 {
			kind = "Profile"
			ns = namespaces[i%len(namespaces)]
		}
		name := fmt.Sprintf("profile-%03d", i)
		var deps []string
		if i%5 != 0 && i > 0 && ((i < 100 && (i-1) < 100) || (i >= 100 && (i-10) >= 100)) {
			if i < 100 {
				deps = []string{fmt.Sprintf("profile-%03d", i-1)}
			}
		}

		matching := make([]sveltos.ObjectRef, 10)
		for k := range 10 {
			c := clusters[(i*7+k)%len(clusters)]
			if kind == "Profile" {
				c = clusters[(i%len(namespaces))+(k%10)*10]
			}
			matching[k] = sveltos.ObjectRef{
				Kind:      "SveltosCluster",
				Namespace: c.Namespace,
				Name:      c.Name,
			}

			fsStatus := sveltos.StatusProvisioned
			failMsg := ""
			var consec uint64
			if (i+k)%23 == 0 {
				fsStatus = sveltos.StatusFailed
				failMsg = "helm upgrade failed: timed out waiting for condition"
				consec = 3
			} else if (i+k)%17 == 0 {
				fsStatus = sveltos.StatusProvisioning
			}

			summaries = append(summaries, sveltos.ClusterSummary{
				Namespace:        c.Namespace,
				Name:             fmt.Sprintf("%s-sveltos-%s", name, c.Name),
				CreatedAt:        now.Add(-time.Duration(k+1) * time.Minute),
				OwnerKind:        kind,
				OwnerName:        name,
				ClusterNamespace: c.Namespace,
				ClusterName:      c.Name,
				ClusterType:      "Sveltos",
				SyncMode:         sveltos.SyncModeContinuousWithDriftDetection,
				Tier:             100,
				DependsOn:        deps,
				FeatureSummaries: []sveltos.FeatureSummary{
					{
						FeatureID:           "Helm",
						Status:              fsStatus,
						ConsecutiveFailures: consec,
						FailureMessage:      failMsg,
						LastAppliedTime:     now.Add(-2 * time.Minute),
					},
					{
						FeatureID:       "Resources",
						Status:          sveltos.StatusProvisioned,
						LastAppliedTime: now.Add(-2 * time.Minute),
					},
				},
				HelmReleaseSummaries: []sveltos.HelmReleaseSummary{
					{
						ReleaseName:      "chart-" + name,
						ReleaseNamespace: "addons",
						Status:           "Managing",
						ChartName:        "nginx",
						ChartVersion:     "1.2.0",
					},
				},
			})
		}

		profiles[i] = sveltos.Profile{
			Kind:            kind,
			Namespace:       ns,
			Name:            name,
			CreatedAt:       now.Add(-time.Duration(i+1) * time.Hour),
			ClusterSelector: "env=prod",
			SyncMode:        sveltos.SyncModeContinuousWithDriftDetection,
			Tier:            100,
			DependsOn:       deps,
			HelmCharts: []sveltos.HelmChartSpec{
				{
					RepositoryURL:    "https://charts.example.com",
					RepositoryName:   "example",
					ChartName:        "example/addon",
					ChartVersion:     "1.2.0",
					ReleaseName:      "chart-" + name,
					ReleaseNamespace: "addons",
					Action:           "Install",
				},
			},
			PolicyRefs: []sveltos.PolicyRef{
				{Kind: "ConfigMap", Namespace: "platform", Name: "cfg-" + name, DeploymentType: "Remote", Tier: 100},
			},
			MatchingClusters: matching,
		}
	}

	configs := make([]sveltos.ClusterConfiguration, len(clusters))
	for i, c := range clusters {
		configs[i] = sveltos.ClusterConfiguration{
			Namespace:   c.Namespace,
			Name:        "sveltos--" + c.Name,
			ClusterName: c.Name,
			ClusterType: "Sveltos",
			Profiles:    map[string][]sveltos.DeployedFeature{},
		}
	}

	promos := make([]sveltos.ClusterPromotion, 10)
	for i := range promos {
		promos[i] = sveltos.ClusterPromotion{
			Name:             fmt.Sprintf("promo-%02d", i),
			CreatedAt:        now.Add(-time.Hour),
			SyncMode:         sveltos.SyncModeContinuous,
			Tier:             50,
			CurrentStageName: "staging",
			Stages: []sveltos.PromotionStage{
				{Name: "dev", ClusterSelector: "env=dev", Matching: 10, Provisioned: 10},
				{Name: "staging", ClusterSelector: "env=staging", TriggerType: "manual", Matching: 20, Provisioned: 20},
				{Name: "prod", ClusterSelector: "env=prod", Matching: 70, Pending: 70},
			},
		}
	}

	return sveltos.Snapshot{
		Context:    "bench-fleet",
		FetchedAt:  now,
		Mode:       sveltos.ModeWatch,
		WatchState: "connected",
		Namespaces: namespaces,
		Profiles:   profiles,
		Summaries:  summaries,
		Clusters:   clusters,
		Configs:    configs,
		Promotions: promos,
	}
}

func newBenchApp(b *testing.B, snap sveltos.Snapshot) *App {
	b.Helper()
	oldFrame, oldWheel := frameEvery, wheelEvery
	frameEvery, wheelEvery = 0, 0
	b.Cleanup(func() {
		frameEvery, wheelEvery = oldFrame, oldWheel
	})
	fc := newFakeClient(snap)
	app := New(Options{Client: fc, IsDark: true, Mode: sveltos.ModeWatch})
	b.Cleanup(app.Close)
	app.Update(tea.WindowSizeMsg{Width: 160, Height: 48})
	app.applySnapshot(snap)
	app.layout()
	_ = app.View()
	return app
}

func BenchmarkSnapshotIngest_LargeFleet(b *testing.B) {
	snap := makeLargeFleet()
	app := newBenchApp(b, snap)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		snap.WatchEvents++
		app.applySnapshot(snap)
		_ = app.View()
	}
}

func BenchmarkKeystroke_SummariesListJ(b *testing.B) {
	snap := makeLargeFleet()
	app := newBenchApp(b, snap)
	app.Update(tea.KeyPressMsg{Code: tea.KeyTab}) // switch to 2,000-row Summaries tab
	_ = app.View()
	down := tea.KeyPressMsg{Code: 'j', Text: "j"}
	up := tea.KeyPressMsg{Code: 'k', Text: "k"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		if i%2 == 0 {
			app.Update(down)
		} else {
			app.Update(up)
		}
		_ = app.View()
	}
}

func BenchmarkKeystroke_SummariesListCount500J(b *testing.B) {
	snap := makeLargeFleet()
	app := newBenchApp(b, snap)
	app.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		app.send(tea.KeyPressMsg{Code: 'j', Text: "j"}, 500)
		app.send(tea.KeyPressMsg{Code: 'k', Text: "k"}, 500)
		_ = app.View()
	}
}

func BenchmarkKeystroke_ProfilesMoveWithPeek(b *testing.B) {
	snap := makeLargeFleet()
	app := newBenchApp(b, snap)
	app.Update(tea.KeyPressMsg{Code: 'd', Text: "d"}) // open split peek preview
	_ = app.View()
	down := tea.KeyPressMsg{Code: 'j', Text: "j"}
	up := tea.KeyPressMsg{Code: 'k', Text: "k"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; b.Loop(); i++ {
		if i%2 == 0 {
			app.Update(down)
		} else {
			app.Update(up)
		}
		_ = app.View()
	}
}

func BenchmarkTabSwitch_Home(b *testing.B) {
	snap := makeLargeFleet()
	app := newBenchApp(b, snap)
	tabKey := tea.KeyPressMsg{Code: tea.KeyTab}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		app.Update(tabKey)
		_ = app.View()
	}
}

func BenchmarkNamespacePicker_Open(b *testing.B) {
	snap := makeLargeFleet()
	app := newBenchApp(b, snap)
	openN := tea.KeyPressMsg{Code: 'N', Text: "N"}
	esc := tea.KeyPressMsg{Code: tea.KeyEscape}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		app.Update(openN)
		_ = app.View()
		app.Update(esc)
	}
}

func BenchmarkDAG_FleetTopologyFrame(b *testing.B) {
	snap := makeLargeFleet()
	app := newBenchApp(b, snap)
	// Switch to Topology tab (index 4 -> 5gt)
	app.Update(tea.KeyPressMsg{Code: '5', Text: "5"})
	app.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	app.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	_ = app.View()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		app.Update(frameMsg{})
		_ = app.View()
	}
}
