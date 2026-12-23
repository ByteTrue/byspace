package providers

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func nativeDispatchConfig(t *testing.T, version int) (LaunchConfig, string) {
	t.Helper()
	pool, _ := nativeOpenCodeFixture(t, version)
	log := filepath.Join(t.TempDir(), "launches.jsonl")
	pool.env["BYSPACE_TEST_NATIVE_LOG"] = log
	env := []string{"OPENCODE_SERVER_URL="}
	for key, value := range pool.env {
		env = append(env, key+"="+value)
	}
	command := append([]string{pool.command}, pool.args...)
	return LaunchConfig{Provider: "opencode", CommandOverride: pool.command, ProviderConfig: map[string]any{"command": command}, Env: env, Cwd: t.TempDir(), HomeDir: filepath.Dir(pool.homeDir)}, log
}

func readNativeLaunches(t *testing.T, path string) [][]string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var calls [][]string
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var args []string
		if err := json.Unmarshal(scanner.Bytes(), &args); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, args)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return calls
}

func TestOpenCodeNativeFailureDoesNotSwitchProtocol(t *testing.T) {
	for _, scenario := range []string{"unsupported", "old", "exit", "exit-on-info"} {
		t.Run(scenario, func(t *testing.T) {
			cfg, log := nativeDispatchConfig(t, 2)
			if strings.HasPrefix(scenario, "exit") {
				cfg.Env = append(cfg.Env, "BYSPACE_TEST_NATIVE_RESPONSE="+scenario)
			} else {
				cfg.Env = append(cfg.Env, "BYSPACE_TEST_NATIVE_VERSION_BEHAVIOR="+scenario)
			}
			t.Cleanup(ShutdownOpenCodePool)
			session, err := StartProviderSession(cfg)
			if err == nil {
				if session != nil {
					_ = session.Close()
				}
				t.Fatal("rejected native launch was accepted")
			}
			if strings.Contains(err.Error(), "private-") {
				t.Fatal("native error disclosed provider diagnostics")
			}
			calls := readNativeLaunches(t, log)
			expected := [][]string{{"--version"}}
			if strings.HasPrefix(scenario, "exit") {
				expected = append(expected, []string{"serve", "--hostname", "127.0.0.1", "--port", "0"})
			}
			if !reflect.DeepEqual(calls, expected) {
				t.Fatalf("native failure switched or repeated launches: %v", calls)
			}
		})
	}
}

func TestOpenCodeLegacyVersionProbeStaysHTTP(t *testing.T) {
	cfg, log := nativeDispatchConfig(t, 1)
	cfg.Env = append(cfg.Env, "BYSPACE_TEST_NATIVE_VERSION_BEHAVIOR=legacy")
	t.Cleanup(ShutdownOpenCodePool)
	session, err := StartProviderSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if _, ok := session.(*OpenCodeSession); !ok {
		t.Fatal("legacy HTTP wrapper was converted to ACP")
	}
	calls := readNativeLaunches(t, log)
	if len(calls) != 2 || !reflect.DeepEqual(calls[0], []string{"--version"}) || len(calls[1]) != 3 || calls[1][0] != "serve" || calls[1][1] != "--port" {
		t.Fatalf("unexpected legacy launches: %v", calls)
	}
}

func TestOpenCodeExecutableSuffixDoesNotSelectACP(t *testing.T) {
	cfg, log := nativeDispatchConfig(t, 2)
	source, err := os.Open(cfg.CommandOverride)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	path := filepath.Join(t.TempDir(), "native.acp")
	target, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0700)
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(target, source)
	closeErr := target.Close()
	if copyErr != nil || closeErr != nil {
		t.Fatal("could not materialize controlled executable")
	}
	info, err := os.Stat(path)
	if err != nil || !filepath.IsAbs(path) || !info.Mode().IsRegular() {
		t.Fatal("copied fixture is not an absolute regular executable")
	}
	cfg.CommandOverride = path
	cfg.ProviderConfig["command"].([]string)[0] = path
	t.Cleanup(ShutdownOpenCodePool)
	session, err := StartProviderSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	calls := readNativeLaunches(t, log)
	if len(calls) != 2 || calls[1][0] != "serve" {
		t.Fatal("a filename suffix selected a different protocol")
	}
}

func runOpenCodeExplicitACPFixture() int {
	if len(os.Args) < 3 || !reflect.DeepEqual(os.Args[1:], []string{"-test.run=^TestOpenCodeExplicitACPFixture$", "--", "acp"}) {
		return 40
	}
	return runACPConformanceHelper()
}

func TestOpenCodeExplicitACPStillSupported(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(map[bool]string{false: "configured", true: "legacy-exact-override"}[legacy], func(t *testing.T) {
			pool, ctx := nativeOpenCodeFixture(t, 1)
			args := []string{"-test.run=^TestOpenCodeExplicitACPFixture$", "--"}
			for _, arg := range args {
				if strings.TrimSpace(arg) == "" {
					t.Fatal("blank ACP fixture argv")
				}
			}
			cfg := LaunchConfig{Provider: "opencode", CommandOverride: pool.command, Cwd: t.TempDir(), Env: []string{"BYSPACE_TEST_STRICT_ACP=1", "OPENCODE_SERVER_URL="}}
			var session ManagedSession
			var err error
			if legacy {
				session, err = startOpenCodeSessionWithArgs(cfg, pool.command+" acp", args)
			} else {
				cfg.ProviderConfig = map[string]any{"extends": "acp", "command": append(append([]string{pool.command}, args...), "acp")}
				session, err = StartProviderSession(cfg)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			if _, ok := session.(*ACPSession); !ok {
				t.Fatal("explicit ACP selection was not preserved")
			}
			if err := session.Prompt(ctx, "controlled ACP turn", []sdk.ImageContent{}); err != nil {
				t.Fatal(err)
			}
			if err := session.WaitForFinish(ctx); err != nil {
				t.Fatal(err)
			}
			if session.LastAssistantText() != "fake ACP response" {
				t.Fatal("explicit ACP peer did not produce its native result")
			}
		})
	}
}
