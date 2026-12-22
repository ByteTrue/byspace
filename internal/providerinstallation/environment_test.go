package providerinstallation_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/providerinstallation"
)

func TestClaudeChannelUsesEffectiveLastEnvironmentDirectory(t *testing.T) {
	inherited, configured := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(inherited, "settings.json"), []byte(`{"autoUpdatesChannel":"rc"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configured, "settings.json"), []byte(`{"autoUpdatesChannel":"stable"}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", inherited)
	launch, _ := fixture(t, "claude", "2.1.323 (Claude Code)")
	key := "CLAUDE_CONFIG_DIR"
	if runtime.GOOS == "windows" {
		key = "claude_config_dir"
	}
	launch.Env = append(launch.Env, key+"="+configured)
	if runtime.GOOS != "windows" {
		// Distinct-case names are not overrides on POSIX.
		launch.Env = append(launch.Env, "claude_config_dir="+inherited)
	}
	var channels []string
	service := providerinstallation.New(providerinstallation.Options{
		Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil },
		ReadRelease: func(_ context.Context, actual providerinstallation.Launch) (string, error) {
			channels = append(channels, actual.ReleaseChannel)
			return "2.1.323", nil
		},
	})
	t.Cleanup(service.Close)
	for i := 0; i < 2; i++ {
		check, err := service.Check(t.Context(), "claude", false)
		if err != nil || check.Status != "current" {
			t.Fatalf("check = %+v, %v", check, err)
		}
	}
	if !slices.Equal(channels, []string{"stable"}) {
		t.Fatalf("effective configured channel/cache = %v, want stable once", channels)
	}
	for i := len(launch.Env) - 1; i >= 0; i-- {
		if strings.HasPrefix(launch.Env[i], key+"=") {
			launch.Env[i] = key + "=" + inherited
			break
		}
	}
	if _, err := service.Check(t.Context(), "claude", false); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(channels, []string{"stable", "rc"}) {
		t.Fatalf("changed effective environment reused cached release: %v", channels)
	}
}

func TestHopliteLastEnvironmentOverrideDisablesReleaseRead(t *testing.T) {
	t.Setenv("HOPLITE_NO_UPDATE_CHECK", "0")
	launch, record := fixture(t, "hoplite", "1.4.0")
	key := "HOPLITE_NO_UPDATE_CHECK"
	if runtime.GOOS == "windows" {
		key = "hoplite_no_update_check"
	}
	launch.Env = append(launch.Env, key+"=1")
	reads := 0
	service := providerinstallation.New(providerinstallation.Options{
		Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil },
		ReadRelease: func(context.Context, providerinstallation.Launch) (string, error) {
			reads++
			return "1.4.1", nil
		},
	})
	t.Cleanup(service.Close)
	check, err := service.Check(t.Context(), "hoplite", false)
	if err != nil || check.Status != "unknown" || check.Message != "HOPLITE_NO_UPDATE_CHECK turns update checks off" || reads != 0 {
		t.Fatalf("effective check policy = %+v, %v; release reads %d", check, err, reads)
	}
	data, err := os.ReadFile(record)
	if err != nil || string(data) != "--version\n" {
		t.Fatalf("effective policy argv = %q, %v", data, err)
	}
}
