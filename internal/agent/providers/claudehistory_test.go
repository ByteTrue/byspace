package providers

import (
	"os"
	"path/filepath"
	"testing"
)

// Resuming by session id is how an imported Claude agent is rebuilt after its process dies. The
// transcript has to be found from the id plus the cwd, or the rebuilt session starts with an empty
// timeline and the imported conversation disappears from the panel.
func TestFindClaudeTranscriptLocatesTheSessionUnderItsCwd(t *testing.T) {
	root := t.TempDir()
	cwd := filepath.Join(root, "worktrees", "review-fix")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := ClaudeProjectDir(cwd, root)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(dir, "fixture-root-03.jsonl")
	if err := os.WriteFile(transcript, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := FindClaudeTranscript("fixture-root-03", cwd, root); got != transcript {
		t.Fatalf("FindClaudeTranscript = %q, want %q", got, transcript)
	}
}

func TestFindClaudeTranscriptReportsNothingForAnUnknownSession(t *testing.T) {
	root := t.TempDir()
	cwd := filepath.Join(root, "elsewhere")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := FindClaudeTranscript("fixture-nope", cwd, root); got != "" {
		t.Fatalf("FindClaudeTranscript = %q, want empty", got)
	}
	if got := FindClaudeTranscript("", cwd, root); got != "" {
		t.Fatalf("an empty id must resolve to nothing, got %q", got)
	}
}

// Callers sometimes hold the transcript path already (pi, and the .jsonl branch of the claude
// importer). That path has to be accepted as-is rather than re-encoded into a project directory.
func TestFindClaudeTranscriptAcceptsAPath(t *testing.T) {
	root := t.TempDir()
	transcript := filepath.Join(root, "session.jsonl")
	if err := os.WriteFile(transcript, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := FindClaudeTranscript(transcript, "", ""); got != transcript {
		t.Fatalf("FindClaudeTranscript = %q, want %q", got, transcript)
	}
	if got := FindClaudeTranscript(filepath.Join(root, "missing.jsonl"), "", ""); got != "" {
		t.Fatalf("a missing path must resolve to nothing, got %q", got)
	}
}

func TestClaudeHistoryRestoresToolResultsInCallOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	data := `{"type":"assistant","timestamp":"2026-01-01T01:02:03Z","message":{"content":[{"type":"text","text":"Starting"},{"type":"tool_use","id":"write","name":"Write","input":{"file_path":"matrix.txt","content":"fixture"}},{"type":"tool_use","id":"ask","name":"AskUserQuestion","input":{"questions":[]}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"ask","content":"Chose blue"}]}}
{"type":"api-request-blob","message":{"content":[{"type":"tool_result","tool_use_id":"ask","content":"duplicate"}]}}
{"type":"user","uuid":"native","message":{"content":[{"type":"tool_result","tool_use_id":"write","is_error":true,"content":"Denied"},{"type":"text","text":"continue"}]}}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	rows, err := LoadClaudeTimelineFromJSONL(path)
	if err != nil || len(rows) != 4 || rows[0].Item.Text != "Starting" || rows[3].Item.MessageID != "native" || rows[3].Item.Text != "continue" {
		t.Fatalf("history=%+v err=%v", rows, err)
	}
	write, ask := rows[1].Item, rows[2].Item
	writeDetail, _ := write.Detail.(map[string]any)
	askDetail, _ := ask.Detail.(map[string]any)
	if rows[1].Seq != 2 || rows[1].Timestamp != "2026-01-01T01:02:03Z" || write.Type != "tool_call" || write.CallID != "write" || write.Name != "Write" || write.Status != "failed" || write.Error != "Denied" || writeDetail["filePath"] != "matrix.txt" || writeDetail["content"] != "fixture" {
		t.Fatalf("write=%+v", rows[1])
	}
	if rows[2].Seq != 3 || ask.CallID != "ask" || ask.Name != "AskUserQuestion" || ask.Status != "completed" || askDetail["output"] != "Chose blue" {
		t.Fatalf("ask=%+v", rows[2])
	}
}
