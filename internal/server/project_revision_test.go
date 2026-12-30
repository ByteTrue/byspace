package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/workspace"
)

func TestProjectConfigRevision(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	root := t.TempDir()
	gitInit(t, root)
	file := filepath.Join(root, "byspace.json")
	put := func(contents string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	call := func(op string, revision, config any) map[string]any {
		t.Helper()
		sink := &recordingSink{}
		srv.handleProjectConfig(t.Context(), sink, "project.config."+op+".request", request(t, map[string]any{"requestId": op, "repoRoot": root, "expectedRevision": revision, "config": config}))
		return decodeLastSessionPayload(t, sink, "project.config."+op+".response")
	}
	read := func() map[string]any { return call("read", nil, nil) }
	for _, raw := range []string{`{`, `{"worktree":{"setup":123}}`, `{"scripts":null}`, `{"scripts":{"dev":"echo test"}}`, `{"scripts":{"dev":{"command":"echo test","type":7}}}`} {
		put(raw)
		if result := read(); result["ok"] != false || result["error"].(map[string]any)["code"] != "invalid_project_config" {
			t.Fatalf("invalid setup: %v", result)
		}
	}
	put(`{"custom":"keep"}`)
	initial := read()
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	assertStale := func(rev any) {
		t.Helper()
		result := call("write", rev, map[string]any{})
		if result["ok"] != false || result["error"].(map[string]any)["code"] != "stale_project_config" {
			t.Fatalf("stale save: %v", result)
		}
	}
	assertStale(initial["revision"])
	missing := read()
	put(`{"custom":"external"}`)
	assertStale(missing["revision"])
	assertStale(initial["revision"])
	latest := read()
	// The editor must still reject non-object entries and bad runtime fields
	// in complete scripts when saving, not just when opening a file.
	for _, raw := range []string{`{"scripts":{"dev":"echo test"}}`, `{"scripts":{"dev":{"command":"echo test","type":7}}}`} {
		var invalid map[string]any
		if err := json.Unmarshal([]byte(raw), &invalid); err != nil {
			t.Fatal(err)
		}
		if result := call("write", latest["revision"], invalid); result["ok"] != false || result["error"].(map[string]any)["code"] != "invalid_project_config" {
			t.Fatalf("invalid save: %v", result)
		}
	}
	config := latest["config"].(map[string]any)
	config["worktree"] = map[string]any{"setup": []string{"echo ready"}}
	if result := call("write", latest["revision"], config); result["ok"] != true {
		t.Fatal(result)
	}
	if saved := read()["config"].(map[string]any); saved["custom"] != "external" || saved["worktree"] == nil {
		t.Fatal(saved)
	}
}

// Exercise the editor read, edit and save contract with
// raw-schema and BOM fixtures, without executing any configured script.
func TestProjectConfigEditorRawRoundTrip(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	root := t.TempDir()
	gitInit(t, root)
	file := filepath.Join(root, "byspace.json")
	call := func(op string, revision, config any) map[string]any {
		t.Helper()
		sink := &recordingSink{}
		srv.handleProjectConfig(t.Context(), sink, "project.config."+op+".request", request(t, map[string]any{"requestId": op, "repoRoot": root, "expectedRevision": revision, "config": config}))
		return decodeLastSessionPayload(t, sink, "project.config."+op+".response")
	}
	cases := []struct {
		name, raw, expected string
	}{
		{
			name:     "BOM and incomplete script objects",
			raw:      "\ufeff" + `{"worktree":{"setup":"echo ready","unknown":"keep"},"scripts":{"draft":{"futureField":{"value":true}},"empty":{"command":"   ","type":"service"},"malformed":{"command":["draft"],"custom":19},"valid":{"command":"echo hello","extra":"keep"}},"custom":true}`,
			expected: `{"worktree":{"setup":"echo ready","unknown":"keep"},"scripts":{"draft":{"futureField":{"value":true}},"empty":{"command":"   ","type":"service"},"malformed":{"command":["draft"],"custom":19},"valid":{"command":"echo hello","extra":"keep"}},"custom":true}`,
		},
		{
			name:     "malformed metadata container",
			raw:      `{"metadataGeneration":false,"custom":"keep"}`,
			expected: `{"metadataGeneration":{},"custom":"keep"}`,
		},
		{
			name:     "malformed known metadata entries and preserved unknown keys",
			raw:      `{"metadataGeneration":{"title":null,"branchName":{"instructions":42},"commitMessage":{"extra":true},"pullRequest":{"instructions":"Keep it brief","extra":"keep"},"previousEntry":["keep"]}}`,
			expected: `{"metadataGeneration":{"title":{},"branchName":{},"commitMessage":{"extra":true},"pullRequest":{"instructions":"Keep it brief","extra":"keep"},"previousEntry":["keep"]}}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(file, []byte(tc.raw), 0600); err != nil {
				t.Fatal(err)
			}
			var expected map[string]any
			if err := json.Unmarshal([]byte(tc.expected), &expected); err != nil {
				t.Fatal(err)
			}
			assertConfig := func(result map[string]any) {
				t.Helper()
				if result["ok"] != true || !reflect.DeepEqual(result["config"], expected) {
					t.Fatalf("expected %#v, got %#v", expected, result)
				}
			}
			initial := call("read", nil, nil)
			assertConfig(initial)
			if got := initial["revision"].(map[string]any)["size"]; got != float64(len([]byte(tc.raw))) {
				t.Fatalf("revision must describe original file bytes, got %v", got)
			}
			// Write the original raw input, including malformed metadata where
			// applicable; the write response and reload must normalize identically.
			var raw map[string]any
			if err := json.Unmarshal([]byte(strings.TrimPrefix(tc.raw, "\ufeff")), &raw); err != nil {
				t.Fatal(err)
			}
			assertConfig(call("write", initial["revision"], raw))
			assertConfig(call("read", nil, nil))
			// The raw editor accepting a draft must not make it executable.
			if _, hasScripts := expected["scripts"]; hasScripts {
				commands := workspace.ReadScripts(root)
				if len(commands) != 1 || commands["valid"] != "echo hello" {
					t.Fatalf("runtime should expose only the valid command, got %#v", commands)
				}
				scripts := workspace.ReadScriptConfigs(root)
				if len(scripts) != 1 || scripts["valid"].Command != "echo hello" {
					t.Fatalf("runtime config should expose only the valid command, got %#v", scripts)
				}
			}
		})
	}
}

// This covers explicit refresh on one live connection. It makes no guarantee
// about filesystem notifications while the watched directory is missing.
func TestLateProjectConfigRefresh(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	root := filepath.Join(t.TempDir(), "late")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	_, ws, err := srv.store.EnsureWorkspaceForCwd(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	conn := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", "late")
	sendSessionAwait(t, ctx, conn, map[string]any{"type": "workspace.list.request", "requestId": "subscribe", "subscribe": map[string]any{}}, "workspace.list.response")
	file := filepath.Join(root, "byspace.json")
	check := func(want string) {
		t.Helper()
		result := sendSessionAwait(t, ctx, conn, map[string]any{"type": "workspace.script.list.request", "workspaceId": ws.WorkspaceID, "requestId": "list"}, "workspace.script.list.response")
		scripts := result["scripts"].([]any)
		if want == "" {
			if len(scripts) != 0 {
				t.Fatal(result)
			}
			return
		}
		if len(scripts) != 1 || scripts[0].(map[string]any)["scriptName"] != want {
			t.Fatal(result)
		}
	}
	check("")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ raw, name string }{
		{`{"scripts":{"one":{"command":"echo one"}}}`, "one"},
		{`{`, ""},
		{`{"scripts":{"two":{"command":"echo two"}}}`, "two"},
	} {
		if err := os.WriteFile(file, []byte(step.raw), 0600); err != nil {
			t.Fatal(err)
		}
		check(step.name)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	check("")
}

// A browser can keep its editor open while the daemon restarts. Revisions
// must still describe the file on disk, even for a previously missing file.
func TestProjectSettingsAcrossDaemonRestart(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	gitInit(t, root)
	call := func(t *testing.T, srv *Server, op string, revision, config any) map[string]any {
		t.Helper()
		sink := &recordingSink{}
		srv.handleProjectConfig(t.Context(), sink, "project.config."+op+".request", request(t, map[string]any{
			"requestId": op, "repoRoot": root, "expectedRevision": revision, "config": config,
		}))
		return decodeLastSessionPayload(t, sink, "project.config."+op+".response")
	}
	var original, saved any
	draft := map[string]any{"worktree": map[string]any{"setup": "echo ready"}}
	if !t.Run("save", func(t *testing.T) {
		srv := newIsolatedTestServer(t, home)
		before := call(t, srv, "read", nil, nil)
		if before["ok"] != true {
			t.Fatal(before)
		}
		original = before["revision"]
		result := call(t, srv, "write", original, draft)
		if result["ok"] != true || reflect.DeepEqual(result["revision"], original) {
			t.Fatal(result)
		}
		saved = result["revision"]
	}) {
		return
	}
	t.Run("reopen", func(t *testing.T) {
		srv := newIsolatedTestServer(t, home)
		conflict := call(t, srv, "write", original, map[string]any{})
		if conflict["ok"] != false || conflict["error"].(map[string]any)["code"] != "stale_project_config" {
			t.Fatal(conflict)
		}
		current := call(t, srv, "read", nil, nil)
		if current["ok"] != true || !reflect.DeepEqual(current["config"], draft) || !reflect.DeepEqual(current["revision"], saved) {
			t.Fatal(current)
		}
	})
}
