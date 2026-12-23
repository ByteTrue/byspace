package server

import (
	"context"
	"errors"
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

func TestHostQuotaScopeIgnoresOMPOptionsAndInvalidatesActualLaunchChange(t *testing.T) {
	plan := "Fixture Plus"
	good := providers.AccountUsage{
		Status: "available", AccountID: "account-one", PlanLabel: &plan,
		Windows: []providers.AccountUsageWindow{{ID: "weekly", Label: "Weekly", UsedPct: func() *float64 { value := 37.0; return &value }()}},
	}
	dir := t.TempDir()
	launcher := filepath.Join(dir, "quota-owned-launcher.cmd")
	writeQuotaLauncherFixture(t, launcher, "@exit /b 0\r\n")
	entry := map[string]any{
		"command": []any{launcher},
		"env":     map[string]any{"XDG_CONFIG_HOME": filepath.Dir(launcher)},
		"label":   "OMP One",
		"options": map[string]any{
			"fast_mode":  false,
			"sessionDir": filepath.Join(dir, "sessions-one"),
			"smolModel":  "haiku-one",
			"slowModel":  "sonnet-one",
			"planModel":  "opus-one",
		},
	}
	srv := newIsolatedTestServer(t, t.TempDir())
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"omp": entry}}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	srv.fetchAccountUsageReports = func(context.Context, providers.LaunchConfig) ([]providers.AccountUsage, error) {
		calls++
		if calls == 1 {
			return []providers.AccountUsage{good}, nil
		}
		return nil, errors.New("synthetic refresh failure")
	}
	initial := srv.providerAccountUsage(t.Context(), "omp", true)
	if len(initial) != 1 || initial[0].Status != "available" || initial[0].PlanLabel == nil || *initial[0].PlanLabel != plan {
		t.Fatalf("initial=%+v", initial)
	}

	// These OMP launch/display preferences do not change the `omp usage --json`
	// account identity. Toggling fast_mode false->true and changing other benign
	// options must retain the cached report and failed-refresh history.
	entry["label"] = "OMP Renamed"
	entry["options"] = map[string]any{
		"fast_mode":    true,
		"sessionDir":   filepath.Join(dir, "sessions-two"),
		"rpcTimeoutMs": 90000,
		"smolModel":    "haiku-two",
		"slowModel":    "sonnet-two",
		"planModel":    "opus-two",
	}
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"omp": entry}}); err != nil {
		t.Fatal(err)
	}
	cached := srv.providerAccountUsage(t.Context(), "omp", false)
	if calls != 1 {
		t.Fatalf("benign OMP option change launched the usage reader: calls=%d", calls)
	}
	if len(cached) != 1 || cached[0].Status != "available" || cached[0].AccountID != good.AccountID || cached[0].PlanLabel == nil || *cached[0].PlanLabel != plan || len(cached[0].Windows) != 1 || *cached[0].Windows[0].UsedPct != 37 {
		t.Fatalf("benign OMP option change discarded cached report: %+v", cached)
	}
	failed := srv.providerAccountUsage(t.Context(), "omp", true)
	if calls != 2 || len(failed) != 1 || failed[0].Status != "error" || failed[0].Error == nil {
		t.Fatalf("failed refresh=%+v calls=%d", failed, calls)
	}
	last := failed[0].LastSuccessful
	if last == nil || last.Status != "available" || last.AccountID != good.AccountID || last.PlanLabel == nil || *last.PlanLabel != plan || len(last.Windows) != 1 || *last.Windows[0].UsedPct != 37 {
		t.Fatalf("benign OMP option change lost last good report: %+v", failed)
	}

	// An actual launch/account change still invalidates both the cache and history.
	entry["env"].(map[string]any)["SYNTHETIC_ACCOUNT_SCOPE"] = "different-account"
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"omp": entry}}); err != nil {
		t.Fatal(err)
	}
	invalidated := srv.providerAccountUsage(t.Context(), "omp", false)
	if len(invalidated) != 1 || invalidated[0].Status != "not_fetched" || invalidated[0].AccountID != "" || invalidated[0].LastSuccessful != nil || len(invalidated[0].Windows) != 0 {
		t.Fatalf("actual launch change reused cached report: %+v", invalidated)
	}
	failedAfterLaunchChange := srv.providerAccountUsage(t.Context(), "omp", true)
	if calls != 3 || len(failedAfterLaunchChange) != 1 || failedAfterLaunchChange[0].Status != "error" || failedAfterLaunchChange[0].Error == nil || failedAfterLaunchChange[0].LastSuccessful != nil {
		t.Fatalf("failed refresh after launch change=%+v calls=%d", failedAfterLaunchChange, calls)
	}
}

func TestHostQuotaScopeIgnoresBenignConfigAndResetsLaunchIdentity(t *testing.T) {
	plan := "Fixture Plus"
	good := providers.AccountUsage{
		Status: "available", AccountID: "account-one", PlanLabel: &plan,
		Windows: []providers.AccountUsageWindow{{ID: "weekly", Label: "Weekly", UsedPct: func() *float64 { value := 37.0; return &value }()}},
	}
	for _, test := range []struct {
		name     string
		mutate   func(entry map[string]any, replacement string)
		retained bool
	}{
		{"failUsage", func(entry map[string]any, _ string) { entry["failUsage"] = true }, true},
		{"label", func(entry map[string]any, _ string) { entry["label"] = "Renamed display" }, true},
		{"description", func(entry map[string]any, _ string) { entry["description"] = "Display-only description" }, true},
		{"models", func(entry map[string]any, _ string) {
			entry["models"] = []any{map[string]any{"id": "display-only", "label": "Display Only"}}
		}, true},
		{"additionalModels", func(entry map[string]any, _ string) {
			entry["additionalModels"] = []any{map[string]any{"id": "extra-display", "label": "Extra Display"}}
		}, true},
		{"command", func(entry map[string]any, replacement string) {
			entry["command"] = []any{replacement}
		}, false},
		{"env", func(entry map[string]any, _ string) {
			entry["env"].(map[string]any)["SYNTHETIC_ACCOUNT_SCOPE"] = "different-account"
		}, false},
		{"extends", func(entry map[string]any, _ string) { entry["extends"] = "muse" }, false},
		{"extraArgs", func(entry map[string]any, _ string) {
			entry["extraArgs"] = []any{"--profile", "different-account"}
		}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			launcher := filepath.Join(dir, "quota-owned-launcher.cmd")
			replacement := filepath.Join(dir, "replacement-launcher.cmd")
			writeQuotaLauncherFixture(t, launcher, "@exit /b 0\r\n")
			writeQuotaLauncherFixture(t, replacement, "@exit /b 0\r\n")
			entry := map[string]any{
				"command": []any{launcher},
				"env":     map[string]any{"XDG_CONFIG_HOME": filepath.Dir(launcher)},
			}
			srv := newIsolatedTestServer(t, t.TempDir())
			if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"omp": entry}}); err != nil {
				t.Fatal(err)
			}
			calls := 0
			srv.fetchAccountUsageReports = func(context.Context, providers.LaunchConfig) ([]providers.AccountUsage, error) {
				calls++
				if calls == 1 {
					return []providers.AccountUsage{good}, nil
				}
				return nil, errors.New("synthetic refresh failure")
			}
			initial := srv.providerAccountUsage(t.Context(), "omp", true)
			if len(initial) != 1 || initial[0].Status != "available" || initial[0].PlanLabel == nil || *initial[0].PlanLabel != plan {
				t.Fatalf("initial=%+v", initial)
			}
			test.mutate(entry, replacement)
			if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"omp": entry}}); err != nil {
				t.Fatal(err)
			}
			cached := srv.providerAccountUsage(t.Context(), "omp", false)
			if test.retained {
				if len(cached) != 1 || cached[0].Status != "available" || cached[0].PlanLabel == nil || *cached[0].PlanLabel != plan {
					t.Fatalf("benign config change discarded cached report: %+v", cached)
				}
			} else if len(cached) != 1 || cached[0].Status != "not_fetched" || cached[0].LastSuccessful != nil {
				t.Fatalf("launch identity change reused cached report: %+v", cached)
			}
			failed := srv.providerAccountUsage(t.Context(), "omp", true)
			if calls != 2 || len(failed) != 1 || failed[0].Status != "error" || failed[0].Error == nil {
				t.Fatalf("failed refresh=%+v calls=%d", failed, calls)
			}
			if test.retained {
				last := failed[0].LastSuccessful
				if last == nil || last.Status != "available" || last.AccountID != good.AccountID || last.PlanLabel == nil || *last.PlanLabel != plan || len(last.Windows) != 1 || *last.Windows[0].UsedPct != 37 {
					t.Fatalf("failed refresh lost last good report: %+v", failed)
				}
			} else if failed[0].LastSuccessful != nil {
				t.Fatalf("failed refresh retained report across launch identity change: %+v", failed)
			}
		})
	}
}
