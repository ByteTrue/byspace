package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/providerinstallation"
	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
)

// This helper accepts only the pinned OMP installation CLI, not its session flags.
func TestOMPInstallationProcess(t *testing.T) {
	if os.Getenv("BYSPACE_OMP_INSTALLATION_FIXTURE") != "1" {
		return
	}
	args := os.Args
	for len(args) > 0 && args[0] != "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		os.Exit(3)
	}
	args = args[1:]
	file, err := os.OpenFile(os.Getenv("BYSPACE_OMP_INSTALLATION_RECORD"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(3)
	}
	_ = json.NewEncoder(file).Encode(args)
	_ = file.Close()
	if len(args) < 3 || !reflect.DeepEqual(args[:2], []string{"--profile", "review-profile"}) {
		os.Exit(4)
	}
	switch {
	case reflect.DeepEqual(args[2:], []string{"--version"}):
		fmt.Print("omp/18.6.1")
	case reflect.DeepEqual(args[2:], []string{"update", "--check"}):
		fmt.Print("New version available: 18.6.2")
	case reflect.DeepEqual(args[2:], []string{"update"}):
		fmt.Print("controlled OMP update finished")
	default:
		os.Exit(4)
	}
	os.Exit(0)
}

func TestInstallationRPCRejectsUnestablishedACPUpdaters(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"opencode", "claude", "codex", "pi", "omp", "muse"} {
		for _, externalURL := range []string{"", "http://127.0.0.1:9"} {
			t.Run(id+"/"+externalURL, func(t *testing.T) {
				t.Setenv(strings.ToUpper(id)+"_COMMAND", executable)
				t.Setenv("OPENCODE_SERVER_URL", externalURL)
				record := filepath.Join(t.TempDir(), "argv.jsonl")
				t.Setenv("BYSPACE_OMP_INSTALLATION_FIXTURE", "1")
				t.Setenv("BYSPACE_OMP_INSTALLATION_RECORD", record)
				srv := newIsolatedTestServer(t, t.TempDir())
				if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providerUpdateChecks": true, "providers": map[string]any{
					id: map[string]any{"enabled": true, "extends": "acp", "command": []string{executable, "-test.run=^TestOMPInstallationProcess$", "--", "--profile", "review-profile", "acp"}},
				}}); err != nil {
					t.Fatal(err)
				}
				var reads atomic.Int32
				srv.installations.Close()
				srv.installations = providerinstallation.New(providerinstallation.Options{
					Resolve: srv.installationLaunch,
					ReadRelease: func(context.Context, providerinstallation.Launch) (string, error) {
						reads.Add(1)
						return "99.0.0", nil
					},
				})
				for _, operation := range []string{"inspect", "check", "update"} {
					result := installationRPC(t, srv, map[string]any{"type": "provider.installation." + operation + ".request", "provider": id}, nil)
					if operation == "update" {
						if result["error"] == nil {
							t.Errorf("ACP update accepted: %#v", result)
						}
						continue
					}
					field := operation
					if operation == "inspect" {
						field = "installation"
					}
					value, _ := result[field].(map[string]any)
					if result["error"] != nil || value["status"] != "unsupported" || value["canUpdate"] == true {
						t.Errorf("ACP %s = %#v", operation, result)
					}
				}
				srv.installations.Close()
				if reads.Load() != 0 {
					t.Errorf("ACP override read %d releases", reads.Load())
				}
				if data, err := os.ReadFile(record); !os.IsNotExist(err) {
					t.Fatalf("ACP override launched a native command: %s, %v", data, err)
				}
			})
		}
	}
}

func TestInstallationRPCRejectsPersistedInvalidCommandWithoutSideEffects(t *testing.T) {
	noAmbient := providerfixture.InstallSentinels(t)
	t.Cleanup(noAmbient)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"claude", "codex", "pi", "opencode", "omp", "muse", "copilot", "fixture-301-install"} {
		t.Run(id, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			defer srv.Close()
			var reads atomic.Int32
			srv.installations.Close()
			srv.installations = providerinstallation.New(providerinstallation.Options{
				Resolve: srv.installationLaunch,
				ReadRelease: func(context.Context, providerinstallation.Launch) (string, error) {
					reads.Add(1)
					return "99.0.0", nil
				},
			})
			for _, command := range []any{"", " ", []any{}, []any{executable, ""}, []any{executable, 17}, []any{executable, "\x00"}} {
				// Emulate a file persisted by an older build, bypassing config RPC validation.
				entry := map[string]any{"enabled": true, "extends": "pi", "command": command}
				if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providerUpdateChecks": true, "providers": map[string]any{id: entry}}); err != nil {
					t.Fatal(err)
				}
				before := srv.providerConfigFor(id)
				for _, operation := range []string{"inspect", "check", "update"} {
					result := installationRPC(t, srv, map[string]any{"type": "provider.installation." + operation + ".request", "provider": id}, nil)
					message, _ := result["error"].(string)
					if !strings.Contains(message, "providers."+id+".command") {
						t.Errorf("invalid %s returned %#v", operation, result)
					}
				}
				if !reflect.DeepEqual(before, srv.providerConfigFor(id)) {
					t.Fatal("invalid config was changed instead of preserved for repair")
				}
				if srv.installations.Snapshot(id) != nil {
					t.Fatal("invalid command constructed an update operation")
				}
			}
			if reads.Load() != 0 {
				t.Fatalf("invalid commands read %d releases", reads.Load())
			}
		})
	}
}

func TestInstallationRPCRejectsDamagedConfigWithoutFallingBack(t *testing.T) {
	t.Cleanup(providerfixture.InstallSentinels(t))
	dir := t.TempDir()
	srv := newFactoryTestServer(t, dir)
	srv.installations.Close()
	srv.installations = providerinstallation.New(providerinstallation.Options{
		Resolve: srv.installationLaunch,
		ReadRelease: func(context.Context, providerinstallation.Launch) (string, error) {
			t.Error("damaged config consulted a release source")
			return "", nil
		},
	})
	if err := os.WriteFile(filepath.Join(dir, home.ConfigFilename), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"inspect", "check", "update"} {
		result := installationRPC(t, srv, map[string]any{
			"type": "provider.installation." + operation + ".request", "provider": "codex",
		}, nil)
		message, _ := result["error"].(string)
		if !strings.Contains(message, "saved provider configuration") {
			t.Errorf("%s on damaged config = %#v", operation, result)
		}
	}
}

func TestOMPInstallationRPCUsesCLIPrefixWithoutSessionMode(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, suffix := range [][]string{{"--mode", "rpc-ui"}, {"--mode", "rpc"}, {"--mode=rpc-ui"}, {"--mode=rpc"}} {
		t.Run(fmt.Sprint(suffix), func(t *testing.T) {
			t.Setenv("OMP_COMMAND", executable)
			srv := newFactoryTestServer(t, t.TempDir())
			record := filepath.Join(t.TempDir(), "argv.jsonl")
			t.Setenv("BYSPACE_OMP_INSTALLATION_FIXTURE", "1")
			t.Setenv("BYSPACE_OMP_INSTALLATION_RECORD", record)
			// The real #278 preset's session suffix follows the user's wrapper/profile prefix.
			argv := append([]string{executable, "-test.run=^TestOMPInstallationProcess$", "--", "--profile", "review-profile"}, suffix...)
			if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
				"omp": map[string]any{"enabled": true, "command": argv},
			}}); err != nil {
				t.Fatal(err)
			}
			inspected := installationRPC(t, srv, map[string]any{"type": "provider.installation.inspect.request", "provider": "omp"}, nil)
			inspection, _ := inspected["installation"].(map[string]any)
			if inspected["error"] != nil || inspection["version"] != "18.6.1" || inspection["canUpdate"] != true {
				t.Fatalf("inspection = %#v", inspected)
			}
			// Permit this controlled native check even though isolated servers default offline.
			if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providerUpdateChecks": true}); err != nil {
				t.Fatal(err)
			}
			checked := installationRPC(t, srv, map[string]any{"type": "provider.installation.check.request", "provider": "omp", "refresh": true}, nil)
			check, _ := checked["check"].(map[string]any)
			if checked["error"] != nil || check["status"] != "available" {
				t.Fatalf("check = %#v", checked)
			}
			updated := installationRPC(t, srv, map[string]any{"type": "provider.installation.update.request", "provider": "omp"}, nil)
			if updated["error"] != nil {
				t.Fatalf("update = %#v", updated)
			}
			waitForCondition(t, 5*time.Second, func() bool {
				op := srv.installations.Snapshot("omp")
				return op != nil && op.Status != "running"
			}, "controlled OMP updater")
			if op := srv.installations.Snapshot("omp"); op.Status != "succeeded" {
				t.Fatalf("update = %+v", op)
			}
			data, err := os.ReadFile(record)
			want := "[\"--profile\",\"review-profile\",\"--version\"]\n" +
				"[\"--profile\",\"review-profile\",\"--version\"]\n" +
				"[\"--profile\",\"review-profile\",\"update\",\"--check\"]\n" +
				"[\"--profile\",\"review-profile\",\"update\"]\n"
			if err != nil || string(data) != want {
				t.Fatalf("actual argv = %s, error = %v; want %s", data, err, want)
			}
		})
	}
}
