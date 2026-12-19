package pi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Set BYSPACE_TEST_PI_CLI to Pi's dist/cli.js to exercise real Pi RPC + extension behavior.
func TestPiSeedContextPersistsHiddenHandoffContext(t *testing.T) {
	cli := os.Getenv("BYSPACE_TEST_PI_CLI")
	if cli == "" {
		t.Skip("set BYSPACE_TEST_PI_CLI to exercise Pi RPC")
	}
	home := t.TempDir()
	agentDir := filepath.Join(home, "pi")
	cwd := filepath.Join(home, "workspace")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	requests := make(chan []map[string]any, 4)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []map[string]any `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad body", 400)
			return
		}
		requests <- body.Messages
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"local\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"ack\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer model.Close()
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "models.json"), []byte(fmt.Sprintf(`{"providers":{"fixture":{"baseUrl":%q,"api":"openai-completions","apiKey":"test","models":[{"id":"local"}]}}}`, model.URL+"/v1")), 0o600); err != nil {
		t.Fatal(err)
	}
	extPath, cleanup, err := WriteIntegrationExtension(ExtensionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	sessionFile := filepath.Join(home, "handoff.jsonl")
	sess, err := StartSession(LaunchOptions{
		Command:        "node",
		Args:           []string{cli, "--provider", "fixture"},
		Model:          "local",
		Cwd:            cwd,
		Session:        sessionFile,
		ExtensionPaths: []string{extPath},
		Env:            []string{"HOME=" + home, "USERPROFILE=" + home, "PI_CODING_AGENT_DIR=" + agentDir, "PI_SKIP_VERSION_CHECK=1", "PATH=" + os.Getenv("PATH")},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := sess.SeedContext(ctx, "HANDOFF BACKDROP: the ledger uses Postgres"); err != nil {
		t.Fatalf("SeedContext failed: %v", err)
	}
	if len(sess.Timeline()) != 0 {
		t.Fatalf("hidden handoff context leaked into timeline: %+v", sess.Timeline())
	}
	raw, err := os.ReadFile(sessionFile)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, `"customType":"byspace-handoff"`) || !strings.Contains(text, `"display":false`) || !strings.Contains(text, "HANDOFF BACKDROP") {
		t.Fatalf("session file missing hidden handoff context: %s", text)
	}
	if err := sess.Prompt(ctx, "Which database should I use?", nil); err != nil {
		t.Fatal(err)
	}
	if err := sess.WaitForFinish(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case messages := <-requests:
		encoded, _ := json.Marshal(messages)
		if !strings.Contains(string(encoded), "HANDOFF BACKDROP") {
			t.Fatalf("model request did not include handoff context: %s", encoded)
		}
		if !strings.Contains(string(encoded), "Which database should I use?") {
			t.Fatalf("model request missing user prompt: %s", encoded)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("model was not called")
	}
}

func TestPiCompactWithSummaryReturnsNativeCompactionSummary(t *testing.T) {
	cli := os.Getenv("BYSPACE_TEST_PI_CLI")
	if cli == "" {
		t.Skip("set BYSPACE_TEST_PI_CLI to exercise Pi RPC")
	}
	home := t.TempDir()
	agentDir := filepath.Join(home, "pi")
	cwd := filepath.Join(home, "workspace")
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"local\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"native compaction summary\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer model.Close()
	if err := os.WriteFile(filepath.Join(agentDir, "models.json"), []byte(fmt.Sprintf(`{"providers":{"fixture":{"baseUrl":%q,"api":"openai-completions","apiKey":"test","models":[{"id":"local"}]}}}`, model.URL+"/v1")), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "settings.json"), []byte(`{"compaction":{"keepRecentTokens":1}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	sess, err := StartSession(LaunchOptions{
		Command:        "node",
		Args:           []string{cli, "--provider", "fixture"},
		Model:          "local",
		Cwd:            cwd,
		Session:        filepath.Join(home, "compact.jsonl"),
		ExtensionPaths: []string{},
		Env:            []string{"HOME=" + home, "USERPROFILE=" + home, "PI_CODING_AGENT_DIR=" + agentDir, "PI_SKIP_VERSION_CHECK=1", "PATH=" + os.Getenv("PATH")},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := sess.Prompt(ctx, "Remember the ledger uses Postgres.", nil); err != nil {
		t.Fatal(err)
	}
	if err := sess.WaitForFinish(ctx); err != nil {
		t.Fatal(err)
	}
	summary, err := sess.CompactWithSummary(ctx, "focus on decisions")
	if err != nil || !strings.Contains(summary, "native compaction summary") {
		t.Fatalf("CompactWithSummary = %q, err = %v", summary, err)
	}
	if got := sess.LastCompactionSummary(); !strings.Contains(got, "native compaction summary") {
		t.Fatalf("LastCompactionSummary = %q", got)
	}
}
