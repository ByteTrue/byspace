package server

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/workspace"
)

// backgroundGitFetchInterval is Node's BACKGROUND_GIT_FETCH_INTERVAL_MS from
// workspace-git-service.ts.
//
// Why a poller and not just "refresh when someone looks": remote branches move while the app is
// open, and the alternatives are worse. A fetch on every read costs a network round trip per pane
// open; no fetch at all leaves the branch picker and the ahead/behind counters describing a remote
// that may be hours old. Three minutes is Node's answer and this is the same answer.
const backgroundGitFetchInterval = 180 * time.Second

// startBackgroundGitFetch refreshes every open project's remote refs on a timer.
//
// One fetch per repository, not per workspace: worktrees share the repository's refs, so fetching
// at the project root updates the branch lists of every workspace cut from it. Sequential on
// purpose — a burst of parallel `git fetch` against the same host is how a rate limit happens.
func (s *Server) startBackgroundGitFetch() {
	s.startBackgroundLoop(backgroundGitFetchInterval, func(time.Time) {
		// First pass runs one interval in, not at boot: the daemon may be starting because the app
		// reopened after a laptop woke on a phone hotspot, and a fetch per repository at that moment
		// competes with the work the user is trying to get to.
		s.runBackgroundGitFetchOnce()
	})
}

// runBackgroundGitFetchOnce refreshes idle repositories. A busy checkout
// is retried on the next scheduled pass, never in a loop behind a foreground write.
func (s *Server) runBackgroundGitFetchOnce() {
	s.forEachIdleGitRepository(func(ctx context.Context, repo string) {
		if strings.TrimSpace(workspace.OriginRemoteURL(ctx, repo)) == "" {
			return
		}
		_, _, err := workspace.FetchRemote(ctx, repo)
		shuttingDown := s.backgroundContext().Err() != nil
		if err != nil && !shuttingDown {
			fmt.Fprintf(os.Stderr, "git fetch: %s: %v\n", repo, err)
		}
	})
}

func (s *Server) forEachIdleGitRepository(refresh func(context.Context, string)) {
	// Snapshot the project list before doing network work without the server lock.
	parent := s.backgroundContext()
	for _, repo := range s.backgroundGitFetchTargets() {
		select {
		case <-s.pollStop:
			return
		case <-parent.Done():
			return
		default:
		}
		ctx, cancel := context.WithTimeout(parent, workspace.GitNetworkTimeout)
		// A busy or unavailable repository is a normal skip for this best-effort
		// poll. Only report fetch errors from inside the acquired gate.
		_ = workspace.WithCheckoutMutation(ctx, repo, func() error {
			refresh(ctx, repo)
			return nil
		})
		cancel()
	}
}

// backgroundGitFetchTargets is the deduped list of repository roots worth fetching.
func (s *Server) backgroundGitFetchTargets() []string {
	projects, err := s.store.ListProjects()
	if err != nil {
		return nil
	}
	seen := make(map[string]struct{}, len(projects))
	targets := make([]string, 0, len(projects))
	for _, project := range projects {
		if project.ArchivedAt != nil || project.Kind != "git" {
			continue
		}
		root := strings.TrimSpace(project.RootPath)
		if root == "" {
			continue
		}
		if _, dup := seen[root]; dup {
			continue
		}
		seen[root] = struct{}{}
		targets = append(targets, root)
	}
	return targets
}
