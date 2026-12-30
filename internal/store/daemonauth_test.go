package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A home written by the node daemon stores the hash under `auth.password`. Reading any other
// key silently turns the password off on upgrade, so this pins the name.
func TestLoadDaemonConfigReadsTheNodePasswordField(t *testing.T) {
	dir := t.TempDir()
	hash, err := HashDaemonPassword("hunter2")
	if err != nil {
		t.Fatalf("HashDaemonPassword: %v", err)
	}
	body := `{"version":1,"daemon":{"auth":{"password":"` + hash + `"}}}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	s := New(dir)
	if got := s.DaemonPasswordHash(); got != hash {
		t.Fatalf("DaemonPasswordHash() = %q, want the stored hash", got)
	}
	view := s.LoadDaemonConfig()
	if _, present := view["auth"]; present {
		t.Fatalf("config wire view must not expose an auth block: %+v", view["auth"])
	}
	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatalf("marshal config view: %v", err)
	}
	if strings.Contains(string(encoded), hash) || strings.Contains(string(encoded), "passwordSet") {
		t.Fatalf("config wire view leaked auth material: %s", encoded)
	}
}

func TestSetDaemonPasswordHashRoundTripsAndClears(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)

	hash, err := HashDaemonPassword("hunter2")
	if err != nil {
		t.Fatalf("HashDaemonPassword: %v", err)
	}
	if err := s.SetDaemonPasswordHash(hash); err != nil {
		t.Fatalf("SetDaemonPasswordHash: %v", err)
	}
	if !VerifyDaemonPassword(s.DaemonPasswordHash(), "hunter2") {
		t.Fatal("the stored hash must verify")
	}

	if err := s.SetDaemonPasswordHash(""); err != nil {
		t.Fatalf("SetDaemonPasswordHash(clear): %v", err)
	}
	if got := s.DaemonPasswordHash(); got != "" {
		t.Fatalf("DaemonPasswordHash() after clear = %q, want empty", got)
	}
	if _, present := s.LoadDaemonConfig()["auth"]; present {
		t.Fatal("config wire view must not expose an auth block")
	}
}

func TestSetDaemonPasswordHashKeepsOtherSettings(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	s.SaveDaemonConfig(map[string]any{"appendSystemPrompt": "be brief"})

	hash, _ := HashDaemonPassword("hunter2")
	if err := s.SetDaemonPasswordHash(hash); err != nil {
		t.Fatalf("SetDaemonPasswordHash: %v", err)
	}

	if got := s.LoadDaemonConfig()["appendSystemPrompt"]; got != "be brief" {
		t.Fatalf("appendSystemPrompt = %v, want it preserved", got)
	}
	// Saving other settings must not disturb the password block on disk.
	if got := s.DaemonPasswordHash(); got == "" {
		t.Fatal("SaveDaemonConfig dropped the stored password hash")
	}
}

func TestStaleConfigRefusesWrites(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	const stale = `{"version":2,"daemon":{}}`
	if err := os.WriteFile(path, []byte(stale), 0600); err != nil {
		t.Fatal(err)
	}
	st := New(dir)
	if _, err := st.LoadDaemonConfigChecked(); err == nil || !strings.Contains(err.Error(), "version") {
		t.Error("unsupported version accepted")
	}
	if err := st.SaveDaemonConfig(map[string]any{"appendSystemPrompt": "unsafe"}); err == nil {
		t.Error("patched unknown format")
	}
	if err := st.SetDaemonPasswordHash(""); err == nil {
		t.Error("cleared unknown format")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != stale {
		t.Fatal("changed unknown format")
	}
}

func TestClearingDaemonPasswordDoesNotRestoreRootFallback(t *testing.T) {
	dir := t.TempDir()
	st := New(dir)
	hash, err := HashDaemonPassword("fixture-old")
	if err != nil {
		t.Fatal(err)
	}
	body := `{"auth":{"password":"` + hash + `"},"daemon":{"auth":{"password":"` + hash + `"}}}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if err := st.SetDaemonPasswordHash(""); err != nil {
		t.Fatal(err)
	}
	if got := New(dir).DaemonPasswordHash(); got != "" {
		t.Fatal("cleared password returned on restart")
	}
}
