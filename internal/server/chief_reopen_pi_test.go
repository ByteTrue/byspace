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
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/pi"
)

// Set BYSPACE_TEST_PI_CLI to Pi's absolute dist/cli.js path. Only the OpenAI-compatible
// model is a fixture. Pi reads the workspace and resumes the same local session each time.
func TestChiefReopenPi(t *testing.T) {
	cli := os.Getenv("BYSPACE_TEST_PI_CLI")
	if cli == "" {
		t.Skip("set BYSPACE_TEST_PI_CLI to run with a local Pi installation")
	}
	home := t.TempDir()
	ws := filepath.Join(home, "chief")
	agentDir := filepath.Join(home, "pi")
	type message struct {
		Role    string
		Content json.RawMessage
	}
	requests := make(chan []message, 1)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Messages []message }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Messages) == 0 {
			http.Error(w, "missing messages", 400)
			return
		}
		select {
		case requests <- body.Messages:
		default:
			http.Error(w, "unexpected request", 400)
			return
		}
		reply := "ack"
		current := string(body.Messages[len(body.Messages)-1].Content)
		if strings.Contains(current, "Reply exactly: MIST-731.") && strings.Contains(current, "Oslo") {
			reply = "MIST-731"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"id\":\"local\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":%q},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", reply)
	}))
	defer model.Close()
	writeRepoFile(t, agentDir, "models.json", fmt.Sprintf(`{"providers":{"fixture":{"baseUrl":%q,"api":"openai-completions","apiKey":"test","models":[{"id":"local"}]}}}`, model.URL+"/v1"))
	for i, prompt := range []string{"hello", "check units", "/skill:weather Oslo"} {
		openChiefWorkspace(t, home)
		s, err := pi.StartSession(pi.LaunchOptions{
			Command: "node",
			Args:    []string{cli, "--no-extensions", "--provider", "fixture"},
			Model:   "local",
			Cwd:     ws,
			Session: filepath.Join(home, "main.jsonl"),
			Env:     []string{"HOME=" + home, "USERPROFILE=" + home, "PI_CODING_AGENT_DIR=" + agentDir, "PI_SKIP_VERSION_CHECK=1", "PATH=" + os.Getenv("PATH")},
		})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		if err = s.Prompt(ctx, prompt, nil); err == nil {
			err = s.WaitForFinish(ctx)
		}
		cancel()
		s.Close()
		if err != nil {
			t.Fatalf("%s: %v", prompt, err)
		}
		select {
		case messages := <-requests:
			if len(messages) < 2 || messages[0].Role != "system" || messages[len(messages)-1].Role != "user" {
				t.Fatalf("%s: missing system or user message", prompt)
			}
			system := string(messages[0].Content)
			current := string(messages[len(messages)-1].Content)
			once := []string{"Solve by doing", "# Tool Usage Notes"}
			absent := []string{"# User Profile", "# Long-term Memory", "Reference only: fern.", "MIST-731"}
			if i == 0 {
				if !strings.Contains(system, "Get current weather and forecasts.") {
					t.Fatal("initial weather skill missing")
				}
				absent = append(absent, "Prefer SI units.", "Local forecast.")
			} else {
				if len(messages) < 4 || !strings.Contains(string(messages[1].Content), "hello") {
					t.Fatal("lost the first turn after reopening")
				}
				once = append(once, "Prefer SI units.", "Project: Atlas.", "Keep examples short.", "Preserve local notes.")
				absent = append(absent, "Get current weather and forecasts.")
				if !strings.Contains(system, "Local forecast.") {
					t.Fatal("custom weather skill missing")
				}
			}
			for _, value := range once {
				if strings.Count(system, value) != 1 {
					t.Errorf("%s: expected %q once in standing instructions", prompt, value)
				}
			}
			for _, value := range absent {
				if strings.Contains(system, value) {
					t.Errorf("%s: unexpected standing instruction %q", prompt, value)
				}
			}
			t.Logf("%s: messages=%d, example=%d, local description=%d, missing dependency description=%d, reply=%q", prompt, len(messages), strings.Count(system, "Add project-specific instructions here"), strings.Count(system, "Local forecast."), strings.Count(system, "Missing tool."), s.LastAssistantText())
			if i == 2 {
				skillPath, _ := json.Marshal(filepath.Join(ws, ".agents", "skills", "weather", "SKILL.md"))
				if !strings.Contains(current, strings.Trim(string(skillPath), "\"")) || strings.Count(current, "MIST-731") != 1 || s.LastAssistantText() != "MIST-731" {
					t.Fatalf("wrong weather result: %q from %s", s.LastAssistantText(), current)
				}
			}
		default:
			t.Fatal("Pi did not contact the local model")
		}
		if i == 0 {
			customizeChiefWorkspace(t, ws)
		}

	}
}
