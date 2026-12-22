package providers

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPiTimeoutPeer(t *testing.T) {
	if os.Getenv("BYSPACE_PI_TIMEOUT_PEER") != "1" {
		return
	}
	encoder := json.NewEncoder(os.Stdout)
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var request map[string]any
		if json.Unmarshal(scanner.Bytes(), &request) != nil {
			continue
		}
		id, _ := request["id"].(string)
		if id == "" {
			continue
		}
		if request["type"] == "get_state" && os.Getenv("BYSPACE_PI_PEER_DELAY") == "1" {
			time.Sleep(300 * time.Millisecond)
		}
		_ = encoder.Encode(map[string]any{
			"type": "response", "id": id, "command": request["type"], "success": true,
			"data": map[string]any{"sessionId": "peer-session", "sessionFile": "", "model": map[string]any{"provider": "fixture", "id": "model"}, "isStreaming": false},
		})
	}
	os.Exit(0)
}

func TestPiRuntimeTimeoutAndExtensionOptions(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	config := map[string]any{
		"command": []any{exe, "-test.run=^TestPiTimeoutPeer$", "--"},
		"env": map[string]any{
			"BYSPACE_PI_TIMEOUT_PEER":     "1",
			"PI_CODING_AGENT_DIR":         filepath.Join(dir, "agent"),
			"PI_CODING_AGENT_SESSION_DIR": "",
		},
	}
	// Reset/omission resolves to Pi's native defaults (60s RPC, 30s extension).
	for _, options := range []map[string]any{nil, {"rpcTimeoutMs": nil, "extensionTimeoutMs": nil}} {
		resolved, err := resolvePiRuntimeOptions("pi", options)
		if err != nil {
			t.Fatal(err)
		}
		if resolved.rpcTimeout != 60*time.Second || resolved.extensionTimeout != 30*time.Second {
			t.Fatalf("defaults = %+v", resolved)
		}
	}

	t.Setenv("BYSPACE_PI_PEER_DELAY", "1")
	resolvedConfig := make(map[string]any, len(config))
	for key, value := range config {
		resolvedConfig[key] = value
	}
	envCopy := map[string]any{}
	for key, value := range config["env"].(map[string]any) {
		envCopy[key] = value
	}
	envCopy["BYSPACE_PI_PEER_DELAY"] = "1"
	resolvedConfig["env"] = envCopy
	session, err := StartProviderSession(LaunchConfig{
		Provider: "pi", ProviderConfig: resolvedConfig, Cwd: dir,
		ProviderOptions: map[string]any{"rpcTimeoutMs": 60, "extensionTimeoutMs": 60},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	started := time.Now()
	if _, err := session.GetState(context.Background()); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("rpc timeout error = %v", err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("configured rpc timeout did not bound GetState: %s", elapsed)
	}
	rewinder, ok := session.(interface {
		RewindConversation(context.Context, string) error
	})
	if !ok {
		t.Fatal("Pi session does not expose conversation rewind")
	}
	if err := rewinder.RewindConversation(context.Background(), "target-entry"); err == nil || !strings.Contains(err.Error(), "extension result timed out") {
		t.Fatalf("extension timeout error = %v", err)
	}
}

func TestOMPTimeoutPeer(t *testing.T) {
	if os.Getenv("BYSPACE_OMP_TIMEOUT_PEER") != "1" {
		return
	}
	encoder := json.NewEncoder(os.Stdout)
	if os.Getenv("BYSPACE_OMP_PEER_NO_READY") != "1" {
		_ = encoder.Encode(map[string]any{"type": "ready", "protocolVersion": 1, "supportedProtocolVersions": []any{1}})
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var request map[string]any
		if json.Unmarshal(scanner.Bytes(), &request) != nil {
			continue
		}
		id, _ := request["id"].(string)
		if id == "" {
			continue
		}
		if request["type"] == "get_state" && os.Getenv("BYSPACE_OMP_PEER_DELAY") == "1" {
			time.Sleep(300 * time.Millisecond)
		}
		_ = encoder.Encode(map[string]any{"type": "response", "id": id, "command": request["type"], "success": true, "data": map[string]any{}})
	}
	os.Exit(0)
}

func TestOMPRuntimeTimeoutOptionsAndConfiguredDeadline(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	// Defaults and reset: ready=20s, rpc=60s; configured rpcTimeoutMs overrides both.
	resolved, err := resolveOMPRuntimeOptions("omp", map[string]any{})
	if err != nil || resolved.readyTimeout != 20*time.Second || resolved.rpcTimeout != 60*time.Second {
		t.Fatalf("defaults = %+v, %v", resolved, err)
	}
	resolved, err = resolveOMPRuntimeOptions("omp", map[string]any{"rpcTimeoutMs": 90000, "sessionDir": "~/omp"})
	if err != nil || resolved.readyTimeout != 90*time.Second || resolved.rpcTimeout != 90*time.Second || resolved.sessionDir != "~/omp" {
		t.Fatalf("configured = %+v, %v", resolved, err)
	}
	resolved, err = resolveOMPRuntimeOptions("omp", map[string]any{"rpcTimeoutMs": nil})
	if err != nil || resolved.readyTimeout != 20*time.Second || resolved.rpcTimeout != 60*time.Second {
		t.Fatalf("reset = %+v, %v", resolved, err)
	}

	for _, tc := range []struct {
		name      string
		peerEnv   map[string]any
		options   map[string]any
		wantError string
	}{
		{
			"rpc deadline",
			map[string]any{"BYSPACE_OMP_PEER_DELAY": "1"},
			map[string]any{"rpcTimeoutMs": 60},
			"timed out",
		},
		{
			"ready timeout uses configured rpc timeout",
			map[string]any{"BYSPACE_OMP_PEER_NO_READY": "1"},
			map[string]any{"rpcTimeoutMs": 60},
			"timed out waiting for OMP to become ready",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]any{"BYSPACE_OMP_TIMEOUT_PEER": "1"}
			for key, value := range tc.peerEnv {
				env[key] = value
			}
			config := map[string]any{
				"command": []any{exe, "-test.run=^TestOMPTimeoutPeer$", "--"},
				"env":     env,
			}
			started := time.Now()
			session, err := StartProviderSession(LaunchConfig{
				Provider: "omp", ProviderConfig: config, Cwd: dir,
				ProviderOptions: tc.options,
			})
			if err != nil {
				if !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("start error = %v, want %q", err, tc.wantError)
				}
				if elapsed := time.Since(started); elapsed > 3*time.Second {
					t.Fatalf("configured ready timeout did not bound startup: %s", elapsed)
				}
				return
			}
			t.Cleanup(func() { _ = session.Close() })
			if _, err := session.GetState(context.Background()); err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("request error = %v, want %q", err, tc.wantError)
			}
			if elapsed := time.Since(started); elapsed > 3*time.Second {
				t.Fatalf("configured rpc timeout did not bound request: %s", elapsed)
			}
		})
	}
}
