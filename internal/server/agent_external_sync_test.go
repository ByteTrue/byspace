package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

func overwritePiSessionRows(t *testing.T, path, cwd string, texts []string) {
	t.Helper()
	rows := []string{`{"type":"session","version":3,"id":"sess-ext","cwd":` + string(mustJSONServer(t, cwd)) + `,"timestamp":"2026-12-19T00:00:00Z"}`}
	parent := ""
	for i, text := range texts {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		id := "m" + string(rune('1'+i))
		row := map[string]any{
			"type": "message", "id": id, "parentId": parent, "timestamp": "2026-12-19T00:00:0" + string(rune('1'+i)) + "Z",
			"message": map[string]any{"role": role, "content": []map[string]any{{"type": "text", "text": text}}},
		}
		if parent == "" {
			row["parentId"] = nil
		}
		encoded, _ := json.Marshal(row)
		rows = append(rows, string(encoded))
		parent = id
	}
	if err := os.WriteFile(path, []byte(strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writePiSessionRows(t *testing.T, path, cwd string, texts []string) {
	t.Helper()
	var existingTexts []string
	if raw, err := os.ReadFile(path); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var rec struct {
				Type    string `json:"type"`
				Message struct {
					Content []struct {
						Text string `json:"text"`
					} `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal([]byte(line), &rec) == nil && rec.Type == "message" && len(rec.Message.Content) > 0 {
				existingTexts = append(existingTexts, rec.Message.Content[0].Text)
			}
		}
	}
	overwritePiSessionRows(t, path, cwd, append(existingTexts, texts...))
}

func newExternalSyncServer(t *testing.T) (*Server, *[]*idleStubSession) {
	t.Helper()
	srv := newStubFactoryTestServer(t, "pi", "")
	var mu sync.Mutex
	var sessions []*idleStubSession
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
		sess := &idleStubSession{}
		mu.Lock()
		sessions = append(sessions, sess)
		mu.Unlock()
		return sess, nil
	}
	return srv, &sessions
}

func seedExternalAgent(t *testing.T, srv *Server, cwd, sessionFile string) {
	t.Helper()
	ws := idleTestWorkspace(t, srv, cwd)
	rec := store.AgentRecord{
		ID: "agt-ext", Provider: "pi", Cwd: cwd, WorkspaceID: ws.WorkspaceID, LastStatus: "idle",
		Persistence: &store.AgentPersistenceHandle{Provider: "pi", SessionID: sessionFile, NativeHandle: sessionFile},
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.ensureAgentLoaded(rec.ID); err != nil {
		t.Fatal(err)
	}
}

func TestPiRuntimeReloadsExternallyAppendedSessionOnTimelineFetch(t *testing.T) {
	cwd := t.TempDir()
	sessionFile := filepath.Join(cwd, "session.jsonl")
	writePiSessionRows(t, sessionFile, cwd, []string{"before", "before reply"})
	srv, sessions := newExternalSyncServer(t)
	defer srv.Close()
	seedExternalAgent(t, srv, cwd, sessionFile)

	first := (*sessions)[0]
	if got := len(first.Timeline()); got != 2 {
		t.Fatalf("seeded timeline = %d, want 2", got)
	}
	// A fetch with no external change must not restart the runtime.
	noChangeSink := &recordingSink{}
	noChangeReq, _ := json.Marshal(map[string]any{"requestId": "tl-same", "agentId": "agt-ext", "direction": "tail"})
	srv.handleFetchAgentTimeline(context.Background(), noChangeSink, noChangeReq)
	if len(*sessions) != 1 {
		t.Fatalf("unchanged timeline fetch restarted the runtime: %d sessions", len(*sessions))
	}
	writePiSessionRows(t, sessionFile, cwd, []string{"from terminal", "terminal reply"})
	if !strings.Contains(string(mustReadFileServer(t, sessionFile)), "from terminal") {
		t.Fatal("external append did not reach the session file")
	}

	sink := &recordingSink{}
	req, _ := json.Marshal(map[string]any{"requestId": "tl", "agentId": "agt-ext", "direction": "tail"})
	srv.handleFetchAgentTimeline(context.Background(), sink, req)
	if len(sink.texts) == 0 {
		t.Fatal("timeline fetch produced no response")
	}
	var envelope struct {
		Type    string `json:"type"`
		Message struct {
			Type    string `json:"type"`
			Payload struct {
				Entries []struct {
					Item sdk.TimelineItem `json:"item"`
				} `json:"entries"`
				Error any `json:"error"`
			} `json:"payload"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(sink.texts[len(sink.texts)-1]), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Message.Payload.Error != nil {
		t.Fatalf("timeline fetch error: %v", envelope.Message.Payload.Error)
	}
	var texts []string
	for _, entry := range envelope.Message.Payload.Entries {
		if entry.Item.Type == "user_message" || entry.Item.Type == "assistant_message" {
			texts = append(texts, entry.Item.Text)
		}
	}
	if len(texts) != 4 || texts[2] != "from terminal" || texts[3] != "terminal reply" {
		t.Fatalf("timeline after external append = %v, want 4 rows including terminal turn", texts)
	}
	if len(*sessions) != 2 {
		t.Fatalf("runtime was not reloaded from disk: %d sessions", len(*sessions))
	}
	// The reload establishes a new baseline; a second fetch does not reload again.
	srv.handleFetchAgentTimeline(context.Background(), &recordingSink{}, noChangeReq)
	if len(*sessions) != 2 {
		t.Fatalf("second timeline fetch restarted the runtime again: %d sessions", len(*sessions))
	}
}

func TestReloadPiRuntimeFromDiskDoesNotReseedStaleTimeline(t *testing.T) {
	cwd := t.TempDir()
	sessionFile := filepath.Join(cwd, "session.jsonl")
	writePiSessionRows(t, sessionFile, cwd, []string{"before", "before reply"})
	srv, sessions := newExternalSyncServer(t)
	defer srv.Close()
	seedExternalAgent(t, srv, cwd, sessionFile)
	oldMP := srv.agents["agt-ext"]
	oldSession := (*sessions)[0]
	writePiSessionRows(t, sessionFile, cwd, []string{"terminal only", "terminal reply"})

	reloaded, err := srv.reloadPiRuntimeFromDisk(context.Background(), oldMP)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded == oldMP || oldSession.closeCount() != 1 {
		t.Fatalf("reload did not replace the old runtime: reloaded=%p old=%p closes=%d", reloaded, oldMP, oldSession.closeCount())
	}
	rows := reloaded.session.Timeline()
	if len(rows) != 4 || rows[2].Item.Text != "terminal only" {
		t.Fatalf("reloaded timeline rows = %d (%+v), want 4 with terminal turn", len(rows), rows)
	}
}

func mustReadFileServer(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestTimelineExtendsPrefix(t *testing.T) {
	row := func(text string) sdk.TimelineEntry {
		return sdk.TimelineEntry{Item: sdk.TimelineItem{Type: "user_message", Text: text}}
	}
	old := []sdk.TimelineEntry{row("a"), row("b")}
	if !timelineExtends(old, append(append([]sdk.TimelineEntry{}, old...), row("c"))) {
		t.Fatal("prefix extension was not recognized")
	}
	if timelineExtends(old, []sdk.TimelineEntry{row("a"), row("changed")}) {
		t.Fatal("diverged timeline was treated as an extension")
	}
}

func TestPiRuntimeReloadsExternallyBeforeWebPrompt(t *testing.T) {
	cwd := t.TempDir()
	sessionFile := filepath.Join(cwd, "session.jsonl")
	writePiSessionRows(t, sessionFile, cwd, []string{"before", "before reply"})
	srv, sessions := newExternalSyncServer(t)
	defer srv.Close()
	seedExternalAgent(t, srv, cwd, sessionFile)
	oldMP := srv.agents["agt-ext"]
	writePiSessionRows(t, sessionFile, cwd, []string{"terminal only", "terminal reply"})

	sink := &recordingSink{}
	req, _ := json.Marshal(map[string]any{
		"requestId": "send-ext", "agentId": "agt-ext", "text": "next web question", "messageId": "msg-next",
	})
	srv.handleSendAgentMessage(context.Background(), sink, req)
	if len(sink.texts) == 0 {
		t.Fatal("send produced no response")
	}
	var envelope struct {
		Type    string `json:"type"`
		Message struct {
			Type    string `json:"type"`
			Payload struct {
				Accepted bool `json:"accepted"`
				Error    any  `json:"error"`
			} `json:"payload"`
		} `json:"message"`
	}
	for _, text := range sink.texts {
		_ = json.Unmarshal([]byte(text), &envelope)
		if envelope.Message.Type == "agent.message.send.response" {
			if !envelope.Message.Payload.Accepted {
				t.Fatalf("send rejected after external edit: %+v", envelope.Message.Payload)
			}
			goto responded
		}
	}
	t.Fatal("missing agent.message.send.response")
responded:
	if len(*sessions) < 2 || srv.agents["agt-ext"] == oldMP {
		t.Fatal("prompt did not reload the externally modified runtime")
	}
	if prompted := (*sessions)[len(*sessions)-1].promptedTexts(); len(prompted) != 1 || prompted[0] != "next web question" {
		t.Fatalf("new runtime prompts = %v", prompted)
	}
}

func TestRefreshAgentRequestReloadsExternalPiSession(t *testing.T) {
	cwd := t.TempDir()
	sessionFile := filepath.Join(cwd, "session.jsonl")
	writePiSessionRows(t, sessionFile, cwd, []string{"before", "before reply"})
	srv, sessions := newExternalSyncServer(t)
	defer srv.Close()
	seedExternalAgent(t, srv, cwd, sessionFile)
	writePiSessionRows(t, sessionFile, cwd, []string{"terminal only", "terminal reply"})

	sink := &recordingSink{}
	raw, _ := json.Marshal(map[string]any{"requestId": "refresh-ext", "agentId": "agt-ext"})
	srv.handleAgentParityOps(context.Background(), sink, "agent.refresh.request", raw)
	if len(sink.texts) == 0 {
		t.Fatal("refresh produced no response")
	}
	payload := decodeSinkStatus(t, sink.texts[len(sink.texts)-1])
	if payload["status"] != "agent_refreshed" || payload["timelineSize"] != float64(4) {
		t.Fatalf("refresh response = %+v", payload)
	}
	if len(*sessions) != 2 {
		t.Fatalf("refresh did not reload the runtime: %d sessions", len(*sessions))
	}
}

func TestReloadPiRuntimeBlocksReplacementWhenCloseFails(t *testing.T) {
	cwd := t.TempDir()
	sessionFile := filepath.Join(cwd, "session.jsonl")
	writePiSessionRows(t, sessionFile, cwd, []string{"before", "before reply"})
	srv, sessions := newExternalSyncServer(t)
	defer srv.Close()
	seedExternalAgent(t, srv, cwd, sessionFile)
	oldMP := srv.agents["agt-ext"]
	oldSession := (*sessions)[0]
	oldSession.mu.Lock()
	oldSession.closeErr = errors.New("provider refused to close")
	oldSession.mu.Unlock()

	if _, err := srv.reloadPiRuntimeFromDisk(context.Background(), oldMP); err == nil {
		t.Fatal("reload succeeded after close failure")
	}
	if len(*sessions) != 1 || srv.agents["agt-ext"] != oldMP {
		t.Fatalf("close failure did not retain the old runtime: sessions=%d registered=%p old=%p", len(*sessions), srv.agents["agt-ext"], oldMP)
	}
	if oldMP.closing.Load() {
		t.Fatal("retained runtime was left marked closing")
	}
}

func TestPiRuntimeReloadBroadcastsReplacementForDivergedTimeline(t *testing.T) {
	cwd := t.TempDir()
	sessionFile := filepath.Join(cwd, "session.jsonl")
	writePiSessionRows(t, sessionFile, cwd, []string{"before", "before reply"})
	srv, _ := newExternalSyncServer(t)
	defer srv.Close()
	seedExternalAgent(t, srv, cwd, sessionFile)
	overwritePiSessionRows(t, sessionFile, cwd, []string{"different start", "different reply"})
	client := &recordingSink{}
	srv.mu.Lock()
	srv.connections[client] = true
	srv.mu.Unlock()
	defer func() {
		srv.mu.Lock()
		delete(srv.connections, client)
		srv.mu.Unlock()
	}()

	reloaded, err := srv.reloadPiRuntimeFromDisk(context.Background(), srv.agents["agt-ext"])
	if err != nil {
		t.Fatal(err)
	}
	rows := reloaded.session.Timeline()
	if len(rows) != 2 || rows[0].Item.Text != "different start" || rows[1].Item.Text != "different reply" {
		t.Fatalf("diverged reload timeline = %+v", rows)
	}
	client.mu.Lock()
	frames := append([]string(nil), client.texts...)
	client.mu.Unlock()
	replacementSeen := false
	for _, frame := range frames {
		if strings.Contains(frame, `"agent.timeline.replacement"`) && strings.Contains(frame, "agt-ext") {
			replacementSeen = true
		}
	}
	if !replacementSeen {
		t.Fatalf("diverged reload did not broadcast replacement: %v", frames)
	}
}

func TestRefreshPiSessionPersistsNewlyReportedFileBeforeRelaunch(t *testing.T) {
	srv := newStubFactoryTestServer(t, "pi", "")
	rec := coldAgent(t, srv, "pi-fresh-file", "pi")
	peer := &syncStateSession{ManagedSession: &idleStubSession{}}
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) { return peer, nil }
	if _, err := srv.ensureAgentLoaded(rec.ID); err != nil {
		t.Fatal(err)
	}
	srv.agentPersistence.Wait()
	file := filepath.Join(rec.Cwd, "session.jsonl")
	writePiSessionRows(t, file, rec.Cwd, []string{"before refresh"})
	peer.state = &sdk.SessionState{SessionID: "sess-ext", SessionFile: file}
	var resumed string
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		resumed = cfg.SessionHandle
		return &idleStubSession{}, nil
	}
	sink := &recordingSink{}
	srv.handleAgentParityOps(t.Context(), sink, "agent.refresh.request", request(t, map[string]any{"agentId": rec.ID, "requestId": "refresh-file"}))
	if p := responsePayload(t, sink); p["status"] != "agent_refreshed" || resumed != file {
		t.Fatalf("refresh lost the first session file: handle=%q response=%v", resumed, p)
	}
	saved, err := srv.store.GetAgent(rec.ID)
	if err != nil || saved == nil || saved.Persistence == nil || saved.Persistence.SessionID != "sess-ext" || nativeSessionHandle(*saved) != file {
		t.Fatalf("session file not durable after refresh: %+v err=%v", saved, err)
	}
}

func TestRecordWithPiSessionStateFillsMissingPersistence(t *testing.T) {
	rec := store.AgentRecord{ID: "agt-ext", Provider: "pi"}
	updated := recordWithPiSessionState(rec, &sdk.SessionState{SessionID: "sess-1", SessionFile: "/tmp/session.jsonl"})
	if updated.Persistence == nil || updated.Persistence.SessionID != "sess-1" || stringifyHandle(updated.Persistence.NativeHandle) != "/tmp/session.jsonl" {
		t.Fatalf("persistence = %+v", updated.Persistence)
	}
}
