package providerinstallation_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ByteTrue/byspace/internal/providercommand"
	"github.com/ByteTrue/byspace/internal/providerinstallation"
)

func TestFailedVersionProcess(t *testing.T) {
	if os.Getenv("FAILED_VERSION_FIXTURE") != "1" {
		return
	}
	args := os.Args
	for len(args) > 0 && args[0] != "--" {
		args = args[1:]
	}
	if len(args) != 2 || args[1] != "--version" {
		os.Exit(90)
	}
	if err := os.WriteFile(os.Getenv("FAILED_VERSION_RECORD"), []byte("--version\n"), 0600); err != nil {
		os.Exit(91)
	}
	fmt.Fprint(os.Stderr, "\x1b[31mprivate-provider-output\x1b[0m")
	os.Exit(7)
}

func TestCheckRetainsInspectionFailureAndSeparatesMissingCLI(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, missing := range []bool{false, true} {
		t.Run(fmt.Sprint("missing=", missing), func(t *testing.T) {
			cwd := t.TempDir()
			record := filepath.Join(cwd, "argv.txt")
			argv := []string{executable, "-test.run=^TestFailedVersionProcess$", "--"}
			if missing {
				argv[0] = filepath.Join(cwd, "missing-controlled-provider")
			}
			if _, err := providercommand.Parse(argv); err != nil {
				t.Fatal(err)
			}
			launch := providerinstallation.Launch{Kind: "pi", Command: argv[0], Args: argv[1:], Cwd: cwd,
				Env: append(os.Environ(), "FAILED_VERSION_FIXTURE=1", "FAILED_VERSION_RECORD="+record)}
			var reads atomic.Int32
			service := providerinstallation.New(providerinstallation.Options{
				Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil },
				ReadRelease: func(context.Context, providerinstallation.Launch) (string, error) {
					reads.Add(1)
					return "99.0.0", nil
				},
			})
			t.Cleanup(service.Close)
			inspection, err := service.Inspect(t.Context(), "profile", false)
			if err != nil {
				t.Fatal(err)
			}
			check, err := service.Check(t.Context(), "profile", false)
			if err != nil {
				t.Fatal(err)
			}
			if missing {
				if inspection.Status != "not_installed" || check.Status != "unknown" || check.Message != "not_installed" {
					t.Fatalf("missing CLI conflated with failed probe: %+v, %+v", inspection, check)
				}
				if _, err := os.Stat(record); !os.IsNotExist(err) {
					t.Fatalf("missing CLI invoked a helper: %v", err)
				}
			} else {
				if inspection.Status != "error" || check.Status != "error" || check.Message != inspection.Message || !strings.Contains(check.Message, "7") || !strings.Contains(check.Message, "configured command") {
					t.Errorf("failed inspection lost its actionable status/message: %+v, %+v", inspection, check)
				}
				if strings.Contains(check.Message, "private-provider-output") || strings.Contains(check.Message, "\x1b") {
					t.Errorf("probe output leaked through error: %q", check.Message)
				}
				data, err := os.ReadFile(record)
				if err != nil || string(data) != "--version\n" {
					t.Fatalf("version argv = %q, %v", data, err)
				}
			}
			if reads.Load() != 0 {
				t.Fatalf("unsuccessful inspection consulted release reader %d times", reads.Load())
			}
		})
	}
}
