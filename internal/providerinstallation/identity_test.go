package providerinstallation_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ByteTrue/byspace/internal/providerinstallation"
)

func TestEnvironmentReorderingKeepsOneRunningUpdate(t *testing.T) {
	base, record := fixture(t, "pi", "1.3.0")
	release := filepath.Join(t.TempDir(), "release-update")
	base.Env = append(base.Env, "INSTALLATION_WAIT="+release)
	launch := base
	var reads atomic.Int32
	service := providerinstallation.New(providerinstallation.Options{
		Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil },
		ReadRelease: func(context.Context, providerinstallation.Launch) (string, error) {
			reads.Add(1)
			return "1.4.0", nil
		},
	})
	t.Cleanup(service.Close)
	first, err := service.Update("profile")
	if err != nil {
		t.Fatal(err)
	}
	launch.Env = slices.Clone(base.Env)
	slices.Reverse(launch.Env)
	second, err := service.Update("profile")
	if err != nil || second.ID != first.ID {
		t.Fatalf("environment reorder did not retain the running update: %+v, %v", second, err)
	}
	launch.Args = append(slices.Clone(base.Args), "--different-profile")
	if _, err := service.Update("profile"); err == nil {
		t.Fatal("meaningfully changed launch joined the previous running update")
	}
	launch = base
	if err := os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitOperation(t, service, "profile", "succeeded")
	if reads.Load() != 0 {
		t.Fatalf("updates invoked release reader %d times", reads.Load())
	}
	data, err := os.ReadFile(record)
	if err != nil || string(data) != "update --self\n" {
		t.Fatalf("environment reorder spawned extra updater: %q, %v", data, err)
	}
}

func TestUpdateIdentityRetainsMeaningfulLaunchChanges(t *testing.T) {
	base, record := fixture(t, "pi", "1.3.0")
	base.Env = append(base.Env, "INSTALLATION_DUP=first", "INSTALLATION_DUP=second")
	launch := base
	var reads atomic.Int32
	service := providerinstallation.New(providerinstallation.Options{
		Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil },
		ReadRelease: func(context.Context, providerinstallation.Launch) (string, error) {
			reads.Add(1)
			return "1.4.0", nil
		},
	})
	t.Cleanup(service.Close)
	operation, err := service.Update("profile")
	if err != nil {
		t.Fatal(err)
	}
	waitOperation(t, service, "profile", "succeeded")
	for _, change := range []struct {
		name  string
		apply func(*providerinstallation.Launch)
	}{
		{"command", func(l *providerinstallation.Launch) { l.Command = filepath.Join(l.Cwd, "another-controlled-command") }},
		{"arguments", func(l *providerinstallation.Launch) { l.Args = append(l.Args, "--profile=other") }},
		{"argument-order", func(l *providerinstallation.Launch) { slices.Reverse(l.Args) }},
		{"directory", func(l *providerinstallation.Launch) { l.Cwd = t.TempDir() }},
		{"provider-kind", func(l *providerinstallation.Launch) { l.Kind = "omp" }},
		{"offline-policy", func(l *providerinstallation.Launch) { l.ChecksDisabled = true }},
		{"external-ownership", func(l *providerinstallation.Launch) { l.External = true }},
		{"environment-name", func(l *providerinstallation.Launch) { l.Env = append(l.Env, "INSTALLATION_ADDED=1") }},
		{"duplicate-environment-precedence", func(l *providerinstallation.Launch) {
			n := len(l.Env)
			l.Env[n-2], l.Env[n-1] = l.Env[n-1], l.Env[n-2]
		}},
	} {
		t.Run(change.name, func(t *testing.T) {
			launch = base
			launch.Env = slices.Clone(base.Env)
			launch.Args = slices.Clone(base.Args)
			change.apply(&launch)
			if snapshot := service.Snapshot("profile"); snapshot != nil {
				t.Fatalf("meaningfully different launch retained old update: %+v", snapshot)
			}
			launch = base
			if snapshot := service.Snapshot("profile"); snapshot == nil || snapshot.ID != operation.ID {
				t.Fatalf("original launch lost its update: %+v", snapshot)
			}
		})
	}
	if reads.Load() != 0 {
		t.Fatalf("snapshot reads invoked release reader %d times", reads.Load())
	}
	data, err := os.ReadFile(record)
	if err != nil || string(data) != "update --self\n" {
		t.Fatalf("identity checks launched extra commands: %q, %v", data, err)
	}
}

func TestEnvironmentOrderKeepsInstallationCacheAndUpdateIdentity(t *testing.T) {
	launch, record := fixture(t, "pi", "1.3.0")
	launch.Env = append(launch.Env, "INSTALLATION_PROFILE=first")
	var reads atomic.Int32
	service := providerinstallation.New(providerinstallation.Options{
		Resolve: func(string) (providerinstallation.Launch, error) { return launch, nil },
		ReadRelease: func(context.Context, providerinstallation.Launch) (string, error) {
			reads.Add(1)
			return "1.4.0", nil
		},
	})
	t.Cleanup(service.Close)
	check := func(wantReads int32, wantCalls string) {
		t.Helper()
		before := slices.Clone(launch.Env)
		result, err := service.Check(t.Context(), "profile", false)
		if err != nil || result.Status != "available" {
			t.Fatalf("check = %+v, %v", result, err)
		}
		if !reflect.DeepEqual(launch.Env, before) {
			t.Fatal("resolving installation mutated the caller's environment")
		}
		if reads.Load() != wantReads {
			t.Fatalf("release reads = %d, want %d", reads.Load(), wantReads)
		}
		data, err := os.ReadFile(record)
		if err != nil || string(data) != wantCalls {
			t.Fatalf("actual helper argv = %q, %v; want %q", data, err, wantCalls)
		}
	}
	check(1, "--version\n")
	slices.Reverse(launch.Env)
	check(1, "--version\n")
	setProfile := func(value string) {
		for i, entry := range launch.Env {
			if strings.HasPrefix(entry, "INSTALLATION_PROFILE=") {
				launch.Env[i] = "INSTALLATION_PROFILE=" + value
				return
			}
		}
		t.Fatal("controlled profile environment variable missing")
	}
	setProfile("second")
	check(2, "--version\n--version\n")

	started, err := service.Update("profile")
	if err != nil {
		t.Fatal(err)
	}
	waitOperation(t, service, "profile", "succeeded")
	slices.Reverse(launch.Env)
	if snapshot := service.Snapshot("profile"); snapshot == nil || snapshot.ID != started.ID || snapshot.Status != "succeeded" {
		t.Fatalf("reordered environment lost completed update: %+v", snapshot)
	}
	setProfile("third")
	if snapshot := service.Snapshot("profile"); snapshot != nil {
		t.Fatalf("changed environment retained previous update: %+v", snapshot)
	}
	data, err := os.ReadFile(record)
	if err != nil || string(data) != "--version\n--version\nupdate --self\n" {
		t.Fatalf("actual helper argv = %q, %v", data, err)
	}
}
