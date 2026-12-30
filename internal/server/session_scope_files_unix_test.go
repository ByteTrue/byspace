//go:build !windows

package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScopedExplorerDeletesOnlySymlink(t *testing.T) {
	testScopedDirectoryLinkDeletion(t, os.Symlink)
}

func TestSessionScopeAgentMutations(t *testing.T) { testScopedAgentMutations(t, checkoutSymlink) }

func TestScopedExplorerChecksLiteralAlias(t *testing.T) {
	f := newSessionScopeFixture(t)
	const name = " alias "
	if err := os.Symlink(f.dirB, filepath.Join(f.dirA, name)); err != nil {
		t.Fatal(err)
	}
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{
		"type": "file.explorer.request", "requestId": "outside", "cwd": f.dirA, "mode": "list", "path": name,
	})
	kind, response := readSessionResponseForTestRequest(t, f.ctx, f.scopedWS, "outside")
	if kind != "rpc_error" || response["code"] != "access_denied" {
		t.Fatalf("outside link passed session scope: %s %+v", kind, response)
	}
	expectScopedAccessDenied(t, f, map[string]any{"type": "fs.file.subscribe.request", "requestId": "watch", "subscriptionId": "watch", "cwd": f.dirA, "path": name + "/private"})
	expectScopedAccessDenied(t, f, map[string]any{"type": "file.download_token.request", "requestId": "download", "cwd": f.dirA, "path": name + "/private"})
	expectScopedAccessDenied(t, f, map[string]any{"type": "project.directory.suggest.request", "requestId": "suggest", "query": "secret", "includeFiles": true, "cwd": f.dirA + " "})
	expectScopedAccessDenied(t, f, map[string]any{"type": "fs.file.write.request", "requestId": "outside_save", "cwd": f.dirA + " ", "path": "secret", "content": "changed"})
}
