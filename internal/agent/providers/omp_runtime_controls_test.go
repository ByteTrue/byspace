package providers

import (
	"os"
	"testing"
)

func TestConfiguredOMPFastModeIsAcknowledgedBeforeSessionStarts(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg := LaunchConfig{
		Provider: "byomp", Cwd: t.TempDir(), Env: append(os.Environ(), processExitHelperEnv+"=omp"),
		ProviderOptions: map[string]any{"fast_mode": true},
		ProviderConfig:  map[string]any{"extends": "omp", "command": []any{exe, "-test.run=^TestProcessExitSubprocessHelper$", "--"}},
	}
	session, err := StartProviderSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	managed, ok := session.(*OMPManagedSession)
	if !ok {
		t.Fatalf("session type = %T", session)
	}
	managed.mu.Lock()
	got := managed.featureValues["fast_mode"]
	managed.mu.Unlock()
	if got != true {
		t.Fatalf("fast_mode = %#v, want true", got)
	}
}

func TestOMPRejectsUnsupportedApprovalMode(t *testing.T) {
	if _, err := ompApprovalArgs("plan"); err == nil {
		t.Fatal("unsupported OMP mode accepted")
	}
}
