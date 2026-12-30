package providerinstallation_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/providerinstallation"
)

func TestDistinctInspectionAndCheckDeadlines(t *testing.T) {
	launch, _ := fixture(t, "codex", "0.127.0")
	launch.Env = append(launch.Env, "INSTALLATION_VERSION_WAIT="+launch.Cwd+"/wait")
	service := providerinstallation.New(providerinstallation.Options{
		Resolve:        func(string) (providerinstallation.Launch, error) { return launch, nil },
		InspectTimeout: 3 * time.Second,
		CheckTimeout:   10 * time.Second,
		ReadRelease: func(ctx context.Context, _ providerinstallation.Launch) (string, error) {
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) < 5*time.Second {
				t.Errorf("check inherited inspection budget: %v", deadline)
			}
			return "0.127.0", nil
		},
	})
	defer service.Close()
	inspection, err := service.Inspect(context.Background(), "codex", false)
	if err != nil || inspection.Status != "error" {
		t.Fatalf("inspection deadline = %+v, %v", inspection, err)
	}
	launch.Env = launch.Env[:len(launch.Env)-1]
	check, err := service.Check(context.Background(), "codex", false)
	if err != nil || check.Status != "current" {
		t.Fatalf("check budget = %+v, %v", check, err)
	}
}

func TestExternalProviderCannotLaunchAnUpdater(t *testing.T) {
	service := providerinstallation.New(providerinstallation.Options{Resolve: func(string) (providerinstallation.Launch, error) {
		return providerinstallation.Launch{Kind: "opencode", Command: "http://127.0.0.1:9", Cwd: t.TempDir()}, nil
	}})
	defer service.Close()
	inspection, err := service.Inspect(context.Background(), "external", false)
	if err != nil || inspection.Status != "unsupported" || inspection.CanUpdate {
		t.Fatalf("external inspection = %+v, %v", inspection, err)
	}
	if _, err := service.Update("external"); err == nil {
		t.Fatal("external updater accepted")
	}
	if service.Snapshot("external") != nil {
		t.Fatal("external updater was launched")
	}
}

func TestExternalOpenCodeServerCannotLaunchLocalUpdater(t *testing.T) {
	launch, record := fixture(t, "opencode", "2.0.11")
	launch.Env = append(launch.Env, "OPENCODE_SERVER_URL=http://127.0.0.1:9")
	service := providerinstallation.New(providerinstallation.Options{Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil }})
	defer service.Close()
	inspection, err := service.Inspect(context.Background(), "external", false)
	if err != nil || inspection.Status != "unsupported" || inspection.CanUpdate {
		t.Fatalf("external server inspection = %s, canUpdate=%v, %v", inspection.Status, inspection.CanUpdate, err)
	}
	if _, err := service.Update("external"); err == nil {
		t.Fatal("external server updater accepted")
	}
	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Fatalf("external server launched local CLI: %v", err)
	}
}

func TestReleaseCacheFollowsEffectiveClaudeChannel(t *testing.T) {
	launch, _ := fixture(t, "claude", "2.1.323 (Claude Code)")
	root := t.TempDir()
	launch.Env = append(launch.Env, "CLAUDE_CONFIG_DIR="+root)
	reads := 0
	service := providerinstallation.New(providerinstallation.Options{
		Resolve:     func(string) (providerinstallation.Launch, error) { return launch, nil },
		ReadRelease: func(context.Context, providerinstallation.Launch) (string, error) { reads++; return "2.1.324", nil },
	})
	defer service.Close()
	for _, channel := range []string{"stable", "rc"} {
		if err := os.WriteFile(filepath.Join(root, "settings.json"), []byte(`{"autoUpdatesChannel":"`+channel+`"}`), 0600); err != nil {
			t.Fatal(err)
		}
		check, err := service.Check(context.Background(), "claude", false)
		if err != nil || check.Status != "available" {
			t.Fatalf("check = %+v, %v", check, err)
		}
	}
	if reads != 2 {
		t.Fatalf("effective channel change reused release cache: %d reads", reads)
	}
}

func TestOperationsRemainBoundToTheirSavedLaunch(t *testing.T) {
	launch, _ := fixture(t, "pi", "1.0.0")
	service := providerinstallation.New(providerinstallation.Options{Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil }})
	defer service.Close()
	if _, err := service.Update("pi"); err != nil {
		t.Fatal(err)
	}
	waitOperation(t, service, "pi", "succeeded")
	launch.Env = append(launch.Env, "CONFIG_REVISION=2", "INSTALLATION_WAIT="+filepath.Join(t.TempDir(), "wait"))
	if operation := service.Snapshot("pi"); operation != nil {
		t.Fatalf("old operation belongs to a different launch: %+v", operation)
	}
	current, err := service.Update("pi")
	if err != nil {
		t.Fatal(err)
	}
	previous := launch
	launch.Env = append(slices.Clone(launch.Env), "CONFIG_REVISION=3")
	if _, err := service.Update("pi"); err == nil {
		t.Fatal("returned an operation for the previous launch")
	}
	if err := service.Cancel("pi", current.ID); err != nil {
		t.Fatal(err)
	}
	replacement := launch
	launch = previous
	waitOperation(t, service, "pi", "cancelled")
	launch = replacement
	next, err := service.Update("pi")
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Cancel("pi", current.ID); err == nil {
		t.Fatal("previous operation's ID cancelled the replacement")
	}
	if got := service.Snapshot("pi"); got == nil || got.ID != next.ID || got.Status != "running" {
		t.Fatalf("replacement operation = %+v", got)
	}
}

func TestProgressIsSanitizedAcrossWritesAndUTF8Bounded(t *testing.T) {
	launch, _ := fixture(t, "pi", "1.0.0")
	launch.Env = append(launch.Env, "INSTALLATION_CONTROL_OUTPUT=1")
	service := providerinstallation.New(providerinstallation.Options{Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil }, OutputLimit: 7})
	defer service.Close()
	if _, err := service.Update("pi"); err != nil {
		t.Fatal(err)
	}
	op := waitOperation(t, service, "pi", "succeeded")
	if op.Output != "红色\n" || !op.Truncated {
		t.Fatalf("unsafe progress = %+v", op)
	}
}

func TestCheckUsesOneConfiguredLaunchForInspectionAndRelease(t *testing.T) {
	first, _ := fixture(t, "pi", "1.0.0")
	second, _ := fixture(t, "pi", "2.0.0")
	resolutions := 0
	service := providerinstallation.New(providerinstallation.Options{
		Resolve: func(string) (providerinstallation.Launch, error) {
			resolutions++
			if resolutions == 1 {
				return first, nil
			}
			return second, nil
		},
		ReadRelease: func(context.Context, providerinstallation.Launch) (string, error) { return "1.1.0", nil },
	})
	defer service.Close()
	check, err := service.Check(context.Background(), "pi", false)
	if err != nil || check.Status != "available" {
		t.Fatalf("mixed configured launches: %+v, %v", check, err)
	}
}

func TestOfflinePolicyPreservesUnsupportedCheckForNativeUpdater(t *testing.T) {
	launch, record := fixture(t, "copilot", "GitHub Copilot CLI 1.0.110")
	launch.ChecksDisabled = true
	service := providerinstallation.New(providerinstallation.Options{Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil }})
	defer service.Close()
	check, err := service.Check(context.Background(), "copilot", false)
	if err != nil || check.Status != "unsupported" {
		t.Fatalf("unsupported check became offline error: %+v, %v", check, err)
	}
	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Fatalf("unsupported check launched a probe: %v", err)
	}
	if _, err := service.Update("copilot"); err != nil {
		t.Fatal(err)
	}
	waitOperation(t, service, "copilot", "succeeded")
}

func TestOfflineChecksNeverReadReleasesOrLaunchNativeChecks(t *testing.T) {
	for _, kind := range []string{"codex", "hoplite", "omp"} {
		t.Run(kind, func(t *testing.T) {
			launch, record := fixture(t, kind, "0.127.0")
			launch.ChecksDisabled = true
			service := providerinstallation.New(providerinstallation.Options{
				Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil },
				ReadRelease: func(context.Context, providerinstallation.Launch) (string, error) {
					t.Error("offline check read a release")
					return "99.0.0", nil
				},
			})
			defer service.Close()
			for _, refresh := range []bool{false, true} {
				check, err := service.Check(context.Background(), kind, refresh)
				if err != nil || check.Status != "unknown" || check.Message != "Provider update checks are disabled by the host" {
					t.Fatalf("offline check = %+v, %v", check, err)
				}
			}
			if data, err := os.ReadFile(record); !os.IsNotExist(err) {
				t.Fatalf("offline check launched a command: %q, %v", data, err)
			}
			inspection, err := service.Inspect(context.Background(), kind, false)
			if err != nil || inspection.Status != "installed" || inspection.Version != "0.127.0" {
				t.Fatalf("offline inspection = %+v, %v", inspection, err)
			}
			if kind == "omp" {
				if _, err := service.Update(kind); err != nil {
					t.Fatal(err)
				}
				waitOperation(t, service, kind, "succeeded")
				data, _ := os.ReadFile(record)
				if !strings.HasSuffix(string(data), "update\n") {
					t.Fatalf("explicit update lost: %q", data)
				}
			}
		})
	}
}
