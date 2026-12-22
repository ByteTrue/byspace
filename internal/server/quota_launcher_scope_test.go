package server

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
)

func writeQuotaLauncherFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
}

func quotaLauncherServer(t *testing.T, launcher string) *Server {
	t.Helper()
	srv := newIsolatedTestServer(t, t.TempDir())
	entry := map[string]any{
		"command": []any{launcher},
		"env":     map[string]any{"XDG_CONFIG_HOME": filepath.Dir(launcher)},
	}
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"omp": entry}}); err != nil {
		t.Fatal(err)
	}
	return srv
}

func TestHostQuotaLauncherMetadataChangesUsageScope(t *testing.T) {
	dir := t.TempDir()
	launcher := filepath.Join(dir, "quota-owned-launcher.cmd")
	writeQuotaLauncherFixture(t, launcher, "@exit /b 0\r\n")
	cfg := providers.LaunchConfig{
		Provider:       "omp",
		Cwd:            dir,
		Env:            []string{"PATH=" + dir},
		ProviderConfig: map[string]any{"enabled": true, "command": []any{launcher}},
	}
	before, err := usageScope(cfg)
	if err != nil {
		t.Fatal(err)
	}
	writeQuotaLauncherFixture(t, launcher, "@rem replaced owned launcher with different account implementation\r\n@exit /b 0\r\n")
	after, err := usageScope(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if before == after {
		t.Fatal("replacing an owned launcher at the same path reused the previous quota scope")
	}
	cfg.Env = []string{"PATH=" + dir, "QUOTA_SCOPE_OTHER=1"}
	changedEnv, err := usageScope(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if changedEnv == after {
		t.Fatal("effective environment change reused quota scope")
	}
	cfg.Env = []string{"PATH=" + dir}
	cfg.Cwd = t.TempDir()
	changedCwd, err := usageScope(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if changedCwd == after {
		t.Fatal("cwd change reused quota scope")
	}
	wrapper := filepath.Join(dir, "quota-wrapper.mjs")
	writeQuotaLauncherFixture(t, wrapper, "// first wrapper\n")
	wrapperCfg := providers.LaunchConfig{
		Provider:       "omp",
		Cwd:            dir,
		Env:            []string{"PATH=" + dir},
		ProviderConfig: map[string]any{"enabled": true, "command": []any{launcher, wrapper}},
	}
	beforeWrapper, err := usageScope(wrapperCfg)
	if err != nil {
		t.Fatal(err)
	}
	writeQuotaLauncherFixture(t, wrapper, "// replacement wrapper with different account implementation\n")
	afterWrapper, err := usageScope(wrapperCfg)
	if err != nil {
		t.Fatal(err)
	}
	if beforeWrapper == afterWrapper {
		t.Fatal("replacing a wrapper file at the same path reused the previous quota scope")
	}
}

func TestHostCachedQuotaDiscardsReplacedLauncher(t *testing.T) {
	dir := t.TempDir()
	launcher := filepath.Join(dir, "quota-owned-launcher.cmd")
	writeQuotaLauncherFixture(t, launcher, "@exit /b 0\r\n")
	srv := quotaLauncherServer(t, launcher)
	calls := 0
	srv.fetchAccountUsageReports = func(context.Context, providers.LaunchConfig) ([]providers.AccountUsage, error) {
		calls++
		plan := "first"
		if calls > 1 {
			plan = "replacement"
		}
		return []providers.AccountUsage{{Status: "available", AccountID: "account", PlanLabel: &plan, Windows: []providers.AccountUsageWindow{}}}, nil
	}
	first := srv.providerAccountUsage(t.Context(), "omp", true)
	if len(first) != 1 || first[0].Status != "available" || first[0].PlanLabel == nil || *first[0].PlanLabel != "first" {
		t.Fatalf("initial=%+v", first)
	}
	writeQuotaLauncherFixture(t, launcher, "@rem replacement launcher bytes with a different length\r\n@exit /b 0\r\n")
	cached := srv.providerAccountUsage(t.Context(), "omp", false)
	if len(cached) != 1 || cached[0].Status != "not_fetched" || cached[0].AccountID != "" || cached[0].LastSuccessful != nil || len(cached[0].Windows) != 0 {
		t.Fatalf("cached list reused replaced launcher account: %+v", cached)
	}
	if calls != 1 {
		t.Fatalf("cached list launched replacement provider: calls=%d", calls)
	}
	refreshed := srv.providerAccountUsage(t.Context(), "omp", true)
	if len(refreshed) != 1 || refreshed[0].Status != "available" || refreshed[0].PlanLabel == nil || *refreshed[0].PlanLabel != "replacement" || calls != 2 {
		t.Fatalf("replacement refresh=%+v calls=%d", refreshed, calls)
	}
}

func TestHostInFlightQuotaRefreshDiscardsReplacedLauncher(t *testing.T) {
	dir := t.TempDir()
	launcher := filepath.Join(dir, "quota-owned-launcher.cmd")
	writeQuotaLauncherFixture(t, launcher, "@exit /b 0\r\n")
	srv := quotaLauncherServer(t, launcher)
	started, release := make(chan struct{}), make(chan struct{})
	srv.fetchAccountUsageReports = func(context.Context, providers.LaunchConfig) ([]providers.AccountUsage, error) {
		close(started)
		<-release
		return []providers.AccountUsage{{Status: "available", AccountID: "stale-account", Windows: []providers.AccountUsageWindow{}}}, nil
	}
	done := make(chan []providers.AccountUsage, 1)
	go func() { done <- srv.providerAccountUsage(t.Context(), "omp", true) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("refresh did not start")
	}
	writeQuotaLauncherFixture(t, launcher, "@rem replaced while refresh was in flight\r\n@exit /b 0\r\n")
	close(release)
	select {
	case reports := <-done:
		if len(reports) != 1 || reports[0].Status != "not_fetched" || reports[0].AccountID != "" || reports[0].LastSuccessful != nil || len(reports[0].Windows) != 0 {
			t.Fatalf("in-flight replacement returned stale account: %+v", reports)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("refresh did not finish")
	}
	cached := srv.providerAccountUsage(t.Context(), "omp", false)
	if len(cached) != 1 || cached[0].Status != "not_fetched" || cached[0].AccountID != "" || cached[0].LastSuccessful != nil {
		t.Fatalf("discarded in-flight report entered cache: %+v", cached)
	}
}

func TestHostQuotaListUsesLauncherMetadataWithoutExecutingIt(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "launcher-executed")
	launcher := filepath.Join(dir, "quota-owned-launcher")
	var body string
	if runtime.GOOS == "windows" {
		launcher += ".cmd"
		body = "@echo touched>\"" + marker + "\"\r\n@exit /b 0\r\n"
	} else {
		body = "#!/bin/sh\nprintf touched > '" + marker + "'\nexit 0\n"
	}
	writeQuotaLauncherFixture(t, launcher, body)
	srv := quotaLauncherServer(t, launcher)
	reports := srv.providerAccountUsage(t.Context(), "omp", false)
	if len(reports) != 1 || reports[0].Status != "not_fetched" || reports[0].AccountID != "" || reports[0].LastSuccessful != nil {
		t.Fatalf("initial metadata-only list=%+v", reports)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("metadata-only list executed the launcher: %v", err)
	}
}
