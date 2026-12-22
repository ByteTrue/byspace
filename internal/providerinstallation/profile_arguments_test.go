package providerinstallation_test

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

	"github.com/ByteTrue/byspace/internal/providercommand"
	"github.com/ByteTrue/byspace/internal/providerinstallation"
)

func TestProfileInstallationProcess(t *testing.T) {
	if os.Getenv("PROFILE_INSTALLATION_FIXTURE") != "1" {
		return
	}
	args := os.Args
	for len(args) > 0 && args[0] != "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		os.Exit(90)
	}
	args = args[1:]
	data, _ := json.Marshal(args)
	if err := os.WriteFile(os.Getenv("PROFILE_INSTALLATION_RECORD"), data, 0600); err != nil {
		os.Exit(91)
	}
	var expected []string
	if json.Unmarshal([]byte(os.Getenv("PROFILE_INSTALLATION_EXPECT")), &expected) != nil || !reflect.DeepEqual(args, expected) {
		os.Exit(92)
	}
	fmt.Print("1.5.14")
	os.Exit(0)
}

func TestInstallationPreservesACPProfileArgumentValues(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(executable)
	if err != nil || !filepath.IsAbs(executable) || !info.Mode().IsRegular() {
		t.Fatalf("invalid controlled executable %q: %v", executable, err)
	}
	for _, kind := range []string{"agy", "hoplite"} {
		for _, tail := range [][]string{
			{"--profile", "acp", "acp"},
			{"--profile", "acp", "acp", "--session-label", "acp"},
			{"--profile=acp", "acp"},
			{"--profile", "acp"},
			{"--verbose", "acp"},
		} {
			t.Run(kind+"/"+strings.Join(tail, " "), func(t *testing.T) {
				cwd := t.TempDir()
				record := filepath.Join(cwd, "argv.json")
				want := []string{"--profile", "acp", "--version"}
				if tail[0] == "--profile=acp" {
					want = []string{"--profile=acp", "--version"}
				} else if tail[0] == "--verbose" {
					want = []string{"--verbose", "--version"}
				}
				expected, err := json.Marshal(want)
				if err != nil {
					t.Fatal(err)
				}
				argv := append([]string{executable, "-test.run=^TestProfileInstallationProcess$", "--"}, tail...)
				if _, err := providercommand.Parse(argv); err != nil {
					t.Fatal(err)
				}
				launch := providerinstallation.Launch{
					Kind: kind, Command: argv[0], Args: argv[1:], Cwd: cwd,
					Env: append(os.Environ(), "PROFILE_INSTALLATION_FIXTURE=1", "PROFILE_INSTALLATION_RECORD="+record, "PROFILE_INSTALLATION_EXPECT="+string(expected)),
				}
				var reads atomic.Int32
				service := providerinstallation.New(providerinstallation.Options{
					Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil },
					ReadRelease: func(context.Context, providerinstallation.Launch) (string, error) {
						reads.Add(1)
						return "1.5.14", nil
					},
				})
				t.Cleanup(service.Close)
				inspection, err := service.Inspect(t.Context(), "profile", false)
				if err != nil || inspection.Status != "installed" || inspection.Version != "1.5.14" {
					t.Fatalf("inspection = %+v, %v", inspection, err)
				}
				if reads.Load() != 0 {
					t.Fatal("inspection consulted release reader")
				}
				data, err := os.ReadFile(record)
				if err != nil || string(data) != string(expected) {
					t.Fatalf("actual argv = %s, %v; want %s", data, err, expected)
				}
			})
		}
	}
}
