package providers

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOMPSessionDirOptionFeedsListingAndImportIdentity(t *testing.T) {
	home := t.TempDir()
	sessionsRoot := filepath.Join(home, "custom-omp", "sessions")
	cwd := filepath.Join(home, "repo")
	if err := os.MkdirAll(filepath.Join(sessionsRoot, "project"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	sessionFile := filepath.Join(sessionsRoot, "project", "2026-01-02T03-04-05Z_native-omp-id.jsonl")
	content := `{"type":"title","title":"Configured OMP history"}` + "\n" +
		`{"type":"session","version":3,"id":"native-omp-id","cwd":` + mustJSONProvider(t, cwd) + `}` + "\n" +
		`{"type":"message","timestamp":"2026-01-02T03:04:05Z","message":{"role":"user","content":"hello configured omp"}}` + "\n"
	if err := os.WriteFile(sessionFile, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	config := map[string]any{
		"omp":      map[string]any{"options": map[string]any{"sessionDir": "~/custom-omp/sessions"}},
		"omp-work": map[string]any{"extends": "omp", "label": "OMP Work"},
	}
	effective := EffectiveProviderConfigs(config)
	for _, provider := range []string{"omp", "omp-work"} {
		entry, _ := effective[provider].(map[string]any)
		cfg := LaunchConfig{
			Provider: provider, ProviderConfig: entry, Cwd: cwd,
			Env: []string{"HOME=" + home, "USERPROFILE=" + home},
		}
		listed, err := ListOMPProviderSessions(cfg, cwd, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(listed) != 1 || listed[0].ProviderHandleID != sessionFile || listed[0].SessionID != "native-omp-id" || listed[0].Title != "Configured OMP history" {
			t.Fatalf("listed = %+v", listed)
		}
		resolved, err := ResolveOMPImportSession(cfg, "native-omp-id")
		if err != nil {
			t.Fatal(err)
		}
		if resolved.ProviderHandleID != sessionFile || resolved.SessionID != "native-omp-id" || resolved.Cwd != cwd {
			t.Fatalf("resolved by id = %+v", resolved)
		}
		resolved, err = ResolveOMPImportSession(cfg, sessionFile)
		if err != nil || resolved.ProviderHandleID != sessionFile || resolved.SessionID != "native-omp-id" {
			t.Fatalf("resolved by path = %+v, %v", resolved, err)
		}
	}
}
