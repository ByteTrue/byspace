package server

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestChiefSessionHistory(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	srv.chief = newChiefBridge(srv)
	srv.chief.Start()
	defer srv.chief.Close()

	workspace := filepath.Join(srv.homeDir, "chief")
	region := readChiefContextRegion(t, workspace)
	if !strings.Contains(region, "session-history/SKILL.md") {
		t.Fatal("Chief has no workspace skill for finding the original Pi message after compaction")
	}

	t.Run("long assistant answer", func(t *testing.T) {
		if _, err := exec.LookPath("node"); err != nil {
			t.Skip("session-history uses Node from Pi's runtime")
		}
		answer := "A" + strings.Repeat("🌒", 6000) + "Orion: 1. Friday 2. Saturday"
		session := filepath.Join(t.TempDir(), "session.jsonl")
		rows := fmt.Sprintf(`{"type":"session","id":"example"}
{"type":"message","id":"a","parentId":null,"message":{"role":"assistant","content":[{"type":"thinking","thinking":"Orion"},{"type":"text","text":%q}]}}
{"type":"message","id":"b","parentId":"a","message":{"role":"user","content":"Choose the second."}}
{"type":"message","id":"c","parentId":"b","message":{"role":"user","content":"What were the Orion options?"}}
`, answer)
		if err := os.WriteFile(session, []byte(rows), 0600); err != nil {
			t.Fatal(err)
		}
		run := func(command, arg string, result any) {
			t.Helper()
			cmd := exec.CommandContext(t.Context(), "node", ".agents/skills/session-history/history.mjs", command, arg)
			cmd.Dir = workspace
			cmd.Env = append(os.Environ(), "PI_SESSION_ID=example", "PI_SESSION_FILE="+session)
			out, err := cmd.CombinedOutput()
			if err == nil {
				err = json.Unmarshal(out, result)
			}
			if err != nil {
				t.Fatalf("%s %s: %v, %s", command, arg, err, out)
			}
		}
		type message struct{ ID, Role, Text string }
		var result struct{ Hits []message }
		run("search", "Orion", &result)
		hits := result.Hits
		if len(hits) != 1 || hits[0].Role != "assistant" || !strings.Contains(hits[0].Text, "Orion") {
			t.Fatalf("expected a snippet around the original match: %+v", hits)
		}
		var got strings.Builder
		pages := 0
		for cursor := hits[0].ID; cursor != ""; {
			var page struct {
				Messages []message
				Next     string
			}
			run("read", cursor, &page)
			pages++
			if pages > 10 {
				t.Fatal("pagination did not terminate")
			}
			for _, msg := range page.Messages {
				got.WriteString(msg.Text)
			}
			cursor = page.Next
		}
		if pages < 2 || got.String() != answer+"Choose the second." {
			t.Fatalf("lost, repeated or unbounded text in %d pages", pages)
		}
	})

	if cli := os.Getenv("CHIEF_TEST_PI_JS"); cli != "" {
		cmd := exec.CommandContext(t.Context(), "python", "-I", "testdata/chief_session_history.py", "--pi", cli, workspace)
		out, err := cmd.CombinedOutput()
		t.Logf("%s", out)
		if err != nil {
			t.Fatal(err)
		}
	}
}
