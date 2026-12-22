package providers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func nativeJobReply(t *testing.T, c *codexTurnScript, method string, result map[string]any) map[string]any {
	t.Helper()
	select {
	case request := <-c.wire:
		if request["method"] != method {
			t.Fatalf("expected %s, got %v", method, request)
		}
		if err := c.replies.Encode(map[string]any{"id": request["id"], "result": result}); err != nil {
			t.Fatal(err)
		}
		params, _ := request["params"].(map[string]any)
		return params
	case <-c.ctx.Done():
		t.Fatal(c.ctx.Err())
		return nil
	}
}

func nativeJobCodexInventory(t *testing.T, c *codexTurnScript, rows []any) {
	t.Helper()
	nativeJobReply(t, c, "thread/read", map[string]any{"thread": map[string]any{"id": "root", "turns": []any{}}})
	nativeJobReply(t, c, "thread/backgroundTerminals/list", map[string]any{"data": rows, "nextCursor": nil})
}

func TestNativeJobsCodexStopAcknowledgementAndRefresh(t *testing.T) {
	for _, tc := range []struct {
		name      string
		ack       map[string]any
		remains   bool
		wantError bool
	}{
		{"confirmed", map[string]any{"terminated": true}, false, false},
		{"denied", map[string]any{"terminated": false}, false, true},
		{"missing acknowledgement", map[string]any{}, false, true},
		{"still running", map[string]any{"terminated": true}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCodexTurnScript(t)
			done := make(chan error, 1)
			go func() { _, err := c.ManageBackgroundTerminal(c.ctx, `["root","p"]`); done <- err }()
			row := []any{map[string]any{"processId": "p", "command": "controlled-job"}}
			nativeJobCodexInventory(t, c, row)
			params := nativeJobReply(t, c, "thread/backgroundTerminals/terminate", tc.ack)
			if params["threadId"] != "root" || params["processId"] != "p" || len(params) != 2 {
				t.Fatal(params)
			}
			if tc.ack["terminated"] == true {
				final := []any{}
				if tc.remains {
					final = row
				}
				nativeJobCodexInventory(t, c, final)
			}
			select {
			case err := <-done:
				if (err != nil) != tc.wantError {
					t.Fatalf("stop = %v", err)
				}
			case <-c.ctx.Done():
				t.Fatal(c.ctx.Err())
			}
		})
	}
}

func TestNativeJobsCodexForegroundAndFailedInventory(t *testing.T) {
	for _, tc := range []struct {
		name      string
		page      map[string]any
		wantError bool
	}{
		{"foreground", map[string]any{"data": []any{map[string]any{"itemId": "active-command", "processId": "p", "command": "controlled"}}, "nextCursor": nil}, false},
		{"malformed", map[string]any{"data": []any{map[string]any{"processId": "p", "command": "controlled"}}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCodexTurnScript(t)
			done := make(chan error, 1)
			go func() {
				tasks, err := c.ManageBackgroundTerminal(c.ctx, "")
				if err == nil && len(tasks) != 0 {
					err = fmt.Errorf("foreground leaked: %+v", tasks)
				}
				done <- err
			}()
			nativeJobReply(t, c, "thread/read", map[string]any{"thread": map[string]any{"id": "root", "turns": []any{map[string]any{"status": "inProgress", "items": []any{map[string]any{"id": "active-command", "type": "commandExecution", "processId": "p"}}}}}})
			nativeJobReply(t, c, "thread/backgroundTerminals/list", tc.page)
			select {
			case err := <-done:
				if (err != nil) != tc.wantError {
					t.Fatalf("list = %v", err)
				}
			case <-c.ctx.Done():
				t.Fatal(c.ctx.Err())
			}
		})
	}
}

func TestNativeJobsCodexLoadedTerminalVetoesCollection(t *testing.T) {
	c := newCodexTurnScript(t)
	c.status = "idle"
	done := make(chan error, 1)
	go func() {
		ok, err := c.CanStopRuntime(c.ctx)
		if ok {
			err = fmt.Errorf("collected native terminal")
		}
		done <- err
	}()
	nativeJobReply(t, c, "thread/read", map[string]any{"thread": map[string]any{"id": "root", "turns": []any{}}})
	nativeJobReply(t, c, "thread/loaded/list", map[string]any{"data": []any{"child"}})
	// Iteration may visit either loaded thread first; the owned child has live work.
	for i := 0; i < 2; i++ {
		select {
		case request := <-c.wire:
			if request["method"] != "thread/backgroundTerminals/list" {
				t.Fatal(request)
			}
			rows := []any{}
			if request["params"].(map[string]any)["threadId"] == "child" {
				rows = append(rows, map[string]any{"processId": "child-job"})
			}
			if err := c.replies.Encode(map[string]any{"id": request["id"], "result": map[string]any{"data": rows, "nextCursor": nil}}); err != nil {
				t.Fatal(err)
			}
			if len(rows) > 0 {
				i = 2
			}
		case <-c.ctx.Done():
			t.Fatal(c.ctx.Err())
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestNativeJobsOpenCodeClosedInventoryCannotStop(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	deletes := make(chan string, 1)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deletes <- r.URL.Path
			w.WriteHeader(http.StatusNoContent)
			return
		}
		close(entered)
		<-release
		_ = json.NewEncoder(w).Encode([]any{map[string]any{"id": "job", "status": "running", "metadata": map[string]any{"sessionID": "owned"}}})
	}))
	defer peer.Close()
	s := &OpenCodeSession{version: 2, baseURL: peer.URL, httpClient: peer.Client(), sessionID: "owned", cwd: t.TempDir()}
	done := make(chan error, 1)
	go func() { _, err := s.ManageBackgroundTerminal(t.Context(), "job"); done <- err }()
	<-entered
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("stop after replacement = %v", err)
	}
	select {
	case path := <-deletes:
		t.Fatalf("closed owner received DELETE %s", path)
	default:
	}
}
