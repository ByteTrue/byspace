package providerinstallation_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/providerinstallation"
)

func TestInstallationProcess(t *testing.T) {
	if os.Getenv("INSTALLATION_FIXTURE") != "1" {
		return
	}
	args := os.Args
	for len(args) > 0 && args[0] != "--" {
		args = args[1:]
	}
	args = args[1:]
	if file := os.Getenv("INSTALLATION_RECORD"); file != "" {
		f, _ := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		fmt.Fprintln(f, strings.Join(args, " "))
		f.Close()
	}
	if len(args) > 0 && args[0] == "--version" {
		if file := os.Getenv("INSTALLATION_VERSION_WAIT"); file != "" {
			for {
				if _, err := os.Stat(file); err == nil {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
		fmt.Print(os.Getenv("INSTALLATION_BANNER"))
		os.Exit(0)
	}
	if strings.Join(args, " ") == "update --check" {
		fmt.Print(os.Getenv("INSTALLATION_CHECK"))
		os.Exit(0)
	}
	if len(args) > 0 && (args[0] == "update" || args[0] == "upgrade") {
		if os.Getenv("INSTALLATION_RECORD_HOME") == "1" {
			fmt.Printf("CODEX_HOME=%s\n", os.Getenv("CODEX_HOME"))
		}
		if os.Getenv("INSTALLATION_CONTROL_OUTPUT") == "1" {
			for _, chunk := range []string{"xxxxxxxxxx\x1b[", "31m红色\x1b", "]0;hidden-title", "\a\x1b[0m\x00\n"} {
				fmt.Print(chunk)
				time.Sleep(10 * time.Millisecond)
			}
		} else {
			fmt.Print(strings.Repeat("progress\n", 100))
		}
		for os.Getenv("INSTALLATION_WAIT") != "" {
			if _, err := os.Stat(os.Getenv("INSTALLATION_WAIT")); err == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if os.Getenv("INSTALLATION_FAIL") == "1" {
			os.Exit(3)
		}
		os.Exit(0)
	}
	fmt.Fprint(os.Stderr, "unexpected fixture arguments")
	os.Exit(2)
}

func fixture(t *testing.T, kind, banner string) (providerinstallation.Launch, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(t.TempDir(), "calls")
	return providerinstallation.Launch{Kind: kind, Command: exe, Args: []string{"-test.run=^TestInstallationProcess$", "--"}, Env: append(os.Environ(), "INSTALLATION_FIXTURE=1", "INSTALLATION_BANNER="+banner, "INSTALLATION_RECORD="+record), Cwd: t.TempDir()}, record
}

func TestCheckReadsReleaseIndependentlyAndHonorsRefresh(t *testing.T) {
	launch, _ := fixture(t, "pi", "1.3.0")
	var reads atomic.Int32
	releases := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reads.Add(1); fmt.Fprint(w, `{"version":"1.5.2"}`) }))
	defer releases.Close()
	service := providerinstallation.New(providerinstallation.Options{Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil }, ReadRelease: func(ctx context.Context, _ providerinstallation.Launch) (string, error) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, releases.URL, nil)
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			return "", err
		}
		defer response.Body.Close()
		var value struct{ Version string }
		err = json.NewDecoder(response.Body).Decode(&value)
		return value.Version, err
	}})
	defer service.Close()
	for i := 0; i < 2; i++ {
		check, err := service.Check(context.Background(), "pi", false)
		if err != nil || check.Status != "available" || len(check.Versions) != 1 || check.Versions[0] != "1.5.2" {
			t.Fatalf("check = %+v, %v", check, err)
		}
	}
	if reads.Load() != 1 {
		t.Fatalf("release reads = %d", reads.Load())
	}
	if _, err := service.Check(context.Background(), "pi", true); err != nil {
		t.Fatal(err)
	}
	if reads.Load() != 2 {
		t.Fatalf("refresh reads = %d", reads.Load())
	}
}

func TestInspectUsesConfiguredLaunchAndCaches(t *testing.T) {
	launch, record := fixture(t, "claude", "2.1.323 (Claude Code)")
	service := providerinstallation.New(providerinstallation.Options{Resolve: func(id string) (providerinstallation.Launch, error) {
		if id != "configured" {
			return providerinstallation.Launch{}, fmt.Errorf("not configured")
		}
		return launch, nil
	}})
	t.Cleanup(service.Close)
	for i := 0; i < 2; i++ {
		result, err := service.Inspect(context.Background(), "configured", false)
		if err != nil {
			t.Fatal(err)
		}
		if result.Status != "installed" || result.Version != "2.1.323" || !result.CanUpdate {
			t.Fatalf("inspection = %+v", result)
		}
	}
	data, _ := os.ReadFile(record)
	if string(data) != "--version\n" {
		t.Fatalf("calls = %q", data)
	}
	if _, err := service.Inspect(context.Background(), "configured", true); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(record)
	if string(data) != "--version\n--version\n" {
		t.Fatalf("refresh calls = %q", data)
	}
}

func TestUpdateIsOwnedBoundedAndInvalidatesInspection(t *testing.T) {
	launch, record := fixture(t, "pi", "1.3.0")
	release := filepath.Join(t.TempDir(), "release")
	launch.Env = append(launch.Env, "INSTALLATION_WAIT="+release)
	service := providerinstallation.New(providerinstallation.Options{Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil }, OutputLimit: 64})
	t.Cleanup(service.Close)
	if _, err := service.Inspect(context.Background(), "pi", false); err != nil {
		t.Fatal(err)
	}
	first, err := service.Update("pi")
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.Update("pi")
	if err != nil || first.ID != second.ID {
		t.Fatalf("duplicate = %+v, %v", second, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		snap := service.Snapshot("pi")
		if snap.Truncated && len(snap.Output) == 64 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no bounded progress: %+v", snap)
		}
		time.Sleep(time.Millisecond)
	}
	if err := os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for {
		snap := service.Snapshot("pi")
		if snap.Status == "succeeded" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("did not settle: %+v", snap)
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := service.Inspect(context.Background(), "pi", false); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(record)
	if string(data) != "--version\nupdate --self\n--version\n" {
		t.Fatalf("calls = %q", data)
	}
}
