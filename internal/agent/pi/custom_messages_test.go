package pi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadTimelineSkipsHiddenCustomContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	rows := []string{
		`{"type":"session","version":3,"id":"sess-hidden","cwd":"/tmp","timestamp":"2026-12-19T00:00:00Z"}`,
		`{"type":"custom_message","id":"c1","parentId":null,"customType":"internal-context","display":false,"content":"hidden context","timestamp":"2026-12-19T00:00:01Z"}`,
		`{"type":"message","id":"m1","parentId":"c1","timestamp":"2026-12-19T00:00:02Z","message":{"role":"user","content":[{"type":"text","text":"real question"}]}}`,
		`{"type":"message","id":"m2","parentId":"m1","timestamp":"2026-12-19T00:00:03Z","message":{"role":"assistant","content":[{"type":"text","text":"real answer"}]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := LoadTimelineFromJSONL(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Item.Text != "real question" || entries[1].Item.Text != "real answer" {
		t.Fatalf("timeline leaked hidden custom context: %+v", entries)
	}
}
