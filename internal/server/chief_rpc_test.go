package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestChiefInventoryRPC(t *testing.T) {
	bridge, session, _, _ := newChiefCommandFixture(t)
	session.commands = []sdk.SlashCommand{
		{Name: "review", Description: "Review changes", Kind: "skill", Source: "skill", Scope: "project", Path: "/repo/skill"},
		{Name: "deploy", Description: "Deploy service", Kind: "command", Source: "extension"},
	}
	raw, _ := json.Marshal(map[string]any{"type": "chief.inventory.list.request", "requestId": "inv-1", "sessionKey": "telegram:1"})
	sink := &recordingSink{}
	bridge.hostServer(t).handleSessionMessage(context.Background(), sink, raw)
	resp := lastSessionPayload[struct {
		Commands []map[string]any `json:"commands"`
		Error    *string          `json:"error"`
	}](t, sink, "chief.inventory.list.response")
	if resp.Error != nil || len(resp.Commands) != 2 {
		t.Fatalf("inventory response = %+v", resp)
	}
	if resp.Commands[0]["scope"] != "project" || resp.Commands[0]["path"] != "/repo/skill" || resp.Commands[0]["kind"] != "skill" {
		t.Fatalf("inventory lost native metadata: %+v", resp.Commands[0])
	}
}

func writeChiefNativeSession(t *testing.T, dir, cwd, id, title string, modified time.Time) string {
	t.Helper()
	header, _ := json.Marshal(map[string]any{"type": "session", "id": id, "cwd": cwd, "timestamp": modified.Format(time.RFC3339Nano)})
	info, _ := json.Marshal(map[string]any{"type": "session_info", "name": title, "timestamp": modified.Format(time.RFC3339Nano)})
	message, _ := json.Marshal(map[string]any{"type": "message", "timestamp": modified.Format(time.RFC3339Nano), "message": map[string]any{"role": "user", "content": "hello"}})
	path := filepath.Join(dir, id+".jsonl")
	data := append(header, byte(10))
	data = append(data, info...)
	data = append(data, byte(10))
	data = append(data, message...)
	data = append(data, byte(10))
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestChiefNativeSessionRPC(t *testing.T) {
	home := t.TempDir()
	configureStubFactoryProvider(t, home, "pi", "")
	srv := newTestServer(t, home)
	bridge := newChiefBridge(srv)
	srv.chief = bridge
	main, err := bridge.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	side, err := bridge.createSideAgent("telegram:1", "Side session")
	if err != nil {
		t.Fatal(err)
	}
	archived, err := bridge.createSideAgent("telegram:2", "Archived session")
	if err != nil {
		t.Fatal(err)
	}
	sessionDir := t.TempDir()
	srv.piSessionDir = sessionDir
	now := time.Now().UTC()
	mainFile := writeChiefNativeSession(t, sessionDir, main.Cwd, "native-main", "Main history", now)
	sideFile := writeChiefNativeSession(t, sessionDir, side.Cwd, "native-side", "Side history", now)
	archivedFile := writeChiefNativeSession(t, sessionDir, archived.Cwd, "native-archived", "Old history", now.Add(-8*24*time.Hour))
	for rec, file := range map[*store.AgentRecord]string{main: mainFile, side: sideFile, archived: archivedFile} {
		rec.Persistence = &store.AgentPersistenceHandle{Provider: "pi", SessionID: file, NativeHandle: file}
		if rec.ID == archived.ID {
			ts := now.Add(-time.Hour).Format(time.RFC3339Nano)
			rec.ArchivedAt = &ts
		}
		if err := srv.store.UpsertAgent(*rec); err != nil {
			t.Fatal(err)
		}
	}
	if err := bridge.applyChiefPreference("telegram.defaultSessionKey", "telegram:1", func() error { return nil }); err != nil {
		t.Fatal(err)
	}

	raw, _ := json.Marshal(map[string]any{"type": "chief.session.list.request", "requestId": "sessions-1", "sessionKey": "telegram:1"})
	sink := &recordingSink{}
	srv.handleSessionMessage(context.Background(), sink, raw)
	list := lastSessionPayload[struct {
		Sessions      []map[string]any `json:"sessions"`
		ArchivedCount int              `json:"archivedCount"`
		Error         *string          `json:"error"`
	}](t, sink, "chief.session.list.response")
	if list.Error != nil || list.ArchivedCount != 1 || len(list.Sessions) != 2 {
		t.Fatalf("session list = %+v", list)
	}
	byID := map[string]map[string]any{}
	for _, session := range list.Sessions {
		byID[session["id"].(string)] = session
		if session["messageCount"] != float64(1) {
			t.Fatalf("message count missing: %+v", session)
		}
	}
	if byID["native-main"]["main"] != true || byID["native-side"]["active"] != true {
		t.Fatalf("main/active tags missing: %+v", byID)
	}

	raw, _ = json.Marshal(map[string]any{"type": "chief.session.manage.request", "requestId": "switch-1", "sessionKey": "telegram:1", "action": "switch", "target": "native-arch"})
	sink = &recordingSink{}
	srv.handleSessionMessage(context.Background(), sink, raw)
	switched := lastSessionPayload[map[string]any](t, sink, "chief.session.manage.response")
	if switched["error"] != nil || switched["sessionId"] != "native-archived" {
		t.Fatalf("switch response = %+v", switched)
	}
	updated, _ := srv.store.GetAgent(archived.ID)
	if updated.ArchivedAt != nil {
		t.Fatal("switch did not unarchive native-backed session")
	}

	raw, _ = json.Marshal(map[string]any{"type": "chief.session.manage.request", "requestId": "main-1", "sessionKey": "telegram:1", "action": "main"})
	sink = &recordingSink{}
	srv.handleSessionMessage(context.Background(), sink, raw)
	mainResp := lastSessionPayload[map[string]any](t, sink, "chief.session.manage.response")
	if mainResp["error"] != nil || mainResp["sessionId"] != "native-main" {
		t.Fatalf("main response = %+v", mainResp)
	}
}
