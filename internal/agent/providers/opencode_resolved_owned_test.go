package providers

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestOpenCodeResolvedPathDoesNotFallbackToAmbient(t *testing.T) {
	cfg, log := nativeDispatchConfig(t, 2)
	dir := t.TempDir()
	name := "owned-" + filepath.Base(filepath.Dir(dir)) + filepath.Ext(cfg.CommandOverride)
	path := filepath.Join(dir, name)
	source, err := os.Open(cfg.CommandOverride)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	target, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0700)
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(target, source)
	closeErr := target.Close()
	if copyErr != nil || closeErr != nil {
		t.Fatal("could not materialize owned path fixture")
	}
	info, err := os.Stat(path)
	if err != nil || !filepath.IsAbs(path) || !info.Mode().IsRegular() {
		t.Fatal("invalid owned path fixture")
	}
	command := append([]string(nil), cfg.ProviderConfig["command"].([]string)...)
	command[0] = name
	for _, arg := range command {
		if strings.TrimSpace(arg) == "" {
			t.Fatal("blank owned path fixture argument")
		}
	}
	t.Setenv("PATH", dir)
	t.Setenv("OPENCODE_COMMAND", "")
	env := map[string]any{"PATH": ""}
	for _, entry := range cfg.Env {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			env[key] = value
		}
	}
	cfg.Env, cfg.CommandOverride = nil, ""
	cfg.ProviderConfig = map[string]any{"command": command, "env": env}
	t.Cleanup(ShutdownOpenCodePool)
	if session, err := StartProviderSession(cfg); err == nil {
		session.Close()
		t.Fatal("removed scoped PATH fell back to the ambient owned executable")
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatal("ambient owned executable was launched")
	}
}

// Creation, discovery and history must use the same resolved process identity.
// This peer rejects altered prefix bytes and re-inherited removed values before
// it opens any listener, and records only argv (never environment or credentials).
func TestOpenCodeResolvedOwnedIdentityAcrossClients(t *testing.T) {
	for _, version := range []int{1, 2} {
		t.Run(map[int]string{1: "v1", 2: "v2"}[version], func(t *testing.T) {
			cfg, log := nativeDispatchConfig(t, version)
			t.Setenv("OPENCODE_COMMAND", "")
			t.Setenv("OPENCODE_SERVER_URL", "")
			t.Setenv("BYSPACE_TEST_NATIVE_REQUIRED", "ambient")
			t.Setenv("BYSPACE_TEST_NATIVE_REMOVED", "ambient")
			env := map[string]any{}
			for _, entry := range cfg.Env {
				key, value, ok := strings.Cut(entry, "=")
				if ok {
					env[key] = value
				}
			}
			prefix := []string{"  exact prefix  ", `quote"and\slash`}
			raw, err := json.Marshal(prefix)
			if err != nil {
				t.Fatal(err)
			}
			env["BYSPACE_TEST_NATIVE_PREFIX"] = string(raw)
			env["BYSPACE_TEST_NATIVE_EXPECT_SCOPED"] = "1"
			env["BYSPACE_TEST_NATIVE_REQUIRED"] = "resolved"
			command := append([]string(nil), cfg.ProviderConfig["command"].([]string)...)
			command = append(command, prefix...)
			// Every executable and argument is verified before constructing the provider config.
			info, err := os.Stat(command[0])
			if err != nil || !filepath.IsAbs(command[0]) || !info.Mode().IsRegular() {
				t.Fatal("invalid native executable")
			}
			for _, arg := range command {
				if strings.TrimSpace(arg) == "" {
					t.Fatal("blank native argument")
				}
			}
			cfg.Provider = "scoped-native"
			cfg.CommandOverride = ""
			cfg.Env = nil
			cfg.ProviderConfig = map[string]any{"extends": "opencode", "command": command, "env": env, "unsetEnv": []any{"BYSPACE_TEST_NATIVE_REMOVED"}}
			t.Cleanup(ShutdownOpenCodePool)
			session, err := StartProviderSession(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			_, executable, argv, err := ResolveProviderLaunch(cfg)
			if err != nil {
				t.Fatal(err)
			}
			resolved := ProviderEnvironment(os.Environ(), cfg.ProviderConfig)
			catalog := ProbeOpenCodeCatalog(t.Context(), cfg.HomeDir, executable, argv[1:], cfg.Cwd, resolved)
			if catalog.Error != "" || len(catalog.Models) != 1 || catalog.Models[0].ID != "fixture/native" {
				t.Fatalf("native discovery failed: %s", catalog.Error)
			}
			listed, err := ListOpenCodeSessions(t.Context(), cfg, executable, cfg.Cwd, 10, argv[1:]...)
			if err != nil || len(listed) != 1 || listed[0].ProviderHandleID != "session-1" {
				t.Fatalf("native history failed: %v", err)
			}
			calls := readNativeLaunches(t, log)
			if len(calls) != 2 || !reflect.DeepEqual(calls[0], append(append([]string(nil), prefix...), "--version")) {
				t.Fatalf("unexpected process identity/launch count: %v", calls)
			}
			want := append(append([]string(nil), prefix...), "serve")
			if !reflect.DeepEqual(calls[1][:len(want)], want) {
				t.Fatal("serve prefix was altered")
			}
		})
	}
}
