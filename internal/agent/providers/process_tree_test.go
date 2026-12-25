package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/ByteTrue/byspace/internal/proc"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The leaf inherits stdout and ignores graceful signals. The launcher exits on stdin EOF,
// so closing a session must find the leaf even after its root has already exited.
func startShutdownLeaf() {
	exe, _ := os.Executable()
	child := exec.Command(exe)
	child.Env = append(os.Environ(), "BYSPACE_PROVIDER_HELPER=shutdown-leaf")
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	if err := child.Start(); err != nil {
		os.Exit(2)
	}
}

func runShutdownTreeHelper() int {
	if os.Getenv("BYSPACE_PROVIDER_HELPER") == "shutdown-leaf" {
		signal.Ignore(os.Interrupt, syscall.SIGTERM)
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return 2
		}
		if err := os.WriteFile(os.Getenv("BYSPACE_TREE_READY"), []byte(fmt.Sprintf("%d %s", os.Getpid(), listener.Addr())), 0600); err != nil {
			return 2
		}
		for {
			conn, err := listener.Accept()
			if err != nil {
				return 2
			}
			_ = conn.Close()
		}
	}
	if strings.Contains(strings.Join(os.Args, " "), "--version") {
		fmt.Println("codex-cli 0.128.0")
		return 0
	}
	if os.Getenv("BYSPACE_REVERSE_TREE") != "1" && os.Getenv("BYSPACE_FINAL_RESPONSE") != "1" {
		startShutdownLeaf()
	}
	decoder, encoder := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	for {
		var request map[string]any
		if err := decoder.Decode(&request); err != nil {
			return 0
		}
		result := map[string]any{}
		switch request["method"] {
		case "initialize":
			result["agentCapabilities"] = map[string]any{"sessionCapabilities": map[string]any{"list": map[string]any{}}}
		case "session/list":
			result["sessions"] = []any{map[string]any{"sessionId": "final-session", "title": strings.Repeat("x", 512*1024), "cwd": ""}}
		case "model/list":
			result["data"] = []any{map[string]any{"id": "final-model", "displayName": strings.Repeat("x", 512*1024)}}
		case "session/new":
			result["sessionId"] = "tree-session"
		case "thread/start":
			result["thread"] = map[string]any{"id": "tree-thread"}
		}
		if err := encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": request["id"], "result": result}); err != nil {
			return 2
		}
		if request["method"] == "session/list" || (request["method"] == "model/list" && os.Getenv("BYSPACE_FINAL_RESPONSE") == "1") {
			return 0
		}
		if request["method"] == "initialize" && os.Getenv("BYSPACE_REVERSE_TREE") == "1" {
			exe, _ := os.Executable()
			_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": 99, "method": "terminal/create", "params": map[string]any{"command": exe, "env": []any{
				map[string]any{"name": "BYSPACE_PROVIDER_HELPER", "value": "shutdown-tree"},
				map[string]any{"name": "BYSPACE_TREE_READY", "value": os.Getenv("BYSPACE_TREE_READY")},
			}}})
		}
	}
}

func awaitTreeLeaf(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		fields := strings.Fields(string(raw))
		if err == nil && len(fields) == 2 {
			pid, _ := strconv.Atoi(fields[0])
			child, findErr := os.FindProcess(pid)
			if findErr != nil {
				t.Fatal(findErr)
			}
			t.Cleanup(func() { _ = child.Kill(); _ = child.Release() })
			return fields[1]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("leaf did not become ready")
	return ""
}

func assertTreeLeafStopped(t *testing.T, addr string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
	if err == nil {
		_ = conn.Close()
		t.Fatal("owned descendant still accepts connections after session close")
	}
}

func TestSessionCloseReleasesTreeAfterLauncherExit(t *testing.T) {
	for _, provider := range []string{"codex", "acp"} {
		t.Run(provider, func(t *testing.T) {
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			ready := filepath.Join(t.TempDir(), "leaf")
			cfg := LaunchConfig{Cwd: t.TempDir(), Env: append(os.Environ(), "BYSPACE_PROVIDER_HELPER=shutdown-tree", "BYSPACE_TREE_READY="+ready)}
			var session closeAndWaitSession
			if provider == "codex" {
				cfg.Provider = "codex"
				session, err = StartCodexSession(cfg, exe)
			} else {
				cfg.Provider = "acp-test"
				session, err = StartACPSession(cfg, ProviderSpec{ID: "acp-test", Binary: exe}, exe)
			}
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = session.Close() })
			addr := awaitTreeLeaf(t, ready)
			closed := make(chan error, 1)
			go func() { closed <- session.CloseAndWait() }()
			select {
			case err := <-closed:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(12 * time.Second):
				t.Fatal("session close exceeded shutdown budget")
			}
			assertTreeLeafStopped(t, addr)
			if err := session.CloseAndWait(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestACPCloseReleasesReverseTerminalTree(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(t.TempDir(), "leaf")
	session, err := StartACPSession(LaunchConfig{Provider: "acp-test", Cwd: t.TempDir(), Env: append(os.Environ(), "BYSPACE_PROVIDER_HELPER=shutdown-tree", "BYSPACE_TREE_READY="+ready, "BYSPACE_REVERSE_TREE=1")}, ProviderSpec{ID: "acp-test", Binary: exe}, exe)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	leaf := awaitTreeLeaf(t, ready)
	if err := session.CloseAndWait(); err != nil {
		t.Fatal(err)
	}
	assertTreeLeafStopped(t, leaf)
}

func TestFinalProviderResponseSurvivesProcessExit(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg := LaunchConfig{Cwd: t.TempDir(), Env: append(os.Environ(), "BYSPACE_PROVIDER_HELPER=shutdown-tree", "BYSPACE_FINAL_RESPONSE=1")}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	t.Run("codex", func(t *testing.T) {
		s, err := probeCodexSession(ctx, exe, cfg.Cwd, cfg.Env)
		if err != nil {
			t.Fatal(err)
		}
		defer s.CloseAndWait()
		models, err := s.GetAvailableModels(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(models) != 1 || models[0].ID != "final-model" || models[0].Label != strings.Repeat("x", 512*1024) {
			t.Fatal("lost final model response")
		}
	})
	t.Run("acp", func(t *testing.T) {
		cfg.Provider = "acp-test"
		sessions, err := ListACPSessions(ctx, cfg, ProviderSpec{ID: "acp-test", Binary: exe}, exe, "", 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(sessions) != 1 || sessions[0].ProviderHandleID != "final-session" || sessions[0].Title != strings.Repeat("x", 512*1024) {
			t.Fatal("lost final session response")
		}
	})
}

func TestOpenCodeExternalServerSurvivesSessionClose(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	port, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(t.TempDir(), "leaf")
	args := []string{"-test.run=^TestProcessExitSubprocessHelper$", "--", "serve", "--port", strconv.Itoa(port)}
	cmd, err := defaultStartProcess(context.Background(), exe, args, t.TempDir(), append(os.Environ(), processExitHelperEnv+"=opencode", "BYSPACE_TREE_READY="+ready))
	if err != nil {
		t.Fatal(err)
	}
	identity := proc.CaptureProcessIdentity(cmd.Process.Pid)
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() { _ = proc.ShutdownProcessTree(cmd.Process.Pid, done, identity) })
	leaf := awaitTreeLeaf(t, ready)
	server := &OpenCodeServer{URL: fmt.Sprintf("http://127.0.0.1:%d", port)}
	pool := NewOpenCodePool(t.TempDir(), exe, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := pool.waitReady(ctx, server); err != nil {
		t.Fatal(err)
	}
	session, err := startOpenCodeSessionWithArgs(LaunchConfig{Provider: "opencode", Cwd: t.TempDir()}, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	if !pool.serverAlive(server) {
		t.Fatal("session closed user-managed server")
	}
	conn, err := net.DialTimeout("tcp", leaf, time.Second)
	if err != nil {
		t.Fatal("session closed user-managed descendant:", err)
	}
	_ = conn.Close()
}

func TestOpenCodeLastSessionClosesOwnedTree(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(t.TempDir(), "leaf")
	home := t.TempDir()
	cfg := LaunchConfig{Provider: "opencode", HomeDir: home, Cwd: t.TempDir(), Env: append(os.Environ(), processExitHelperEnv+"=opencode", "BYSPACE_TREE_READY="+ready)}
	args := []string{"-test.run=^TestProcessExitSubprocessHelper$", "--"}
	pool := sharedOpenCodePool(home, exe, args, openCodePoolEnv(cfg.Env))
	t.Cleanup(pool.Shutdown)
	first, err := startOpenCodeSessionWithArgs(cfg, exe, args)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	second, err := startOpenCodeSessionWithArgs(cfg, exe, args)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })
	leaf := awaitTreeLeaf(t, ready)
	server := pool.current
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if !pool.serverAlive(server) {
		t.Fatal("closing first session killed shared server")
	}
	conn, err := net.DialTimeout("tcp", leaf, time.Second)
	if err != nil {
		t.Fatal("closing first session killed shared descendant:", err)
	}
	_ = conn.Close()
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	assertTreeLeafStopped(t, leaf)
	if pool.serverAlive(server) {
		t.Fatal("owned server survived final session close")
	}
}
