package providerinstallation_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/providerinstallation"
)

func waitOperation(t *testing.T, s *providerinstallation.Service, id, status string) *providerinstallation.Operation {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		op := s.Snapshot(id)
		if op != nil && op.Status == status {
			return op
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("operation = %+v; wanted %s", s.Snapshot(id), status)
	return nil
}

func TestCodexStandaloneUpdaterUsesInstallationHome(t *testing.T) {
	launch, _ := fixture(t, "codex", "codex-cli 1.0.0")
	root := t.TempDir()
	executable := filepath.Join(root, "packages", "standalone", "bin", "codex.exe")
	if err := os.MkdirAll(filepath.Dir(executable), 0700); err != nil {
		t.Fatal(err)
	}
	input, err := os.Open(launch.Command)
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	output, err := os.OpenFile(executable, os.O_CREATE|os.O_WRONLY, 0700)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(output, input); err != nil {
		t.Fatal(err)
	}
	if err := output.Close(); err != nil {
		t.Fatal(err)
	}
	launch.Command = executable
	launch.Env = append(launch.Env, "CODEX_HOME=other-account", "INSTALLATION_RECORD_HOME=1")
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	service := providerinstallation.New(providerinstallation.Options{Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil }})
	defer service.Close()
	if _, err := service.Update("codex"); err != nil {
		t.Fatal(err)
	}
	op := waitOperation(t, service, "codex", "succeeded")
	if !strings.Contains(op.Output, "CODEX_HOME="+canonicalRoot+"\n") {
		t.Fatalf("updater home = %q", op.Output)
	}
}

func TestInspectionInFlightSharingAndDeadline(t *testing.T) {
	launch, record := fixture(t, "pi", "1.0.0")
	release := filepath.Join(t.TempDir(), "release")
	launch.Env = append(launch.Env, "INSTALLATION_VERSION_WAIT="+release)
	service := providerinstallation.New(providerinstallation.Options{Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil }, InspectTimeout: 2 * time.Second})
	defer service.Close()
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			inspection, err := service.Inspect(context.Background(), "pi", true)
			if err != nil || inspection.Status != "error" {
				t.Errorf("deadline = %+v, %v", inspection, err)
			}
		}()
	}
	wg.Wait()
	data, _ := os.ReadFile(record)
	if string(data) != "--version\n" {
		t.Fatalf("shared probe calls = %q", data)
	}
}

func TestNativeInstallationContracts(t *testing.T) {
	for _, tt := range []struct{ kind, banner, version, args, check string }{
		{"claude", "2.1.323 (Claude Code)", "2.1.323", "update", "available"},
		{"codex", "codex-cli 0.165.0", "0.165.0", "update", "available"},
		{"pi", "1.3.0", "1.3.0", "update --self", "available"},
		{"opencode", "1.19.5", "1.19.5", "upgrade", "unsupported"},
		{"copilot", "GitHub Copilot CLI 1.0.110.\nRun 'copilot update' to check for updates.", "1.0.110", "update", "unsupported"},
		{"omp", "omp/18.6.1", "18.6.1", "update", "available"},
		{"agy", "Antigravity 1.2.3", "1.2.3", "", "unsupported"},
		{"hoplite", "Hoplite 1.4.0", "1.4.0", "", "available"},
		{"muse", "Muse Code 1.4.18 (1.4.18-R8587.1)", "1.4.18-R8587.1", "", "available"},
	} {
		t.Run(tt.kind, func(t *testing.T) {
			launch, record := fixture(t, tt.kind, tt.banner)
			launch.Env = append(launch.Env, "INSTALLATION_CHECK=New version available: 99.0.0")
			service := providerinstallation.New(providerinstallation.Options{Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil }, ReadRelease: func(context.Context, providerinstallation.Launch) (string, error) { return "99.0.0", nil }})
			defer service.Close()
			inspection, err := service.Inspect(context.Background(), tt.kind, false)
			if err != nil || inspection.Version != tt.version || inspection.InstallURL == "" {
				t.Fatalf("inspection = %+v, %v", inspection, err)
			}
			check, err := service.Check(context.Background(), tt.kind, false)
			if err != nil || check.Status != tt.check {
				t.Fatalf("check = %+v, %v", check, err)
			}
			_, err = service.Update(tt.kind)
			if tt.args == "" {
				if err == nil || inspection.CanUpdate {
					t.Fatal("unsupported native updater advertised")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			waitOperation(t, service, tt.kind, "succeeded")
			data, _ := os.ReadFile(record)
			if !strings.HasSuffix(string(data), tt.args+"\n") {
				t.Fatalf("native args = %q", data)
			}
		})
	}
}

func TestAbsentConfiguredInstallationsHaveSafeGuides(t *testing.T) {
	for _, kind := range strings.Fields("claude codex copilot opencode pi omp agy hoplite muse") {
		t.Run(kind, func(t *testing.T) {
			launch, record := fixture(t, kind, "9.9.9")
			launch.Command = filepath.Join(t.TempDir(), "missing-configured-binary")
			service := providerinstallation.New(providerinstallation.Options{
				Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil },
				ReadRelease: func(context.Context, providerinstallation.Launch) (string, error) {
					t.Error("missing installation consulted a release source")
					return "", nil
				},
			})
			defer service.Close()
			inspection, err := service.Inspect(t.Context(), kind, false)
			if err != nil || inspection.Status != "not_installed" || inspection.Version != "" ||
				inspection.CanUpdate || !strings.HasPrefix(inspection.InstallURL, "https://") {
				t.Fatalf("missing inspection = %+v, %v", inspection, err)
			}
			if _, err := service.Check(t.Context(), kind, false); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(record); !os.IsNotExist(err) {
				t.Fatalf("missing command fell back to the fixture: %v", err)
			}
		})
	}
}

func TestUnsupportedProvidersNeverLaunch(t *testing.T) {
	for _, kind := range strings.Fields("cursor kimi kiro trae fx goose hermes mistral-vibe generic mock mock-slow") {
		t.Run(kind, func(t *testing.T) {
			launch, record := fixture(t, kind, "9.9.9")
			service := providerinstallation.New(providerinstallation.Options{Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil }})
			defer service.Close()
			inspection, err := service.Inspect(context.Background(), kind, false)
			if err != nil || inspection.Status != "unsupported" || inspection.CanUpdate {
				t.Fatalf("inspection = %+v, %v", inspection, err)
			}
			check, err := service.Check(context.Background(), kind, false)
			if err != nil || check.Status != "unsupported" {
				t.Fatalf("check = %+v, %v", check, err)
			}
			if _, err := service.Update(kind); err == nil {
				t.Fatal("unsupported update accepted")
			}
			if _, err := os.Stat(record); !os.IsNotExist(err) {
				t.Fatalf("unsupported provider launched: %v", err)
			}
		})
	}
}
func TestVersionOrderingAndInconclusiveRelease(t *testing.T) {
	for _, tt := range []struct{ installed, latest, status string }{
		{"2.1.323", "2.1.323", "current"}, {"2.1.323", "2.1.311", "current"}, {"2.1.323", "2.2.0", "available"},
		{"0.200.0-alpha.1", "0.200.0", "available"}, {"0.200.0", "0.200.0-alpha.1", "current"}, {"0.200.0-alpha.1", "0.200.0-alpha.2", "unknown"}, {"1.0.0", "<html>", "unknown"},
	} {
		t.Run(tt.installed+"/"+tt.latest, func(t *testing.T) {
			launch, _ := fixture(t, "codex", "codex-cli "+tt.installed)
			service := providerinstallation.New(providerinstallation.Options{Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil }, ReadRelease: func(context.Context, providerinstallation.Launch) (string, error) { return tt.latest, nil }})
			defer service.Close()
			check, err := service.Check(context.Background(), "codex", false)
			if err != nil || check.Status != tt.status {
				t.Fatalf("check = %+v, %v", check, err)
			}
		})
	}
}
func TestShortAndConclusiveCacheLifetimesAndLaunchIdentity(t *testing.T) {
	launch, _ := fixture(t, "claude", "2.1.323 (Claude Code)")
	var clock, reads atomic.Int64
	clock.Store(time.Now().UnixNano())
	var launchMu sync.Mutex
	latest := "<html>"
	service := providerinstallation.New(providerinstallation.Options{Resolve: func(string) (providerinstallation.Launch, error) {
		launchMu.Lock()
		defer launchMu.Unlock()
		return launch, nil
	}, Now: func() time.Time { return time.Unix(0, clock.Load()) }, ReadRelease: func(context.Context, providerinstallation.Launch) (string, error) { reads.Add(1); return latest, nil }})
	defer service.Close()
	check := func() {
		t.Helper()
		if _, err := service.Check(context.Background(), "id", false); err != nil {
			t.Fatal(err)
		}
	}
	check()
	check()
	if reads.Load() != 1 {
		t.Fatal("inconclusive result was not cached briefly")
	}
	clock.Add(int64(31 * time.Second))
	latest = "99.0.0"
	check()
	check()
	if reads.Load() != 2 {
		t.Fatal("short cache did not expire")
	}
	clock.Add(int64(time.Minute))
	check()
	if reads.Load() != 2 {
		t.Fatal("conclusive result did not remain cached")
	}
	clock.Add(int64(time.Hour))
	check()
	if reads.Load() != 3 {
		t.Fatal("long cache did not expire")
	}
	launchMu.Lock()
	launch.Env = append(launch.Env, "INSTALLATION_NEW_IDENTITY=1")
	launchMu.Unlock()
	check()
	if reads.Load() != 4 {
		t.Fatal("changed launch reused old cache")
	}
}
func TestUpdateFailureCancellationAndShutdown(t *testing.T) {
	t.Run("failure", func(t *testing.T) {
		launch, _ := fixture(t, "codex", "1.0.0")
		launch.Env = append(launch.Env, "INSTALLATION_FAIL=1")
		service := providerinstallation.New(providerinstallation.Options{Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil }})
		defer service.Close()
		if _, err := service.Update("id"); err != nil {
			t.Fatal(err)
		}
		op := waitOperation(t, service, "id", "failed")
		if !strings.Contains(op.Message, "3") || !strings.Contains(op.Output, "progress") {
			t.Fatalf("failure = %+v", op)
		}
	})
	for _, closeService := range []bool{false, true} {
		t.Run(fmt.Sprint("close=", closeService), func(t *testing.T) {
			launch, _ := fixture(t, "pi", "1.0.0")
			launch.Env = append(launch.Env, "INSTALLATION_WAIT="+filepath.Join(t.TempDir(), "never"))
			service := providerinstallation.New(providerinstallation.Options{Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil }})
			defer service.Close()
			op, err := service.Update("id")
			if err != nil {
				t.Fatal(err)
			}
			if closeService {
				service.Close()
			} else {
				if err := service.Cancel("id", "wrong-operation"); err == nil {
					t.Fatal("stale cancellation accepted")
				}
				if err := service.Cancel("id", op.ID); err != nil {
					t.Fatal(err)
				}
			}
			waitOperation(t, service, "id", "cancelled")
			if closeService {
				if _, err := service.Update("id"); err == nil {
					t.Fatal("update accepted after shutdown")
				}
			}
		})
	}
}
