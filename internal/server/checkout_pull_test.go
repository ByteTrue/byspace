package server

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/testutil"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func TestCheckoutPullRefusesPendingMergeBeforeFetch(t *testing.T) {
	testutil.IsolateFileGit(t)
	srv := newWorktreeArchiveTestServer(t)
	topic := createTestWorktree(t, srv)
	base := workspace.WorktreeMainRepoRoot(t.Context(), topic)
	remote := t.TempDir()
	runGitOut(t, remote, "init", "--bare", "-b", "main")
	runGitOut(t, base, "remote", "add", "origin", remote)
	runGitOut(t, base, "commit", "--allow-empty", "-m", "incoming")
	runGitOut(t, base, "push", "origin", "HEAD:main")
	runGitOut(t, topic, "merge", "--no-ff", "--no-commit", "origin/main")
	dir, _, err := workspace.ResolveGitDirs(t.Context(), topic)
	if err != nil {
		t.Fatal(err)
	}
	fetchHead := filepath.Join(dir, "FETCH_HEAD")
	if err := os.WriteFile(fetchHead, []byte("previous fetch\n"), 0600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(srv)
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/ws", "pull")
	sendSessionFrame(t, ctx, ws, map[string]any{"type": "checkout.pull.request", "requestId": "guard", "cwd": topic})
	result := readUntilSessionType(t, ctx, ws, "checkout.pull.response", "")
	if result["success"] != false || !strings.Contains(fmt.Sprint(result["error"]), "Finish or abort the current merge") {
		t.Fatalf("pull = %+v", result)
	}
	if got, err := os.ReadFile(fetchHead); err != nil || string(got) != "previous fetch\n" {
		t.Fatalf("refused pull fetched: %q, %v", got, err)
	}
}
