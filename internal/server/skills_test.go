package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func waitForProviderCatalogIdle(srv *Server) {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		srv.providerCatalogMu.Lock()
		busy := len(srv.providerCatalogRefreshing) > 0
		srv.providerCatalogMu.Unlock()
		if !busy {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// sandboxUserHome redirects os.UserHomeDir() at a temp dir.
//
// The skills code writes under the user's home, and running the suite must not install into the
// machine it runs on. Both variables matter: Go reads HOME on unix and USERPROFILE on Windows.
func sandboxUserHome(t *testing.T) string {
	t.Helper()
	// Host provider probes can outlive the test and recreate the disposable home.
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(git))
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	return userHome
}

// Constructing a server must not write to the developer's real skill homes.
//
// It used to run the startup repair from New. Every test that built a server without redirecting
// the user home installed the reference skill into ~/.agents/skills and ~/.claude/skills, so a
// skill the developer had uninstalled kept coming back after test runs. The real entry points call
// AutoUpdateInstalledSkills explicitly; this pins both halves and the empty default.
func TestWireSkillOpsStripsDaemonInternalTargets(t *testing.T) {
	ops := wireSkillOps([]skillOp{{Kind: "add", Name: "byspace", Targets: []string{"agents", "claude"}}})
	if len(ops) != 1 || ops[0]["kind"] != "add" || ops[0]["name"] != "byspace" {
		t.Fatalf("ops = %+v", ops)
	}
	if _, present := ops[0]["targets"]; present {
		t.Fatalf("wire op leaked daemon-internal targets: %+v", ops[0])
	}
}

func TestSkillInstallRequiresAnExplicitSelection(t *testing.T) {
	userHome := sandboxUserHome(t)
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(t.TempDir(), "home"), Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	defer waitForProviderCatalogIdle(srv)
	defer srv.Close()

	installedAt := func() []string {
		t.Helper()
		present := make([]string, 0, 2)
		for _, home := range skillHomes(userHome) {
			if _, statErr := os.Stat(filepath.Join(home.Dir, "byspace")); statErr == nil {
				present = append(present, home.ID)
			}
		}
		return present
	}
	if got := installedAt(); len(got) != 0 {
		t.Fatalf("constructing a server installed skills into %v", got)
	}

	// A daemon start with no stored selection installs nothing.
	srv.AutoUpdateInstalledSkills()
	if got := installedAt(); len(got) != 0 {
		t.Fatalf("startup without a selection installed into %v", got)
	}

	// An explicit selection is what makes installation happen.
	srv.store.SaveDaemonConfig(map[string]any{
		"skillsSelection": map[string]any{"mode": "custom", "skills": []any{"byspace"}},
	})
	srv.AutoUpdateInstalledSkills()
	if got := installedAt(); len(got) != 2 {
		t.Fatalf("startup with an explicit selection installed into %v, want both agent homes", got)
	}
}

func TestSkillsInstallAndUninstallRemovesAllManagedSkillDirs(t *testing.T) {
	sourceDir := bundledSkillsForTest(t)
	if sourceDir == "" {
		t.Fatal("expected non-empty bundled skills sourceDir")
	}
	userHome := t.TempDir()
	sel := map[string]any{"mode": "all"}
	targets := []string{"agents", "claude"}

	// 1. Initially not-installed.
	st0 := getSkillsStatus(sourceDir, userHome, sel, targets)
	if st0.State != "not-installed" || len(st0.Installed) != 0 {
		t.Fatalf("expected initial state not-installed, got %+v", st0)
	}

	// 2. Reconcile installs bundled skills into both ~/.agents/skills and ~/.claude/skills.
	if err := applySkillsStatus(sourceDir, userHome, st0); err != nil {
		t.Fatalf("applySkillsStatus install: %v", err)
	}
	st1 := getSkillsStatus(sourceDir, userHome, sel, targets)
	if st1.State != "up-to-date" || len(st1.Installed) == 0 {
		t.Fatalf("expected up-to-date after install, got %+v", st1)
	}
	for _, dir := range []string{
		filepath.Join(userHome, ".agents", "skills", "byspace"),
		filepath.Join(userHome, ".claude", "skills", "byspace"),
	} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("expected %s to exist after install: %v", dir, err)
		}
	}

	// 3. Uninstall removes all managed skill directories and transitions back to not-installed.
	st2, err := uninstallSkills(sourceDir, userHome, sel, targets)
	if err != nil {
		t.Fatalf("uninstallSkills: %v", err)
	}
	if st2.State != "not-installed" || len(st2.Installed) != 0 {
		t.Fatalf("expected not-installed and 0 installed skills after uninstall, got %+v", st2)
	}
	for _, dir := range []string{
		filepath.Join(userHome, ".agents", "skills", "byspace"),
		filepath.Join(userHome, ".claude", "skills", "byspace"),
	} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be removed after uninstall, stat err=%v", dir, err)
		}
	}
}
