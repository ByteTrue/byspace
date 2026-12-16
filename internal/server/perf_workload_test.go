//go:build perfbaseline

package server

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

const (
	perfAgents     = 50
	perfWorkspaces = 100
	perfTimeline   = 10_000
	perfDirty      = 100
)

type perfFixture struct {
	server   *Server
	repo     string
	sessions []*providers.MockSession
	rows     []sdk.TimelineEntry
	relay    *observedRelay
	url      string
}

func perfCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func perfRepo(t *testing.T, files int) string {
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("fixture git %s: %v: %s", args[0], err, stderr.String())
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	path := func(i int) string {
		return filepath.Join(dir, fmt.Sprintf("src%04d", i/100), fmt.Sprintf("file%d.txt", i))
	}
	for i := range files {
		if i%100 == 0 {
			perfCheck(t, os.Mkdir(filepath.Dir(path(i)), 0700))
		}
		perfCheck(t, os.WriteFile(path(i), []byte("original\n"), 0600))
	}
	git("add", ".")
	git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "fixture")
	if n := strings.Count(git("ls-files"), "\n") + 1; n != files {
		t.Fatalf("tracked files: %d, want %d", n, files)
	}
	for i := range perfDirty {
		perfCheck(t, os.WriteFile(path(i), []byte("modified\n"), 0600))
	}
	return dir
}

func perfSeed(t *testing.T, s *Server) []*providers.MockSession {
	root := t.TempDir()
	stamp := time.Now().UTC()
	iso := stamp.Format(time.RFC3339Nano)
	project := store.ProjectRecord{ProjectID: "prj_perf", Kind: "non_git", RootPath: root, DisplayName: "fixture", CreatedAt: iso, UpdatedAt: iso}
	perfCheck(t, s.store.UpsertProject(project))
	var sessions []*providers.MockSession
	for i := range perfWorkspaces {
		id := fmt.Sprintf("ws_%03d", i)
		dir := filepath.Join(root, id)
		perfCheck(t, os.Mkdir(dir, 0700))
		ws := store.WorkspaceRecord{WorkspaceID: id, ProjectID: project.ProjectID, Cwd: dir, Kind: "directory", DisplayName: id, CreatedAt: iso, UpdatedAt: iso}
		perfCheck(t, s.store.UpsertWorkspace(ws))
		if i >= perfAgents {
			continue
		}
		rec := idleTestAgentRecord(ws, fmt.Sprintf("agent_%03d", i), "mock", stamp)
		session := providers.StartMockSession(providers.MockLaunchOptions{Cwd: dir})
		idleTestRegister(t, s, rec, session)
		sessions = append(sessions, session)
	}
	return sessions
}

func perfRows() []sdk.TimelineEntry {
	rows := make([]sdk.TimelineEntry, perfTimeline)
	for i := range rows {
		kind := "user_message"
		if i%2 == 1 {
			kind = "assistant_message"
		}
		rows[i] = sdk.TimelineEntry{Seq: i + 1, SeqEnd: i + 1, TurnID: fmt.Sprintf("t%d", i/2), Timestamp: "2026-01-01T00:00:00Z", Item: sdk.TimelineItem{Type: kind, MessageID: fmt.Sprintf("m%d", i), Text: "Synthetic fixture for projected timeline reads."}}
	}
	return rows
}

func (f *perfFixture) round(t *testing.T) map[string]int64 {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	m := make(map[string]int64)
	start := time.Now()
	for _, session := range f.sessions {
		perfCheck(t, session.Prompt(ctx, "emit 1 coalesced agent stream updates", nil))
	}
	for _, session := range f.sessions {
		perfCheck(t, session.WaitForFinish(ctx))
		if session.Status() != "idle" || session.LastError() != "" || session.LastAssistantText() == "" {
			t.Fatal("mock turn failed")
		}
		session.SeedTimeline(nil)
	}
	m["mockTurnsUs"] = time.Since(start).Microseconds()
	f.sessions[0].SeedTimeline(f.rows)
	for _, kind := range []string{"agents", "workspaces", "timeline"} {
		sink := &recordingSink{}
		raw := request(t, map[string]any{"requestId": "perf", "agentId": "agent_000", "limit": 200})
		want := perfAgents
		start = time.Now()
		switch kind {
		case "agents":
			f.server.handleFetchAgents(ctx, sink, "fetch_agents_request", raw)
		case "workspaces":
			want = perfWorkspaces
			f.server.handleFetchWorkspaces(ctx, sink, raw)
		case "timeline":
			want = 200
			f.server.handleFetchAgentTimeline(ctx, sink, raw)
		}
		m[kind+"Us"] = time.Since(start).Microseconds()
		payload := responsePayload(t, sink)
		if n := len(payload["entries"].([]any)); n != want {
			t.Fatalf("%s got %d entries, want %d", kind, n, want)
		}
		if kind == "timeline" && (payload["hasOlder"] != true || payload["endCursor"].(map[string]any)["seq"] != float64(perfTimeline)) {
			t.Fatal("incomplete timeline tail")
		}
	}
	start = time.Now()
	status := workspace.GetCheckoutStatus(ctx, f.repo, "perf")
	m["gitStatusUs"] = time.Since(start).Microseconds()
	if !status.IsGit || status.IsDirty == nil || !*status.IsDirty || status.Error != nil {
		t.Fatal("expected dirty checkout")
	}
	start = time.Now()
	diff, err := workspace.GetWorkingDiff(ctx, f.repo, false)
	m["gitDiffUs"] = time.Since(start).Microseconds()
	perfCheck(t, err)
	if len(diff) != perfDirty {
		t.Fatalf("diff files: %d, want %d", len(diff), perfDirty)
	}
	// Scope cleanup of each WebSocket to its own iteration. Holding closed clients
	// for the full soak would measure the test harness's growing cleanup stack.
	if !t.Run("reconnect", func(t *testing.T) {
		start := time.Now()
		client := newRelayTestClient(t, ctx, f.url, f.server, "perf")
		client.hello(t, ctx, "perf-client")
		m["relayConnectUs"] = time.Since(start).Microseconds()
		start = time.Now()
		reply := client.request(t, ctx, "fetch_agent_timeline_request", map[string]any{"requestId": "tail", "agentId": "agent_000", "limit": 1})
		m["relayTailUs"] = time.Since(start).Microseconds()
		if len(reply["entries"].([]any)) != 1 || reply["endCursor"].(map[string]any)["seq"] != float64(perfTimeline) {
			t.Fatal("relay tail mismatch")
		}
		client.close(t, ctx)
		perfCheck(t, f.relay.waitDataSocketClosed(ctx, "perf"))
	}) {
		t.FailNow()
	}
	return m
}
