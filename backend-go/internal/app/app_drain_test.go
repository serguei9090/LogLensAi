package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"loglensai/backend-go/internal/drain3"
	"loglensai/backend-go/internal/models"
)

func TestDrainStatePath_ValidKeys(t *testing.T) {
	base := t.TempDir()
	drainDir := filepath.Join(base, "drain")
	a := &App{drainDir: drainDir}

	tests := []struct {
		key      string
		wantName string
	}{
		{key: drainGlobalKey, wantName: "global.state"},
		{key: "ws1", wantName: "workspace_ws1.state"},
		{key: "550e8400-e29b-41d4-a716-446655440000", wantName: "workspace_550e8400-e29b-41d4-a716-446655440000.state"},
		{key: "prod_cluster-01", wantName: "workspace_prod_cluster-01.state"},
	}

	absDrainDir, err := filepath.Abs(drainDir)
	if err != nil {
		t.Fatalf("filepath.Abs: %v", err)
	}

	for _, tc := range tests {
		got, err := a.drainStatePath(tc.key)
		if err != nil {
			t.Fatalf("drainStatePath(%q) unexpected error: %v", tc.key, err)
		}
		want := filepath.Join(absDrainDir, tc.wantName)
		if got != want {
			t.Errorf("drainStatePath(%q) = %q, want %q", tc.key, got, want)
		}
	}
}

func TestDrainStatePath_RejectsInvalidAndTraversalKeys(t *testing.T) {
	a := &App{drainDir: filepath.Join(t.TempDir(), "drain")}

	invalidKeys := []string{
		"",
		".",
		"..",
		"../escape",
		"/../../../outside_canary",
		`..\escape`,
		"a/b",
		`a\b`,
		"ws.1",
		"ws 1",
		"ws\x00id",
	}

	for _, key := range invalidKeys {
		got, err := a.drainStatePath(key)
		if err == nil {
			t.Errorf("drainStatePath(%q) = %q, want error", key, got)
			continue
		}
		if !errors.Is(err, errInvalidDrainKey) {
			t.Errorf("drainStatePath(%q) error = %v, want errors.Is(_, errInvalidDrainKey)", key, err)
		}
	}
}

func TestResetTemplates_BlocksPathTraversalAndPreservesValidBehavior(t *testing.T) {
	runDir := t.TempDir()
	dataDir := filepath.Join(runDir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("MkdirAll dataDir: %v", err)
	}

	a, err := NewApp(filepath.Join(dataDir, "test.duckdb"))
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })

	if _, rpcErr := a.UpdateSettings(models.UpdateSettingsRequest{
		Settings: map[string]any{"drain_template_scope": "workspace"},
	}); rpcErr != nil {
		t.Fatalf("UpdateSettings: %+v", rpcErr)
	}

	canaryPath := filepath.Join(runDir, "outside_canary.state")
	if err := os.WriteFile(canaryPath, []byte(`{"clusters":[]}`), 0o644); err != nil {
		t.Fatalf("WriteFile canary: %v", err)
	}

	for _, malicious := range []string{"/../../../outside_canary", "../outside_canary", "../../outside_canary"} {
		res, rpcErr := a.ResetTemplates(malicious)
		if rpcErr == nil {
			t.Fatalf("ResetTemplates(%q) succeeded (%+v), want invalid params error", malicious, res)
		}
		if rpcErr.Code != errInvalidParams {
			t.Errorf("ResetTemplates(%q) error code = %d, want %d", malicious, rpcErr.Code, errInvalidParams)
		}
		if _, statErr := os.Stat(canaryPath); statErr != nil {
			t.Fatalf("outside canary file was affected after ResetTemplates(%q): %v", malicious, statErr)
		}
	}

	// Legitimate workspace state inside drainDir is still removed cleanly.
	validWS := "ws_valid-123"
	validStatePath, err := a.drainStatePath(validWS)
	if err != nil {
		t.Fatalf("drainStatePath(%q): %v", validWS, err)
	}
	if err := os.MkdirAll(filepath.Dir(validStatePath), 0o755); err != nil {
		t.Fatalf("MkdirAll drainDir: %v", err)
	}
	if err := os.WriteFile(validStatePath, []byte(`{"clusters":[]}`), 0o644); err != nil {
		t.Fatalf("WriteFile validStatePath: %v", err)
	}

	res, rpcErr := a.ResetTemplates(validWS)
	if rpcErr != nil {
		t.Fatalf("ResetTemplates(%q) unexpected error: %+v", validWS, rpcErr)
	}
	if res.(map[string]any)["status"] != "success" {
		t.Errorf("ResetTemplates(%q) status = %v, want success", validWS, res)
	}
	if _, statErr := os.Stat(validStatePath); !os.IsNotExist(statErr) {
		t.Errorf("valid workspace state file still exists after ResetTemplates: %v", statErr)
	}
	if _, statErr := os.Stat(canaryPath); statErr != nil {
		t.Errorf("outside canary file missing after valid ResetTemplates: %v", statErr)
	}
}

func TestGetDrainParser_BlocksPathTraversal(t *testing.T) {
	runDir := t.TempDir()
	dataDir := filepath.Join(runDir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("MkdirAll dataDir: %v", err)
	}

	a, err := NewApp(filepath.Join(dataDir, "test.duckdb"))
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })

	if _, rpcErr := a.UpdateSettings(models.UpdateSettingsRequest{
		Settings: map[string]any{"drain_template_scope": "workspace"},
	}); rpcErr != nil {
		t.Fatalf("UpdateSettings: %+v", rpcErr)
	}

	// Seed a real Drain3 state snapshot outside drainDir to verify it is never loaded.
	seedMiner, err := drain3.NewMiner(drain3.DefaultConfig())
	if err != nil {
		t.Fatalf("NewMiner: %v", err)
	}
	seedMiner.Train("secret canary log message")
	canaryPath := filepath.Join(runDir, "outside_canary.state")
	if err := seedMiner.SaveToFile(canaryPath); err != nil {
		t.Fatalf("SaveToFile canary: %v", err)
	}

	for _, malicious := range []string{"/../../../outside_canary", "../escape"} {
		miner, err := a.GetDrainParser(malicious)
		if err == nil {
			t.Fatalf("GetDrainParser(%q) returned miner %v, want error", malicious, miner)
		}
		if !errors.Is(err, errInvalidDrainKey) {
			t.Errorf("GetDrainParser(%q) error = %v, want errInvalidDrainKey", malicious, err)
		}
		a.minersMu.Lock()
		_, cached := a.miners[malicious]
		a.minersMu.Unlock()
		if cached {
			t.Errorf("GetDrainParser(%q) cached invalid key in a.miners", malicious)
		}
	}
}

func TestClose_SkipsInvalidDrainKeysAndConfinesWrites(t *testing.T) {
	runDir := t.TempDir()
	dataDir := filepath.Join(runDir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("MkdirAll dataDir: %v", err)
	}

	a, err := NewApp(filepath.Join(dataDir, "test.duckdb"))
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}

	badMiner, err := drain3.NewMiner(drain3.DefaultConfig())
	if err != nil {
		t.Fatalf("NewMiner bad: %v", err)
	}
	badMiner.Train("should not escape")

	goodMiner, err := drain3.NewMiner(drain3.DefaultConfig())
	if err != nil {
		t.Fatalf("NewMiner good: %v", err)
	}
	goodMiner.Train("valid workspace log")

	a.minersMu.Lock()
	a.miners["/../../../outside_write"] = badMiner
	a.miners["../escape_write"] = badMiner
	a.miners["ws-good_1"] = goodMiner
	a.minersMu.Unlock()

	if err := a.Close(); err != nil {
		t.Fatalf("App.Close: %v", err)
	}

	for _, escaped := range []string{
		filepath.Join(runDir, "outside_write.state"),
		filepath.Join(dataDir, "escape_write.state"),
	} {
		if _, err := os.Stat(escaped); !os.IsNotExist(err) {
			t.Errorf("App.Close wrote state file outside drainDir at %s", escaped)
		}
	}

	goodPath := filepath.Join(a.drainDir, "workspace_ws-good_1.state")
	if _, err := os.Stat(goodPath); err != nil {
		t.Errorf("App.Close did not persist valid workspace state at %s: %v", goodPath, err)
	}
}
