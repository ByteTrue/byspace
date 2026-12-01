package server

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

// checkoutDiffStat reads the last computed diff stat for a checkout.
//
// Cached rather than computed on demand: `fetch_workspaces` describes every active workspace in
// one response, and a merge-base plus a shortstat per workspace would put several git processes
// behind a single listing. The subscription poller and the explicit refresh keep the cache warm.
func (s *Server) checkoutDiffStat(cwd string) *workspace.CheckoutDiffStat {
	key := workspace.CanonicalCwd(cwd)
	if key == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkoutDiffStats[key]
}

// refreshCheckoutDiffStat recomputes the diff stat for one checkout and re-broadcasts its
// workspace when it moved.
//
// The composer's diff pill reads `diffStat` off the workspace descriptor, which the app caches
// and only updates from pushes. Recomputing without broadcasting changes nothing visible, and
// never recomputing at all is why the pill never appeared.
func (s *Server) refreshCheckoutDiffStat(ctx context.Context, cwd string) {
	key := workspace.CanonicalCwd(cwd)
	if key == "" {
		return
	}
	stat := workspace.GetCheckoutDiffStat(ctx, key)

	s.mu.Lock()
	if s.checkoutDiffStats == nil {
		s.checkoutDiffStats = make(map[string]*workspace.CheckoutDiffStat)
	}
	previous := s.checkoutDiffStats[key]
	s.checkoutDiffStats[key] = stat
	s.mu.Unlock()

	if sameDiffStat(previous, stat) {
		return
	}
	s.broadcastWorkspaceForCwd(key)
}

// sameDiffStat compares two stats. A nil stat and a zero stat are different answers — nil means
// "nothing to report", zero means "reported nothing changed" — but neither is worth a push over
// the other when both are absent.
func sameDiffStat(left, right *workspace.CheckoutDiffStat) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return left.Additions == right.Additions && left.Deletions == right.Deletions
}

// broadcastWorkspaceForCwd re-sends every live workspace on cwd: the facts it carries (diff stat,
// git runtime, PR status) belong to the checkout, and several workspaces can share one.
func (s *Server) broadcastWorkspaceForCwd(cwd string) {
	workspaces, err := s.store.ListWorkspaces()
	if err != nil {
		return
	}
	projects, err := s.store.ListProjects()
	if err != nil {
		return
	}
	projectByID := make(map[string]store.ProjectRecord, len(projects))
	for _, project := range projects {
		if project.ArchivedAt == nil {
			projectByID[project.ProjectID] = project
		}
	}
	// The watcher and the client spell the same checkout differently; compare the canonical form
	// so a change made by one is broadcast to the workspaces the other opened.
	target := workspace.CanonicalCwd(cwd)
	for _, ws := range workspaces {
		if ws.ArchivedAt != nil || workspace.CanonicalCwd(ws.Cwd) != target {
			continue
		}
		if project, ok := projectByID[ws.ProjectID]; ok {
			s.broadcastWorkspaceUpsert(ws, project)
		}
	}
}

// checkoutGitRuntime reads the last observed git runtime for a checkout.
//
// Same tradeoff as checkoutDiffStat: the descriptor is built per row on every listing, so asking
// git here would run several processes per response. The subscription poller and the explicit
// refresh write this, and both are already reading the checkout status for their own pushes.
func (s *Server) checkoutGitRuntime(cwd string) map[string]any {
	key := workspace.CanonicalCwd(cwd)
	if key == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkoutGitRuntimes[key]
}

func (s *Server) checkoutShortHeadSHA(cwd string) string {
	key := workspace.CanonicalCwd(cwd)
	if key == "" {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkoutShortHeadSHAs[key]
}

// buildGitRuntime shapes the descriptor's gitRuntime field from a checkout status.
func buildGitRuntime(status workspace.CheckoutStatus) map[string]any {
	if !status.IsGit {
		return nil
	}
	branch := any("")
	if status.CurrentBranch != nil {
		branch = *status.CurrentBranch
	}
	runtime := map[string]any{
		"currentBranch": branch,
		"defaultBranch": status.DefaultBranch,
		"upstreamRef":   status.UpstreamRef,
		"remoteUrl":     nil,
		"isDirty":       false,
	}
	if status.RemoteURL != nil && *status.RemoteURL != "" {
		runtime["remoteUrl"] = *status.RemoteURL
	}
	if status.IsDirty != nil {
		runtime["isDirty"] = *status.IsDirty
	}
	if status.AheadBehind != nil {
		runtime["aheadBehind"] = status.AheadBehind
	}
	if status.AheadOfOrigin != nil {
		runtime["aheadOfOrigin"] = *status.AheadOfOrigin
	}
	if status.BehindOfOrigin != nil {
		runtime["behindOfOrigin"] = *status.BehindOfOrigin
	}
	return runtime
}

// sameGitRuntime compares two runtimes by their observable fields. Building a fresh map on every
// poll means pointer comparison would always differ and every poll would push.
func sameGitRuntime(left, right map[string]any) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	leftJSON, leftErr := json.Marshal(left)
	rightJSON, rightErr := json.Marshal(right)
	if leftErr != nil || rightErr != nil {
		return false
	}
	return string(leftJSON) == string(rightJSON)
}

// storeCheckoutGitRuntimeFromStatus records one checkout's git runtime and re-broadcasts the
// workspace when it changed.
//
// The app derives the command center's branch, the dirty dot and the ahead/behind counts from
// gitRuntime, and it only learns new values from pushes. A workspace record's branch is fixed at
// creation, so without this a checkout that switched branches keeps naming the old one. Takes an
// already-read status so callers that read git themselves do not pay for a second process.
func (s *Server) storeCheckoutGitRuntimeFromStatus(cwd string, status workspace.CheckoutStatus) {
	key := workspace.CanonicalCwd(cwd)
	if key == "" {
		return
	}
	runtime := buildGitRuntime(status)
	shortSHA := ""
	if status.IsGit && (status.CurrentBranch == nil || strings.TrimSpace(*status.CurrentBranch) == "" || strings.EqualFold(strings.TrimSpace(*status.CurrentBranch), "HEAD")) {
		shortSHA = workspace.ShortHeadSHA(context.Background(), key)
	}

	s.mu.Lock()
	if s.checkoutGitRuntimes == nil {
		s.checkoutGitRuntimes = make(map[string]map[string]any)
	}
	if s.checkoutShortHeadSHAs == nil {
		s.checkoutShortHeadSHAs = make(map[string]string)
	}
	previous := s.checkoutGitRuntimes[key]
	s.checkoutGitRuntimes[key] = runtime
	if shortSHA != "" {
		s.checkoutShortHeadSHAs[key] = shortSHA
	} else {
		delete(s.checkoutShortHeadSHAs, key)
	}
	s.mu.Unlock()

	if sameGitRuntime(previous, runtime) {
		return
	}
	s.broadcastWorkspaceForCwd(key)
	// A new branch or commit can be a different PR.
	s.notePRStatusWorkspaceTouched(key, false)
}
