package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/chief"
)

// Set BYSPACE_TEST_PI_CLI to Pi's dist/cli.js to exercise a real handoff through Pi RPC and the
// integration extension. Only the OpenAI-compatible model is scripted.
func TestChiefPiManualHandoffEndToEnd(t *testing.T) {
	cli := os.Getenv("BYSPACE_TEST_PI_CLI")
	if cli == "" {
		t.Skip("set BYSPACE_TEST_PI_CLI to exercise Pi RPC")
	}
	dir := t.TempDir()
	for _, k := range []string{"HOME", "USERPROFILE", "TMP", "TEMP", "TMPDIR", "PI_CODING_AGENT_DIR"} {
		t.Setenv(k, dir)
	}
	t.Setenv("PI_OFFLINE", "1")
	t.Setenv("BYSPACE_PI_EXTENSION_PATH", "")
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "")
	var mu sync.Mutex
	var requests []string
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad request", 400)
			return
		}
		encoded, _ := json.Marshal(body["messages"])
		text := string(encoded)
		mu.Lock()
		requestIndex := len(requests)
		requests = append(requests, text)
		mu.Unlock()
		reply := "HANDOFF_SUMMARY: the ledger uses Postgres."
		switch {
		case strings.Contains(text, "What database did we choose"):
			reply = "Postgres."
		case requestIndex == 0:
			reply = "Understood; Postgres it is."
		}
		data, _ := json.Marshal(map[string]any{"id": "local", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": reply}, "finish_reason": "stop"}}})
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", data)
	}))
	defer model.Close()
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(fmt.Sprintf(`{"providers":{"fixture":{"baseUrl":"%s/v1","api":"openai-completions","apiKey":"fixture","models":[{"id":"local","contextWindow":128000,"maxTokens":32000}]}}}`, model.URL)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"defaultProvider":"fixture","defaultModel":"local","compaction":{"keepRecentTokens":1}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := newTestServer(t, filepath.Join(dir, "byspace"))
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{
		"providers": map[string]any{"pi": map[string]any{"command": []any{"node", cli}}},
		"chief":     map[string]any{"provider": "pi", "model": "fixture/local"},
	}); err != nil {
		t.Fatal(err)
	}
	srv.chief.Start()
	srv.chief.archiveRunner = func(string) (string, error) { return chief.NothingCheckpoint, nil }

	main, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	mp, err := srv.chief.loadMainSession()
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.syncPiPersistenceChecked(mp); err != nil {
		t.Fatal(err)
	}
	oldHandle := stringifyHandle(mp.recordSnapshot().Persistence.NativeHandle)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := mp.session.Prompt(ctx, "We chose Postgres for the ledger.", nil); err != nil {
		t.Fatal(err)
	}
	if err := mp.session.WaitForFinish(ctx); err != nil {
		t.Fatal(err)
	}

	result, err := srv.chief.HandoffSession(ctx, chief.MainSessionKey, "keep the database decision")
	if err != nil {
		t.Fatalf("real Pi handoff failed: %v", err)
	}
	if result.AgentID != main.ID || result.NewSessionFile == "" || result.NewSessionFile == oldHandle {
		t.Fatalf("handoff result = %+v, old handle = %q", result, oldHandle)
	}
	updated, err := srv.store.GetAgent(main.ID)
	if err != nil || updated == nil || updated.Persistence == nil {
		t.Fatalf("updated agent unavailable: %+v, %v", updated, err)
	}
	if stringifyHandle(updated.Persistence.NativeHandle) != result.NewSessionFile {
		t.Fatalf("persistence = %+v, want %q", updated.Persistence, result.NewSessionFile)
	}
	if _, statErr := os.Stat(oldHandle); statErr != nil {
		t.Fatalf("old raw session was not preserved: %v", statErr)
	}
	mp2, err := srv.chief.loadMainSession()
	if err != nil {
		t.Fatal(err)
	}
	if err := mp2.session.Prompt(ctx, "What database did we choose?", nil); err != nil {
		t.Fatal(err)
	}
	if err := mp2.session.WaitForFinish(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	captured := append([]string(nil), requests...)
	mu.Unlock()
	last := captured[len(captured)-1]
	if !strings.Contains(last, "HANDOFF_SUMMARY: the ledger uses Postgres.") {
		t.Fatalf("next session's model request lost the native handoff summary:\n%s", last)
	}
	if !strings.Contains(last, "What database did we choose") {
		t.Fatalf("next session request missing user prompt:\n%s", last)
	}
	logRaw, err := os.ReadFile(filepath.Join(srv.chief.workspaceDir(), "memory", "handoffs.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var logged chiefHandoffLogEntry
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(logRaw))), &logged); err != nil || logged.NewSessionFile != result.NewSessionFile {
		t.Fatalf("handoff log missing new session: %v %s", err, logRaw)
	}
}
