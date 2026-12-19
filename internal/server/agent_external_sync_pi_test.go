package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Set BYSPACE_TEST_PI_CLI to Pi's dist/cli.js. A second, real Pi process continues the same
// session file like a terminal; the daemon must reload it instead of erroring or serving stale rows.
func TestPiExternalTerminalContinuationReloadsOnFetch(t *testing.T) {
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
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []map[string]any `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad request", 400)
			return
		}
		encoded, _ := json.Marshal(body.Messages)
		reply := "Web reply."
		if strings.Contains(string(encoded), "From the terminal") {
			reply = "Terminal reply."
		}
		mu.Lock()
		defer mu.Unlock()
		data, _ := json.Marshal(map[string]any{"id": "local", "choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": reply}, "finish_reason": "stop"}}})
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", data)
	}))
	defer model.Close()
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(fmt.Sprintf(`{"providers":{"fixture":{"baseUrl":"%s/v1","api":"openai-completions","apiKey":"fixture","models":[{"id":"local","contextWindow":128000,"maxTokens":32000}]}}}`, model.URL)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"defaultProvider":"fixture","defaultModel":"local"}`), 0o600); err != nil {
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
	sessionFile := stringifyHandle(mp.recordSnapshot().Persistence.NativeHandle)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := mp.session.Prompt(ctx, "Web prompt.", nil); err != nil {
		t.Fatal(err)
	}
	if err := mp.session.WaitForFinish(ctx); err != nil {
		t.Fatal(err)
	}

	cmd := exec.CommandContext(ctx, "node", cli, "--provider", "fixture", "--model", "local", "--session", sessionFile, "--print", "From the terminal")
	cmd.Env = append(os.Environ(), "HOME="+dir, "USERPROFILE="+dir, "PI_CODING_AGENT_DIR="+dir, "PI_OFFLINE=1", "NO_PROXY=127.0.0.1,localhost")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("external Pi failed: %v\n%s", err, out)
	}

	sink := &recordingSink{}
	req, _ := json.Marshal(map[string]any{"requestId": "tl-ext", "agentId": main.ID, "direction": "tail"})
	srv.handleFetchAgentTimeline(ctx, sink, req)
	if len(sink.texts) == 0 {
		t.Fatal("timeline fetch produced no response")
	}
	var envelope struct {
		Type    string `json:"type"`
		Message struct {
			Type    string `json:"type"`
			Payload struct {
				Entries []struct {
					Item struct {
						Type string `json:"type"`
						Text string `json:"text"`
					} `json:"item"`
				} `json:"entries"`
				Error any `json:"error"`
			} `json:"payload"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(sink.texts[len(sink.texts)-1]), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Message.Payload.Error != nil {
		t.Fatalf("timeline fetch returned error: %v", envelope.Message.Payload.Error)
	}
	var texts []string
	for _, entry := range envelope.Message.Payload.Entries {
		if entry.Item.Type == "user_message" || entry.Item.Type == "assistant_message" {
			texts = append(texts, entry.Item.Text)
		}
	}
	joined := strings.Join(texts, "\n")
	if !strings.Contains(joined, "From the terminal") || !strings.Contains(joined, "Terminal reply.") {
		t.Fatalf("timeline did not show terminal continuation: %v", texts)
	}
	if !strings.Contains(joined, "Web prompt.") || !strings.Contains(joined, "Web reply.") {
		t.Fatalf("timeline lost web turn: %v", texts)
	}
	srv.mu.Lock()
	current := srv.agents[main.ID]
	srv.mu.Unlock()
	if current == mp || current == nil {
		t.Fatal("daemon did not reload the externally modified runtime from disk")
	}
}
