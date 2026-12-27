package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

// The PR status on every workspace a client can see, ported from the archived Node daemon's
// workspace-git-service (the forge snapshot and its PR status poll) and session.ts (githubRuntime on
// the workspace descriptor). The sidebar's PR badge reads it; the PR panel asks for its own copy
// through checkout.pr.get_status.request, resolved the same way.
//
// Node polls the workspaces a client observes. Here that is every live checkout while at least one
// client is connected: the client lists all of them.

type prStatusEntry struct {
	key     string
	forge   string
	release func()
	// runtime is the descriptor's githubRuntime; nil until the first answer.
	runtime map[string]any
	// succeeded reports that runtime came from a successful poll: a later failure keeps it.
	succeeded bool
}

type prStatusPoller interface {
	Retain(workspace.PRPollTarget, workspace.PRStatusListener) func()
	PollNow(cwd string)
	Close()
}

type prStatusState struct {
	mu      sync.Mutex
	poller  prStatusPoller
	entries map[string]*prStatusEntry // by cwd
	// observing is whether a client was connected at the last sync.
	observing bool
	// syncing serializes target syncs; pending cwds wait for the next one.
	syncMu   sync.Mutex
	debounce map[string]time.Time
}

const prStatusCwdSyncDebounce = 10 * time.Second

func newPRStatusState() *prStatusState {
	return &prStatusState{
		poller:   workspace.NewPRStatusPoller(),
		entries:  map[string]*prStatusEntry{},
		debounce: map[string]time.Time{},
	}
}

func (s *Server) hasConnections() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.connections) > 0
}

func (t *checkoutTracker) defaultPRTarget(ctx context.Context, cwd string) *workspace.PRPollTarget {
	if workspace.OriginRemoteURL(ctx, cwd) == "" {
		return nil
	}
	lookup := workspace.ResolvePRLookupTarget(ctx, cwd)
	if lookup == nil {
		return nil
	}
	return &workspace.PRPollTarget{Cwd: cwd, Forge: workspace.DetectForge(ctx, cwd), Lookup: *lookup}
}

// prStatusRuntime is a checkout's githubRuntime and forge for its workspace descriptors.
func (t *checkoutTracker) prStatusRuntime(cwd string) (map[string]any, string) {
	if t == nil || t.prStatus == nil {
		return nil, ""
	}
	t.prStatus.mu.Lock()
	defer t.prStatus.mu.Unlock()
	entry := t.prStatus.entries[strings.TrimSpace(cwd)]
	if entry == nil || entry.runtime == nil {
		return nil, ""
	}
	return entry.runtime, entry.forge
}

// syncPRStatusTargets polls every live checkout while a client is connected, and nothing otherwise.
func (t *checkoutTracker) syncPRStatusTargets(ctx context.Context) {
	if t == nil || t.isClosed() || t.prStatus == nil {
		return
	}
	syncCtx, cancel := t.mergeContext(ctx)
	defer cancel()
	s := t.srv
	s.prStatus.syncMu.Lock()
	defer s.prStatus.syncMu.Unlock()
	if t.isClosed() || syncCtx.Err() != nil {
		return
	}

	wanted := map[string]bool{}
	if s.hasConnections() {
		for _, cwd := range t.prStatusCheckouts() {
			wanted[cwd] = true
		}
	}
	s.prStatus.mu.Lock()
	var stale []string
	for cwd := range s.prStatus.entries {
		if !wanted[cwd] {
			stale = append(stale, cwd)
		}
	}
	s.prStatus.mu.Unlock()
	for _, cwd := range stale {
		t.dropPRStatusTargetContext(syncCtx, cwd)
	}

	// A few checkouts at a time: each lookup reads git config and HEAD.
	slots := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for cwd := range wanted {
		wg.Add(1)
		if !t.goTask(func(context.Context) {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
			case <-syncCtx.Done():
				return
			}
			defer func() { <-slots }()
			t.syncPRStatusTarget(syncCtx, cwd)
		}) {
			wg.Done()
		}
	}
	wg.Wait()
}

// prStatusCheckouts lists the directories of live git workspaces.
func (t *checkoutTracker) prStatusCheckouts() []string {
	if t == nil {
		return nil
	}
	workspaces, err := t.srv.store.ListWorkspaces()
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, ws := range workspaces {
		cwd := strings.TrimSpace(ws.Cwd)
		if ws.ArchivedAt != nil || cwd == "" || seen[cwd] || ws.Kind == "directory" || isHomeWorkspace(ws) {
			continue
		}
		if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
			continue
		}
		if ws.IsBySpaceOwnedWorktree && !workspace.HasWorktreeGitEntry(cwd) {
			continue
		}
		seen[cwd] = true
		out = append(out, cwd)
	}
	return out
}

func isHomeWorkspace(ws store.WorkspaceRecord) bool {
	for _, label := range ws.Labels {
		if label == store.HomeWorkspaceLabel {
			return true
		}
	}
	return false
}

// syncPRStatusTarget points a checkout's poll at its current branch and commit.
func (t *checkoutTracker) syncPRStatusTarget(ctx context.Context, cwd string) {
	if t == nil || t.isClosed() || ctx.Err() != nil || t.prStatus == nil {
		return
	}
	var target *workspace.PRPollTarget
	if t.resolvePRTarget != nil {
		target = t.resolvePRTarget(ctx, cwd)
	} else {
		target = t.defaultPRTarget(ctx, cwd)
	}
	if ctx.Err() != nil || t.isClosed() {
		return
	}
	if target == nil {
		t.dropPRStatusTargetContext(ctx, cwd)
		return
	}
	key := prStatusTargetKey(*target)
	s := t.srv
	s.prStatus.mu.Lock()
	existing := s.prStatus.entries[cwd]
	if existing != nil && existing.key == key {
		s.prStatus.mu.Unlock()
		return
	}
	entry := &prStatusEntry{key: key, forge: target.Forge}
	if existing != nil {
		// The branch or commit moved: keep showing the old answer until the new one lands.
		entry.runtime, entry.succeeded = existing.runtime, existing.succeeded
	}
	s.prStatus.entries[cwd] = entry
	s.prStatus.mu.Unlock()
	if existing != nil && existing.release != nil {
		existing.release()
	}
	if t.isClosed() || ctx.Err() != nil {
		// Cancellation after the swap must not leave an entry with no release behind: the
		// same key would match it forever and never retain a poller listener.
		t.dropPRStatusEntryIfCurrent(cwd, entry)
		return
	}

	release := s.prStatus.poller.Retain(*target, workspace.PRStatusListener{
		OnStatus: func(status map[string]any) { t.notePRStatus(cwd, entry, status, nil) },
		OnError:  func(err error) { t.notePRStatus(cwd, entry, nil, err) },
	})
	s.prStatus.mu.Lock()
	if s.prStatus.entries[cwd] == entry {
		if t.isClosed() || ctx.Err() != nil {
			delete(s.prStatus.entries, cwd)
			s.prStatus.mu.Unlock()
			release()
			return
		}
		entry.release = release
		s.prStatus.mu.Unlock()
		return
	}
	s.prStatus.mu.Unlock()
	release()
}

func prStatusTargetKey(target workspace.PRPollTarget) string {
	return strings.Join([]string{target.Forge, target.Lookup.HeadRef, target.Lookup.HeadSha, target.Lookup.HeadRepositoryOwner}, "\x00")
}

// dropPRStatusEntryIfCurrent removes the checkout's entry only when it is still this exact
// placeholder, so a canceled or superseded sync cannot delete a newer target's entry.
func (t *checkoutTracker) dropPRStatusEntryIfCurrent(cwd string, entry *prStatusEntry) {
	if t == nil || t.prStatus == nil {
		return
	}
	s := t.srv
	s.prStatus.mu.Lock()
	if s.prStatus.entries[cwd] == entry {
		delete(s.prStatus.entries, cwd)
	}
	s.prStatus.mu.Unlock()
}

func (t *checkoutTracker) dropPRStatusTargetContext(ctx context.Context, cwd string) {
	if t == nil || t.prStatus == nil {
		return
	}
	s := t.srv
	s.prStatus.mu.Lock()
	entry := s.prStatus.entries[cwd]
	delete(s.prStatus.entries, cwd)
	s.prStatus.mu.Unlock()
	if entry == nil {
		return
	}
	if entry.release != nil {
		entry.release()
	}
	if entry.runtime != nil && (ctx == nil || ctx.Err() == nil) && !t.isClosed() {
		t.broadcastWorkspaceForCwd(cwd)
	}
}

// notePRStatus records a poll's answer and re-sends the checkout's workspaces when it changed.
//
// A failed poll keeps the last good answer, as Node's poll does; before any success the failure is
// what the descriptor reports.
func (t *checkoutTracker) notePRStatus(cwd string, entry *prStatusEntry, status map[string]any, pollErr error) {
	if t == nil || t.isClosed() || t.prStatus == nil {
		return
	}
	t.whileOpen(func() {
		t.notePRStatusOpen(cwd, entry, status, pollErr)
	})
}

func (t *checkoutTracker) notePRStatusOpen(cwd string, entry *prStatusEntry, status map[string]any, pollErr error) {
	s := t.srv
	s.prStatus.mu.Lock()
	if s.prStatus.entries[cwd] != entry {
		s.prStatus.mu.Unlock()
		return
	}
	var next map[string]any
	switch {
	case pollErr == nil:
		next = map[string]any{"featuresEnabled": true, "pullRequest": nullablePR(status), "error": nil}
		entry.succeeded = true
	case entry.succeeded || workspace.IsPRPollPaused(pollErr):
		s.prStatus.mu.Unlock()
		return
	default:
		next = map[string]any{
			"featuresEnabled": !forgeUnavailable(pollErr),
			"pullRequest":     nil,
			"error":           map[string]any{"message": pollErr.Error()},
		}
	}
	changed := !sameJSON(entry.runtime, next)
	entry.runtime = next
	s.prStatus.mu.Unlock()
	if changed {
		t.broadcastWorkspaceForCwd(cwd)
	}
}

func nullablePR(status map[string]any) any {
	if status == nil {
		return nil
	}
	return status
}

// forgeUnavailable reports a failure that means the forge cannot be used at all: no CLI, or not
// signed in.
func forgeUnavailable(err error) bool {
	var cliErr *workspace.GitHubCLIError
	if errors.As(err, &cliErr) {
		return true
	}
	lowered := strings.ToLower(err.Error())
	return strings.Contains(lowered, "not authenticated") || strings.Contains(lowered, "not logged in") ||
		strings.Contains(lowered, "auth login") || strings.Contains(lowered, "not installed")
}

func sameJSON(left, right any) bool {
	leftJSON, leftErr := json.Marshal(left)
	rightJSON, rightErr := json.Marshal(right)
	return leftErr == nil && rightErr == nil && string(leftJSON) == string(rightJSON)
}

// notePRStatusCheckoutChanged follows a checkout the app just changed (a commit, a push, a branch
// switch, a PR created or merged): re-read its branch and commit, and poll its PR now.
func (t *checkoutTracker) notePRStatusCheckoutChanged(cwd string) {
	if t == nil {
		return
	}
	cwd = strings.TrimSpace(cwd)
	if t.prStatus == nil || cwd == "" || t.isClosed() || !t.srv.hasConnections() {
		return
	}
	t.goTask(func(ctx context.Context) {
		taskCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		pr := t.prStatus
		pr.syncMu.Lock()
		if !t.isClosed() && taskCtx.Err() == nil {
			t.syncPRStatusTarget(taskCtx, cwd)
		}
		pr.syncMu.Unlock()
		if taskCtx.Err() == nil && !t.isClosed() && pr.poller != nil {
			pr.poller.PollNow(cwd)
		}
	})
}

// notePRStatusWorkspaceTouched re-reads a checkout's lookup target after its workspace changed,
// at most once per debounce window: workspace updates arrive on every agent status change.
func (t *checkoutTracker) notePRStatusWorkspaceTouched(cwd string, archived bool) {
	if t == nil {
		return
	}
	cwd = strings.TrimSpace(cwd)
	if t.prStatus == nil || cwd == "" || t.isClosed() || !t.srv.hasConnections() {
		return
	}
	// An archived workspace that was the checkout's last: stop at once rather than after the
	// debounce.
	if archived {
		t.goTask(func(ctx context.Context) {
			if t.isClosed() {
				return
			}
			if !t.isLivePRStatusCheckout(cwd) {
				t.dropPRStatusTargetContext(ctx, cwd)
			}
		})
		return
	}
	s := t.srv
	s.prStatus.mu.Lock()
	last := s.prStatus.debounce[cwd]
	now := time.Now()
	if now.Sub(last) < prStatusCwdSyncDebounce {
		s.prStatus.mu.Unlock()
		return
	}
	s.prStatus.debounce[cwd] = now
	s.prStatus.mu.Unlock()
	t.goTask(func(ctx context.Context) {
		taskCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		pr := t.prStatus
		pr.syncMu.Lock()
		defer pr.syncMu.Unlock()
		if taskCtx.Err() == nil && !t.isClosed() && t.isLivePRStatusCheckout(cwd) {
			t.syncPRStatusTarget(taskCtx, cwd)
		}
	})
}

func (t *checkoutTracker) isLivePRStatusCheckout(cwd string) bool {
	for _, candidate := range t.prStatusCheckouts() {
		if candidate == cwd {
			return true
		}
	}
	return false
}

// notePRStatusConnectionsChanged starts polling when the first connection connects and stops when the last
// one leaves.
func (t *checkoutTracker) notePRStatusConnectionsChanged() {
	if t == nil || t.prStatus == nil {
		return
	}
	observing := t.srv.hasConnections()
	t.prStatus.mu.Lock()
	changed := t.prStatus.observing != observing
	t.prStatus.observing = observing
	t.prStatus.mu.Unlock()
	if !changed || t.isClosed() {
		return
	}
	t.goTask(func(ctx context.Context) {
		taskCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		t.syncPRStatusTargets(taskCtx)
	})
}
