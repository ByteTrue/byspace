package jsonl

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestOwnedJSONLHelper(t *testing.T) {
	mode := os.Getenv("BYSPACE_JSONL_TREE_HELPER")
	if mode == "" {
		return
	}
	if mode == "leaf" {
		signal.Ignore(os.Interrupt, syscall.SIGTERM)
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			os.Exit(2)
		}
		if err := os.WriteFile(os.Getenv("BYSPACE_TREE_READY"), []byte(fmt.Sprintf("%d %s", os.Getpid(), listener.Addr())), 0600); err != nil {
			os.Exit(2)
		}
		for {
			conn, err := listener.Accept()
			if err != nil {
				os.Exit(2)
			}
			_ = conn.Close()
		}
	}
	if mode == "tree" {
		exe, _ := os.Executable()
		child := exec.Command(exe, "-test.run=^TestOwnedJSONLHelper$")
		child.Env = append(os.Environ(), "BYSPACE_JSONL_TREE_HELPER=leaf")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
	}
	if mode == "stderr-secret" {
		fmt.Fprintln(os.Stderr, "private login token fixture-secret C:/private/account.json")
		os.Exit(1)
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var request map[string]any
		_ = json.Unmarshal(scanner.Bytes(), &request)
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "response", "id": request["id"], "success": true})
	}
	if mode == "tail" {
		for i := 0; i < 4096; i++ {
			fmt.Printf("{\"type\":\"tail\",\"index\":%d}\n", i)
		}
		fmt.Fprintln(os.Stderr, "final diagnostic")
	}
	os.Exit(0)
}

func TestCloseJSONLReleasesDescendantsAfterRootEOF(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(t.TempDir(), "leaf")
	p, err := Start(LaunchConfig{Command: exe, Args: []string{"-test.run=^TestOwnedJSONLHelper$"}, Env: append(os.Environ(), "BYSPACE_JSONL_TREE_HELPER=tree", "BYSPACE_TREE_READY="+ready)})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	addr := ""
	for time.Now().Before(deadline) {
		raw, _ := os.ReadFile(ready)
		fields := strings.Fields(string(raw))
		if len(fields) == 2 {
			pid, _ := strconv.Atoi(fields[0])
			child, findErr := os.FindProcess(pid)
			if findErr != nil {
				t.Fatal(findErr)
			}
			t.Cleanup(func() { _ = child.Kill(); _ = child.Release() })
			addr = fields[1]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if addr == "" {
		t.Fatal("leaf not ready")
	}
	closed := make(chan error, 1)
	go func() { closed <- p.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(12 * time.Second):
		t.Fatal("JSONL close exceeded tree shutdown budget")
	}
	conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
	if err == nil {
		_ = conn.Close()
		t.Fatal("JSONL descendant survived Close")
	}
}

func TestCloseJSONLBoundsBlockedOutputDelivery(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p, err := Start(LaunchConfig{Command: exe, Args: []string{"-test.run=^TestOwnedJSONLHelper$"}, Env: append(os.Environ(), "BYSPACE_JSONL_TREE_HELPER=tail")})
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	p.OnEvent(func(event map[string]any) {
		if event["type"] == "tail" {
			once.Do(func() { close(entered); <-release })
		}
	})
	closed := make(chan error, 1)
	go func() { closed <- p.Close() }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("tail delivery never started")
	}
	select {
	case err := <-closed:
		close(release)
		if err == nil || !strings.Contains(err.Error(), "output did not close") {
			t.Fatalf("close error = %v", err)
		}
	case <-time.After(10 * time.Second):
		close(release)
		t.Fatal("close blocked on output callback")
	}
	select {
	case <-p.done:
	case <-time.After(3 * time.Second):
		t.Fatal("reader did not finish after callback release")
	}
}

func TestCloseJSONLPreservesFinalOutput(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p, err := Start(LaunchConfig{Command: exe, Args: []string{"-test.run=^TestOwnedJSONLHelper$"}, Env: append(os.Environ(), "BYSPACE_JSONL_TREE_HELPER=tail")})
	if err != nil {
		t.Fatal(err)
	}
	indexes := make(chan int, 4096)
	p.OnEvent(func(event map[string]any) {
		if event["type"] == "tail" {
			indexes <- int(event["index"].(float64))
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := p.Request(ctx, map[string]any{"type": "ready"}); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if len(indexes) != 4096 {
		t.Fatalf("tail frames = %d, want 4096", len(indexes))
	}
	for i := 0; i < 4096; i++ {
		if got := <-indexes; got != i {
			t.Fatalf("frame %d = %d", i, got)
		}
	}
	if !strings.Contains(p.stderrBuf.String(), "final diagnostic") {
		t.Fatal("lost final stderr")
	}
}

func TestProcessExitErrorDoesNotExposeStderrSecrets(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p, err := Start(LaunchConfig{Command: exe, Args: []string{"-test.run=^TestOwnedJSONLHelper$"}, Env: append(os.Environ(), "BYSPACE_JSONL_TREE_HELPER=stderr-secret")})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	select {
	case <-p.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("subprocess did not exit")
	}
	err = p.Err()
	if err == nil || !strings.Contains(err.Error(), "process exited") {
		t.Fatalf("exit error = %v", err)
	}
	for _, secret := range []string{"fixture-secret", "C:/private/account.json", "private login token"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("exit error leaked %q: %v", secret, err)
		}
	}
}
