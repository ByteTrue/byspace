package server

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/testutil/forgefixture"
	"github.com/ByteTrue/byspace/internal/workspace"
)

// A connected client sees each workspace's PR on its descriptor, kept fresh by the background poll
// and pushed when it changes; with no client connected nothing is polled.
func TestWorkspaceDescriptorCarriesPRStatus(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as glab")
	}
	bin := t.TempDir()
	state := filepath.Join(bin, "state")
	if err := os.WriteFile(state, []byte("opened"), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"remote", "add", "origin", "https://gitlab.com/acme/app.git"},
		{"-c", "user.email=a@b", "-c", "user.name=a", "commit", "-q", "--allow-empty", "-m", "x"},
		{"checkout", "-q", "-b", "feature"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	head, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	// glab answers with the MR for the branch, in the state the state file names.
	mr := `{\"iid\":7,\"title\":\"Fix the build\",\"web_url\":\"https://gitlab.com/acme/app/-/merge_requests/7\",\"state\":\"$(cat '` + state + `')\",\"source_branch\":\"feature\",\"target_branch\":\"main\",\"sha\":\"` + strings.TrimSpace(string(head)) + `\",\"references\":{\"full\":\"acme/app!7\"}}`
	script := `#!/bin/sh
case "$1 $2" in
  "mr list") echo "[` + mr + `]" ;;
  "mr view") echo "` + mr + `" ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "glab"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	srv := newTestServer(t, t.TempDir())
	prj, ws, err := srv.store.EnsureWorkspaceForCwd(repo)
	if err != nil {
		t.Fatal(err)
	}
	srv.syncPRStatusTargets(t.Context())
	if runtime, _ := srv.prStatusRuntime(repo); runtime != nil {
		t.Fatal("a checkout was polled with no client connected")
	}

	sink := &recordingSink{}
	srv.mu.Lock()
	srv.connections[sink] = true
	srv.mu.Unlock()
	srv.notePRStatusConnectionsChanged()

	waitFor := func(what string, done func() bool) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for !done() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	waitFor("the first poll", func() bool { rt, _ := srv.prStatusRuntime(repo); return rt != nil })

	descriptor := srv.workspaceDescriptor(ws, prj)
	githubRuntime, _ := descriptor["githubRuntime"].(map[string]any)
	pr, _ := githubRuntime["pullRequest"].(map[string]any)
	if githubRuntime["featuresEnabled"] != true || pr["number"] != 7 || pr["state"] != "open" || pr["isMerged"] != false || descriptor["forge"] != "gitlab" {
		t.Fatalf("descriptor github runtime = %v, forge %v", githubRuntime, descriptor["forge"])
	}
	waitFor("the workspace push", func() bool {
		sink.mu.Lock()
		defer sink.mu.Unlock()
		for _, text := range sink.texts {
			if strings.Contains(text, "merge_requests/7") {
				return true
			}
		}
		return false
	})

	// A merge from the app polls at once instead of waiting for the next slot.
	if err := os.WriteFile(state, []byte("merged"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv.notePRStatusCheckoutChanged(repo)
	waitFor("the merged state", func() bool {
		rt, _ := srv.prStatusRuntime(repo)
		pr, _ := rt["pullRequest"].(map[string]any)
		return pr["isMerged"] == true
	})

	srv.mu.Lock()
	delete(srv.connections, sink)
	srv.mu.Unlock()
	srv.notePRStatusConnectionsChanged()
	waitFor("polling to stop", func() bool { rt, _ := srv.prStatusRuntime(repo); return rt == nil })
}

// errCheckCancelContext cancels at a chosen context.Err call, optionally pausing there, so a test
// can place cancellation after syncPRStatusTarget has swapped the checkout's entry.
type errCheckCancelContext struct {
	context.Context
	cancel      context.CancelFunc
	cancelAt    int
	mu          sync.Mutex
	calls       int
	reached     chan struct{}
	resume      chan struct{}
	reachedOnce sync.Once
}

func newErrCheckCancelContext(cancelAt int, block bool) (*errCheckCancelContext, context.Context) {
	parent, cancel := context.WithCancel(context.Background())
	c := &errCheckCancelContext{Context: parent, cancel: cancel, cancelAt: cancelAt, reached: make(chan struct{})}
	if block {
		c.resume = make(chan struct{})
	}
	return c, c
}

func (c *errCheckCancelContext) Err() error {
	c.mu.Lock()
	c.calls++
	call := c.calls
	c.mu.Unlock()
	if call == c.cancelAt {
		c.cancel()
		c.reachedOnce.Do(func() { close(c.reached) })
		if c.resume != nil {
			<-c.resume
		}
		return context.Canceled
	}
	return c.Context.Err()
}

func installGitLabMRFixture(t *testing.T) {
	t.Helper()
	mr := func(iid int, branch string) string {
		return `{"iid":` + fmt.Sprint(iid) + `,"title":"MR ` + fmt.Sprint(iid) + `","web_url":"https://gitlab.com/acme/app/-/merge_requests/` + fmt.Sprint(iid) + `","state":"opened","source_branch":"` + branch + `","target_branch":"main","sha":"sha-` + branch + `","references":{"full":"acme/app!` + fmt.Sprint(iid) + `"}}`
	}
	forgefixture.Install(t, "glab", []forgefixture.Rule{
		{Args: "mr list --all --source-branch old", Prefix: true, Stdout: "[" + mr(1, "old") + "]"},
		{Args: "mr view 1 -F json", Stdout: mr(1, "old")},
		{Args: "mr list --all --source-branch new", Prefix: true, Stdout: "[" + mr(2, "new") + "]"},
		{Args: "mr view 2 -F json", Stdout: mr(2, "new")},
	})
}

func awaitSignal(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(15 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// Cancellation after a target swap removed the old poll and must not leave a release-less
// placeholder: the next sync for the same key has to retain and poll the new target.
func TestSyncPRStatusTargetCancellationAfterSwapAllowsNextSync(t *testing.T) {
	installGitLabMRFixture(t)
	srv, closeServer := newTrackerServer(t)
	defer func() { _ = closeServer() }()
	repo := t.TempDir()
	if _, _, err := srv.store.EnsureWorkspaceForCwd(repo); err != nil {
		t.Fatal(err)
	}

	oldPolled := make(chan struct{}, 1)
	newPolled := make(chan struct{}, 1)
	sink := &recordingSink{onText: func(text string) {
		switch {
		case strings.Contains(text, "/merge_requests/1"):
			select {
			case oldPolled <- struct{}{}:
			default:
			}
		case strings.Contains(text, "/merge_requests/2"):
			select {
			case newPolled <- struct{}{}:
			default:
			}
		}
	}}
	addConnectedSink(srv, sink)

	var targetMu sync.Mutex
	target := &workspace.PRPollTarget{Cwd: repo, Forge: "gitlab", Lookup: workspace.PRLookupTarget{HeadRef: "old"}}
	srv.checkoutTracker.resolvePRTarget = func(context.Context, string) *workspace.PRPollTarget {
		targetMu.Lock()
		defer targetMu.Unlock()
		copy := *target
		return &copy
	}

	srv.syncPRStatusTarget(t.Context(), repo)
	awaitSignal(t, oldPolled, "the old target's PR status")

	targetMu.Lock()
	target = &workspace.PRPollTarget{Cwd: repo, Forge: "gitlab", Lookup: workspace.PRLookupTarget{HeadRef: "new"}}
	targetMu.Unlock()

	_, cancelCtx := newErrCheckCancelContext(3, false)
	srv.syncPRStatusTarget(cancelCtx, repo)

	srv.syncPRStatusTarget(t.Context(), repo)
	awaitSignal(t, newPolled, "the next sync for the same target to poll its PR")
}

// A canceled swap's cleanup must not delete an entry another sync installed while it was unwinding.
func TestSyncPRStatusTargetCancellationKeepsNewerEntry(t *testing.T) {
	installGitLabMRFixture(t)
	srv, closeServer := newTrackerServer(t)
	defer func() { _ = closeServer() }()
	repo := t.TempDir()
	prj, ws, err := srv.store.EnsureWorkspaceForCwd(repo)
	if err != nil {
		t.Fatal(err)
	}

	polled := make(chan struct{}, 1)
	sink := &recordingSink{onText: func(text string) {
		if strings.Contains(text, "/merge_requests/2") {
			select {
			case polled <- struct{}{}:
			default:
			}
		}
	}}
	addConnectedSink(srv, sink)

	var targetMu sync.Mutex
	target := &workspace.PRPollTarget{Cwd: repo, Forge: "gitlab", Lookup: workspace.PRLookupTarget{HeadRef: "old"}}
	srv.checkoutTracker.resolvePRTarget = func(context.Context, string) *workspace.PRPollTarget {
		targetMu.Lock()
		defer targetMu.Unlock()
		copy := *target
		return &copy
	}

	gate, cancelCtx := newErrCheckCancelContext(3, true)
	defer close(gate.resume)
	canceledDone := make(chan struct{})
	go func() {
		defer close(canceledDone)
		srv.syncPRStatusTarget(cancelCtx, repo)
	}()
	awaitSignal(t, gate.reached, "the first sync to reach its cancellation check")

	targetMu.Lock()
	target = &workspace.PRPollTarget{Cwd: repo, Forge: "gitlab", Lookup: workspace.PRLookupTarget{HeadRef: "new"}}
	targetMu.Unlock()
	srv.syncPRStatusTarget(t.Context(), repo)
	awaitSignal(t, polled, "the newer target's PR status")

	gate.resume <- struct{}{}
	awaitSignal(t, canceledDone, "the canceled sync to finish")

	descriptor := srv.workspaceDescriptor(ws, prj)
	githubRuntime, _ := descriptor["githubRuntime"].(map[string]any)
	pr, _ := githubRuntime["pullRequest"].(map[string]any)
	if pr["number"] != 2 {
		t.Fatalf("newer entry after canceled cleanup = %v, want PR 2 from the new target", descriptor["githubRuntime"])
	}
}

// A PR worktree records which PR it is, so its PR is found again: the PR's base branch, and the
// head owner's login for a fork's PR.
func TestPRWorktreeRecordsItsChangeRequest(t *testing.T) {
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"-c", "user.email=a@b", "-c", "user.name=a", "commit", "-q", "--allow-empty", "-m", "x"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	srv := &Server{}
	for _, tc := range []struct {
		cross bool
		owner string
	}{{true, "contributor"}, {false, ""}} {
		srv.writeCreatedWorktreeMetadata(repo, workspace.WorktreeIntent{
			Kind: workspace.IntentCheckoutChangeRequest, ChangeRequestNumber: 42, HeadRef: "fix-typo",
			BaseRefName: "trunk", IsCrossRepository: tc.cross, HeadRepository: "contributor/app",
		}, "fix-typo")
		meta := workspace.ReadWorktreeMetadata(repo)
		if meta == nil || meta.BaseRefName != "trunk" || meta.ChangeRequestLookupTarget == nil {
			t.Fatalf("metadata = %+v", meta)
		}
		hint := *meta.ChangeRequestLookupTarget
		if hint.HeadRef != "fix-typo" || hint.HeadRepositoryOwner != tc.owner || hint.ChangeRequestNumber != 42 || hint.LocalBranchName != "fix-typo" {
			t.Fatalf("cross %v: hint = %+v", tc.cross, hint)
		}
	}
}
