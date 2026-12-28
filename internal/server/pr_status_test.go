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
	srv.markDirectorySubscribed(sink, false, true)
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

// Pause the actual release of the prior poll rather than counting ctx.Err calls.
// The new target is already selected, but it has not acquired its listener yet.
type gatedPRPoller struct {
	prStatusPoller
	released chan struct{}
	resume   chan struct{}
}

func (p *gatedPRPoller) Retain(target workspace.PRPollTarget, listener workspace.PRStatusListener) func() {
	release := p.prStatusPoller.Retain(target, listener)
	if target.Lookup.HeadRef != "old" {
		return release
	}
	return sync.OnceFunc(func() {
		release()
		close(p.released)
		<-p.resume
	})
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

func TestSyncPRStatusTargetCancellationAfterSwapAllowsNextSync(t *testing.T) {
	checkPRTargetCancellation(t, false)
}

func TestSyncPRStatusTargetCancellationKeepsNewerEntry(t *testing.T) {
	checkPRTargetCancellation(t, true)
}

func checkPRTargetCancellation(t *testing.T, replaceDuringRelease bool) {
	t.Helper()
	installGitLabMRFixture(t)
	srv, closeServer := newShutdownTestServer(t)
	defer closeServer()
	gate := &gatedPRPoller{prStatusPoller: srv.prStatus.poller, released: make(chan struct{}), resume: make(chan struct{})}
	srv.prStatus.poller = gate
	resume := sync.OnceFunc(func() { close(gate.resume) })
	defer resume()
	repo := t.TempDir()
	prj, ws, err := srv.store.EnsureWorkspaceForCwd(repo)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	branch := "old"
	srv.resolvePRTarget = func(context.Context, string) *workspace.PRPollTarget {
		mu.Lock()
		defer mu.Unlock()
		return &workspace.PRPollTarget{Cwd: repo, Forge: "gitlab", Lookup: workspace.PRLookupTarget{HeadRef: branch}}
	}
	selectBranch := func(name string) {
		mu.Lock()
		branch = name
		mu.Unlock()
	}
	oldPolled, newPolled := make(chan struct{}), make(chan struct{})
	noteOld := sync.OnceFunc(func() { close(oldPolled) })
	noteNew := sync.OnceFunc(func() { close(newPolled) })
	addConnectedSink(srv, &recordingSink{onText: func(text string) {
		switch {
		case strings.Contains(text, "/merge_requests/1"):
			noteOld()
		case strings.Contains(text, "/merge_requests/2"):
			noteNew()
		}
	}})
	srv.syncPRStatusTarget(t.Context(), repo)
	awaitTransportSignal(t, oldPolled, 1, "the old target's PR status")

	selectBranch("new")
	if replaceDuringRelease {
		selectBranch("intermediate")
	}
	ctx, cancel := context.WithCancel(t.Context())
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		srv.syncPRStatusTarget(ctx, repo)
	}()
	defer func() { cancel(); resume(); <-finished }()
	awaitTransportSignal(t, gate.released, 1, "release of the old PR target")
	cancel()
	if !replaceDuringRelease {
		// The next sync for exactly the same key must still acquire a listener.
		resume()
		awaitTransportSignal(t, finished, 1, "the canceled sync to finish")
	}
	selectBranch("new")
	srv.syncPRStatusTarget(t.Context(), repo)
	awaitTransportSignal(t, newPolled, 1, "the new target's PR status")
	resume()
	awaitTransportSignal(t, finished, 1, "the canceled swap to release its target")

	// The canceled swap must not remove the newer target on its way out.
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
		}, "fix-typo", "checkout")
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
