package chief

import (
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

	t.Run("unexpected parser failure", func(t *testing.T) {
		const preload = `data:text/javascript,JSON.parse = () => { throw new TypeError("parser failure") }`
		out, err := search(t, header, "--import", preload)
		if err == nil || !strings.Contains(out, "TypeError: parser failure") {
			t.Fatalf("expected the original error, got %v, %s", err, out)
		}
	})
}
