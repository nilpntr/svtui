package config

import (
	"path/filepath"
	"testing"
)

func TestLoadSaveRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "svtui", "config.yaml")

	// Missing file loads cleanly with RememberLast defaulting to true.
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load missing file failed: %v", err)
	}
	if !cfg.RememberLast() || cfg.DefaultContext != "" || cfg.LastContext != "" {
		t.Fatalf("unexpected empty config: %+v", cfg)
	}

	if err := SetDefaultContext(path, "mothership-aks-prd-we"); err != nil {
		t.Fatalf("SetDefaultContext failed: %v", err)
	}
	if err := UpdateLastContext(path, "staging-mgmt"); err != nil {
		t.Fatalf("UpdateLastContext failed: %v", err)
	}

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load saved config failed: %v", err)
	}
	if got.DefaultContext != "mothership-aks-prd-we" || got.LastContext != "staging-mgmt" {
		t.Fatalf("unexpected round-trip config: %+v", got)
	}

	// Clearing default context preserves LastContext.
	if err := SetDefaultContext(path, ""); err != nil {
		t.Fatalf("clear default failed: %v", err)
	}
	got, err = Load(path)
	if err != nil {
		t.Fatalf("Load after clear failed: %v", err)
	}
	if got.DefaultContext != "" || got.LastContext != "staging-mgmt" {
		t.Fatalf("expected DefaultContext cleared and LastContext preserved, got %+v", got)
	}
}

func TestResolveStartupContextPrecedence(t *testing.T) {
	f := false
	cfgBoth := Config{DefaultContext: "pinned-mgmt", LastContext: "last-mgmt"}
	cfgLastOnly := Config{LastContext: "last-mgmt"}
	cfgRememberOff := Config{LastContext: "last-mgmt", RememberLastContext: &f}

	cases := []struct {
		name              string
		cfg               Config
		cliCtx            string
		envCtx            string
		useCurrentKubectl bool
		wantName          string
		wantSource        ContextSource
		wantStrict        bool
	}{
		{
			name:       "CLI flag beats everything",
			cfg:        cfgBoth,
			cliCtx:     "cli-ctx",
			envCtx:     "env-ctx",
			wantName:   "cli-ctx",
			wantSource: SourceFlag,
			wantStrict: true,
		},
		{
			name:              "CLI flag beats --current-context",
			cfg:               cfgBoth,
			cliCtx:            "cli-ctx",
			useCurrentKubectl: true,
			wantName:          "cli-ctx",
			wantSource:        SourceFlag,
			wantStrict:        true,
		},
		{
			name:              "--current-context bypasses env, default, and last",
			cfg:               cfgBoth,
			envCtx:            "env-ctx",
			useCurrentKubectl: true,
			wantName:          "",
			wantSource:        SourceKubectl,
			wantStrict:        false,
		},
		{
			name:       "SVTUI_CONTEXT env beats pinned default and last",
			cfg:        cfgBoth,
			envCtx:     "env-ctx",
			wantName:   "env-ctx",
			wantSource: SourceEnv,
			wantStrict: true,
		},
		{
			name:       "pinned defaultContext beats lastContext",
			cfg:        cfgBoth,
			wantName:   "pinned-mgmt",
			wantSource: SourceDefault,
			wantStrict: false,
		},
		{
			name:       "lastContext used when no defaultContext is pinned",
			cfg:        cfgLastOnly,
			wantName:   "last-mgmt",
			wantSource: SourceLast,
			wantStrict: false,
		},
		{
			name:       "rememberLastContext=false falls back to kubectl",
			cfg:        cfgRememberOff,
			wantName:   "",
			wantSource: SourceKubectl,
			wantStrict: false,
		},
		{
			name:       "empty config falls back to kubectl",
			cfg:        Config{},
			wantName:   "",
			wantSource: SourceKubectl,
			wantStrict: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			name, src, strict := ResolveStartupContext(tc.cfg, tc.cliCtx, tc.envCtx, tc.useCurrentKubectl)
			if name != tc.wantName || src != tc.wantSource || strict != tc.wantStrict {
				t.Fatalf("got (%q, %q, %v), want (%q, %q, %v)", name, src, strict, tc.wantName, tc.wantSource, tc.wantStrict)
			}
		})
	}
}
