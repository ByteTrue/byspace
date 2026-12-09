package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readIdleConfigFile(t *testing.T, homeDir string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(homeDir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var disk map[string]any
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatal(err)
	}
	return disk
}

// Idle runtime cleanup ships on: a daemon that never collects leaves an hour-old Pi process alive.
func TestIdleRuntimeCleanupDefaultsOn(t *testing.T) {
	cfg := New(t.TempDir()).LoadDaemonConfig()
	if cfg["idleRuntimeCleanup"] != true {
		t.Fatalf("idleRuntimeCleanup = %#v, want true", cfg["idleRuntimeCleanup"])
	}
}

// The setting lives with the other agent settings: nested under agents on disk, flat when read.
func TestSaveDaemonConfigNestsIdleRuntimeCleanupUnderAgents(t *testing.T) {
	homeDir := t.TempDir()
	s := New(homeDir)
	if _, err := s.SaveDaemonConfigChecked(map[string]any{"idleRuntimeCleanup": false}); err != nil {
		t.Fatal(err)
	}
	if got := s.LoadDaemonConfig()["idleRuntimeCleanup"]; got != false {
		t.Fatalf("idleRuntimeCleanup = %#v, want false", got)
	}
	disk := readIdleConfigFile(t, homeDir)
	agents, _ := disk["agents"].(map[string]any)
	if agents["idleRuntimeCleanup"] != false {
		t.Fatalf("agents.idleRuntimeCleanup = %#v, want false", agents["idleRuntimeCleanup"])
	}
	if daemon, _ := disk["daemon"].(map[string]any); daemon["idleRuntimeCleanup"] != nil {
		t.Fatal("the setting was written under daemon as well as agents")
	}
}

// A home written by another build carries the setting nested; reading it must lift it to the flat key.
func TestLoadDaemonConfigLiftsNestedIdleRuntimeCleanup(t *testing.T) {
	homeDir := t.TempDir()
	raw, err := json.Marshal(map[string]any{"agents": map[string]any{"idleRuntimeCleanup": false}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(homeDir, "config.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := New(homeDir).LoadDaemonConfig()["idleRuntimeCleanup"]; got != false {
		t.Fatalf("idleRuntimeCleanup = %#v, want false", got)
	}
}

// A non-boolean would make the reader fall back to "on" and silently ignore the user's choice.
func TestValidateDaemonConfigRejectsNonBooleanIdleRuntimeCleanup(t *testing.T) {
	err := ValidateDaemonConfig(map[string]any{"idleRuntimeCleanup": "yes"})
	if err == nil || !strings.Contains(err.Error(), "idleRuntimeCleanup") {
		t.Fatalf("expected a boolean error naming the setting, got %v", err)
	}
}
