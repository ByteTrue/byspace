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

	t.Run("checkpoint context stays out of history search", func(t *testing.T) {
		rows := header + strings.Join([]string{
			`{"type":"message","id":"u","message":{"role":"user","content":"Find topic\n\n<byspace-system>\n[BySpace archived Chief checkpoint context. This is background only.]\nPrivate checkpoint secret\n</byspace-system>"}}`,
			`{"type":"message","id":"a","parentId":"u","message":{"role":"assistant","content":"topic found"}}`,
			lookup,
		}, "\n")
		out, err := search(t, rows)
		if err != nil || !strings.Contains(out, "Find topic") || strings.Contains(out, "Private checkpoint secret") {
			t.Fatalf("checkpoint context leaked into source history: %v, %s", err, out)
		}
	})

	t.Run("frequency evidence is attributed to the user and never overrides the original", func(t *testing.T) {
		const original = "topic 每月寄纸质账单。仅本次先选邮件。"
		rows := header + strings.Join([]string{
			`{"type":"message","id":"u1","message":{"role":"user","content":"` + original + `"}}`,
			`{"type":"message","id":"u2","parentId":"u1","message":{"role":"assistant","content":"Consider a weekly email."}}`,
			`{"type":"message","id":"a","parentId":"u2","message":{"role":"user","content":"This time use a call. From now on, send it every quarter."}}`, lookup}, "\n")
		out, err := search(t, rows)
		var result struct {
			Messages          []struct{ ID, Text string }
			RoutineEvidence   []struct{ ID, Text string }
			TentativeMentions []struct{ ID, Text string }
			ExceptionMentions []struct{ ID, Text string }
		}
		if err != nil || json.Unmarshal([]byte(out), &result) != nil || len(result.Messages) != 3 {
			t.Fatalf("unexpected page: %s %v", out, err)
		}
		if result.Messages[0].Text != original || result.Messages[1].Text != "Consider a weekly email." || result.Messages[2].ID != "a" {
			t.Fatalf("changed the original exchange: %s", out)
		}
		if got := result.TentativeMentions; len(got) != 1 || got[0].ID != "u1" || got[0].Text != "仅本次先选邮件。" {
			t.Fatalf("lost tentative choice: %s", out)
		}
		if got := result.ExceptionMentions; len(got) != 2 || got[0].ID != "u1" || got[1].ID != "a" || got[1].Text != "This time use a call." {
			t.Fatalf("lost one-time qualifiers: %s", out)
		}
		mentions := result.RoutineEvidence
		if len(mentions) != 2 || mentions[0].ID != "u1" || mentions[0].Text != "topic 每月寄纸质账单。" || mentions[1].ID != "a" || strings.TrimSpace(mentions[1].Text) != "From now on, send it every quarter." {
			t.Fatalf("incorrect frequency evidence: %s", out)
		}
	})

	t.Run("return to a routine cites its own evidence separately from options", func(t *testing.T) {
		rows := header + strings.Join([]string{
			`{"type":"message","id":"u1","message":{"role":"user","content":"topic 通常在前台领取。暂选配送。"}}`,
			`{"type":"message","id":"u2","parentId":"u1","message":{"role":"assistant","content":"Courier or mail?"}}`,
			`{"type":"message","id":"a","parentId":"u2","message":{"role":"user","content":"这次邮寄，以后照旧。"}}`, lookup}, "\n")
		out, err := search(t, rows)
		var page struct{ RoutineEvidence []struct{ ID, Text string } }
		if err != nil || json.Unmarshal([]byte(out), &page) != nil || len(page.RoutineEvidence) != 1 || page.RoutineEvidence[0].ID != "u1" || page.RoutineEvidence[0].Text != "topic 通常在前台领取。" {
			t.Fatalf("expected separate usual-practice evidence, got %s: %v", out, err)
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
