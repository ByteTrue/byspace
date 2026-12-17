package chief

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionHistoryTranscriptErrors(t *testing.T) {
	ws := t.TempDir()
	if _, err := EnsureWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	search := func(t *testing.T, rows string, nodeArgs ...string) (string, error) {
		t.Helper()
		dir := t.TempDir()
		if rows != "" {
			writeWorkspaceFile(t, dir, "session.jsonl", rows)
		}
		session := filepath.Join(dir, "session.jsonl")
		args := append(nodeArgs, ".agents/skills/session-history/history.mjs", "search", "topic")
		cmd := exec.CommandContext(t.Context(), "node", args...)
		cmd.Dir = ws
		cmd.Env = append(os.Environ(), "PI_SESSION_ID=example", "PI_SESSION_FILE="+session)
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}

	const header = `{"type":"session","id":"example"}` + "\n"
	const lookup = `{"type":"message","id":"b","parentId":"a","message":{"role":"user","content":"Find topic"}}`
	for _, tc := range []struct{ name, rows string }{
		{"missing file", ""},
		{"truncated JSON", header + `{"type":`},
		{"null entry", header + `null`},
		{"missing message", header + `{"type":"message","id":"a"}`},
		{"invalid content", header + `{"type":"message","id":"a","message":{"role":"assistant","content":{}}}` + "\n" + lookup},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := search(t, tc.rows)
			if err != nil || out != "Original Pi transcript unavailable. Cannot verify wording." {
				t.Fatalf("expected an unavailable transcript, got %v, %s", err, out)
			}
		})
	}

	t.Run("review drafts are separate from the user's words", func(t *testing.T) {
		rows := header + strings.Join([]string{
			`{"type":"message","id":"r","message":{"role":"user","content":"<byspace-system>\n[Internal review]\ntopic follow-up\n</byspace-system>"}}`,
			`{"type":"message","id":"d","parentId":"r","message":{"role":"assistant","content":"topic draft"}}`,
			`{"type":"message","id":"a","parentId":"d","message":{"role":"user","content":"topic INBOX_OK"}}`,
			lookup,
		}, "\n")
		out, err := search(t, rows)
		if err != nil || !strings.Contains(out, "topic INBOX_OK") || strings.Contains(out, "draft") || strings.Contains(out, "follow-up") {
			t.Fatalf("wrong recall: %v, %s", err, out)
		}
	})

	t.Run("published review is searchable as an assistant reply", func(t *testing.T) {
		rows := header + strings.Join([]string{
			`{"type":"message","id":"r","message":{"role":"user","content":"<byspace-system>\n[Internal review]\ntopic follow-up\n</byspace-system>"}}`,
			`{"type":"message","id":"d","parentId":"r","message":{"role":"assistant","content":"topic draft"}}`,
			`{"type":"custom_message","id":"x","parentId":"d","customType":"other","content":"topic metadata"}`,
			`{"type":"custom_message","id":"a","parentId":"x","customType":"byspace-notification","display":true,"content":"topic verified"}`,
			lookup,
		}, "\n")
		out, err := search(t, rows)
		var reply struct {
			Hits []struct{ ID, Role, Branch, Text string }
		}
		if err != nil || json.Unmarshal([]byte(out), &reply) != nil || len(reply.Hits) != 1 {
			t.Fatalf("search results: %v, %s", err, out)
		}
		if got := reply.Hits[0]; got.ID != "a" || got.Role != "assistant" || got.Branch != "active" || got.Text != "topic verified" {
			t.Fatalf("wrong delivery: %+v", got)
		}
	})

	t.Run("separate statements preserve exact source", func(t *testing.T) {
		const original = "topic 每月寄纸质账单。仅本次先选邮件，另一个候选是短信。"
		rows := header + `{"type":"message","id":"a","message":{"role":"user","content":"` + original + `"}}` + "\n" + lookup
		out, err := search(t, rows)
		var result struct {
			Messages []struct {
				ID, Text   string
				Statements []string
			}
		}
		if err != nil || json.Unmarshal([]byte(out), &result) != nil || len(result.Messages) != 1 {
			t.Fatalf("read original: %v, %s", err, out)
		}
		got := result.Messages[0]
		if got.ID != "a" || got.Text != original || len(got.Statements) != 2 || got.Statements[0] != "topic 每月寄纸质账单。" || strings.Join(got.Statements, "") != original {
			t.Fatalf("independent clauses missing or original changed: %+v", got)
		}
	})

	t.Run("unexpected parser failure", func(t *testing.T) {
		const preload = `data:text/javascript,JSON.parse = () => { throw new TypeError("parser failure") }`
		out, err := search(t, header, "--import", preload)
		if err == nil || !strings.Contains(out, "TypeError: parser failure") {
			t.Fatalf("expected the original error, got %v, %s", err, out)
		}
	})
}
