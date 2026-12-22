package msp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func runBlockedMSPHelper() {
	decoder, encoder := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	seen := []string{}
	for {
		var request struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := decoder.Decode(&request); err != nil {
			if err == io.EOF {
				return
			}
			panic(err)
		}
		if request.Method == "initialized" {
			if err := encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "fixture/blocked", "params": map[string]any{}}); err != nil {
				panic(err)
			}
			release := os.Getenv("BYSPACE_MSP_RELEASE_FILE")
			for {
				if release != "" {
					if _, err := os.Stat(release); err == nil {
						break
					}
				}
				time.Sleep(5 * time.Millisecond)
			}
			continue
		}
		if request.Method == "" {
			seen = append(seen, fmt.Sprintf("reply:%v", request.ID))
			continue
		}
		result := map[string]any{"method": request.Method}
		if request.Method == "initialize" {
			result["schema"] = map[string]any{"fingerprint": "blocked-input"}
		} else {
			if request.Method != "fixture/seen" {
				seen = append(seen, fmt.Sprint(request.Params["commandId"]))
			}
			result["seen"] = seen
		}
		if err := encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result}); err != nil {
			panic(err)
		}
	}
}

type observedMSPStdin struct {
	io.WriteCloser
	started chan struct{}
	once    sync.Once
	writes  atomic.Int32
}

func (w *observedMSPStdin) Write(data []byte) (int, error) {
	w.writes.Add(1)
	if len(data) > 1024*1024 {
		w.once.Do(func() { close(w.started) })
	}
	return w.WriteCloser.Write(data)
}
func (w *observedMSPStdin) SetWriteDeadline(deadline time.Time) error {
	return w.WriteCloser.(interface{ SetWriteDeadline(time.Time) error }).SetWriteDeadline(deadline)
}

func blockedMSPConnection(t *testing.T, release string) (*Connection, <-chan struct{}) {
	t.Helper()
	c, err := Start(LaunchOptions{Command: os.Args[0], Args: []string{"-test.run", "^$"}, Cwd: t.TempDir(), Env: append(os.Environ(), "BYSPACE_MSP_BLOCK_STDIN=1", "BYSPACE_MSP_RELEASE_FILE="+release)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// This owned handle is also the escape hatch for the intentionally failing old implementation.
		_ = c.cmd.Process.Kill()
		_ = c.Close()
	})
	ready := make(chan struct{})
	c.OnNotification(func(method string, _ any) {
		if method == "fixture/blocked" {
			close(ready)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := c.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("helper did not stop reading stdin")
	}
	started := make(chan struct{})
	c.stdin = &observedMSPStdin{WriteCloser: c.stdin, started: started}
	return c, started
}

func permissionMSPCommand(id string) map[string]any {
	return map[string]any{"commandId": id, "sessionId": "fixture", "approvalId": "a", "choiceId": "allow", "requirementId": map[string]any{"approvalId": "a", "sourceIndex": 0}}
}

func largeMSPCommand() map[string]any {
	return map[string]any{"commandId": "018f0000-0000-7000-8000-000000000001", "sessionId": "fixture", "input": []any{map[string]any{"type": "text", "text": strings.Repeat("x", 8*1024*1024)}}}
}

func waitMSPResult(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("request remained blocked after its context ended")
		return nil
	}
}

func assertMSPDrained(t *testing.T, c *Connection) {
	t.Helper()
	c.mu.Lock()
	pending := len(c.pending)
	c.mu.Unlock()
	if pending != 0 {
		t.Fatalf("retained %d pending requests", pending)
	}
	done := make(chan error, 1)
	go func() { done <- c.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("owned Close failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close could not terminate owned blocked peer")
	}
	select {
	case <-c.done:
	default:
		t.Fatal("Close returned before owned process exited")
	}
	stack := make([]byte, 1024*1024)
	n := runtime.Stack(stack, true)
	if len(c.writeGate) != 0 {
		t.Fatal("writer retained the gate after Close")
	}
	if strings.Contains(string(stack[:n]), "msp.(*Connection).write") {
		t.Fatal("writer or cancellation callback survived Close")
	}
}

func TestConnectionQueuedPermissionDeadlineDoesNotWaitForBlockedWriter(t *testing.T) {
	c, started := blockedMSPConnection(t, "")
	fillCtx, stopFill := context.WithCancel(t.Context())
	defer stopFill()
	filler := make(chan error, 1)
	go func() { _, err := c.Request(fillCtx, "turn/start", largeMSPCommand()); filler <- err }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("large frame never entered pipe write")
	}
	permissionCtx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	permission := make(chan error, 1)
	go func() {
		_, err := c.Request(permissionCtx, "approval/decide", permissionMSPCommand("018f0000-0000-7000-8000-000000000002"))
		permission <- err
	}()
	if err := waitMSPResult(t, permission); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("queued permission result=%v", err)
	}
	select {
	case err := <-filler:
		t.Fatalf("filler was not blocked: %v", err)
	default:
	}
	stopFill()
	if err := waitMSPResult(t, filler); !errors.Is(err, context.Canceled) {
		t.Fatalf("blocked filler result=%v", err)
	}
	assertMSPDrained(t, c)
}

func TestConnectionBlockedWriteHonorsCancellation(t *testing.T) {
	c, started := blockedMSPConnection(t, "")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := c.Request(ctx, "turn/start", largeMSPCommand()); result <- err }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("large frame never entered pipe write")
	}
	cancel()
	if err := waitMSPResult(t, result); !errors.Is(err, context.Canceled) {
		t.Fatalf("blocked write result=%v", err)
	}
	if _, err := c.Request(t.Context(), "approval/decide", nil); err == nil {
		t.Fatal("request followed a partial frame")
	}
	if err := c.Notify("initialized", nil); err == nil {
		t.Fatal("notification followed a partial frame")
	}
	if writes := c.stdin.(*observedMSPStdin).writes.Load(); writes != 1 {
		t.Fatalf("partial frame followed by %d writes", writes)
	}
	assertMSPDrained(t, c)
}

func TestConnectionCanceledQueuedWriterPreservesFrameOrder(t *testing.T) {
	release := filepath.Join(t.TempDir(), "release")
	c, started := blockedMSPConnection(t, release)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	filler := make(chan error, 1)
	go func() { _, err := c.Request(ctx, "turn/start", largeMSPCommand()); filler <- err }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("filler never started")
	}
	expired, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stop()
	if _, err := c.Request(expired, "approval/decide", permissionMSPCommand("018f0000-0000-7000-8000-000000000002")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("queued cancellation=%v", err)
	}
	next := make(chan error, 1)
	go func() {
		_, err := c.Request(ctx, "approval/decide", permissionMSPCommand("018f0000-0000-7000-8000-000000000003"))
		next <- err
	}()
	if err := os.WriteFile(release, []byte("resume"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := waitMSPResult(t, filler); err != nil {
		t.Fatal(err)
	}
	if err := waitMSPResult(t, next); err != nil {
		t.Fatal(err)
	}
	raw, err := c.Request(ctx, "fixture/seen", nil)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Seen []string `json:"seen"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(result.Seen, []string{"018f0000-0000-7000-8000-000000000001", "018f0000-0000-7000-8000-000000000003"}) {
		t.Fatalf("wire order=%v", result.Seen)
	}
	assertMSPDrained(t, c)
}

func TestConnectionCloseInterruptsActivePipeWrite(t *testing.T) {
	c, started := blockedMSPConnection(t, "")
	result := make(chan error, 1)
	go func() { _, err := c.Request(t.Context(), "turn/start", largeMSPCommand()); result <- err }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("large frame never started")
	}
	closed := make(chan error, 1)
	go func() { closed <- c.Close() }()
	if err := waitMSPResult(t, result); err == nil {
		t.Fatal("Close reported blocked write as success")
	}
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close left a blocked writer")
	}
	assertMSPDrained(t, c)
}

func TestConnectionBlockedWriteHonorsDeadline(t *testing.T) {
	c, started := blockedMSPConnection(t, "")
	params := largeMSPCommand()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := c.Request(ctx, "turn/start", params); result <- err }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("deadline test never reached pipe write")
	}
	if err := waitMSPResult(t, result); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("write deadline result=%v", err)
	}
	assertMSPDrained(t, c)
}

func TestConnectionServerReplyCannotOvertakeBlockedFrame(t *testing.T) {
	release := filepath.Join(t.TempDir(), "release")
	c, started := blockedMSPConnection(t, release)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	filler := make(chan error, 1)
	go func() { _, err := c.Request(ctx, "turn/start", largeMSPCommand()); filler <- err }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("filler never reached pipe")
	}
	reply := make(chan error, 1)
	queued := make(chan struct{})
	go func() {
		close(queued)
		reply <- c.write(ctx, map[string]any{"jsonrpc": "2.0", "id": "server-1", "result": map[string]any{"accepted": true}})
	}()
	<-queued
	if err := os.WriteFile(release, []byte("resume"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := waitMSPResult(t, filler); err != nil {
		t.Fatal(err)
	}
	if err := waitMSPResult(t, reply); err != nil {
		t.Fatal(err)
	}
	raw, err := c.Request(ctx, "fixture/seen", nil)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Seen []string `json:"seen"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(result.Seen, []string{"018f0000-0000-7000-8000-000000000001", "reply:server-1"}) {
		t.Fatalf("server reply overtook request: %v", result.Seen)
	}
	assertMSPDrained(t, c)
}
