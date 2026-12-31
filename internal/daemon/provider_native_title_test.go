package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestPiImportTitle(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".pi", "agent", "sessions", "test")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const fixture = `{"type":"session","id":"fixture","cwd":"local","version":3}
{"type":"session_info","name":"First"}
{"type":"message","id":"user","message":{"role":"user","content":"First prompt"}}
{"type":"session_info","name":"  Explicit name  ","id":"label","parentId":"user"}
{"type":"session_info","name":"Generated","autoTitle":true}
{"type":"session_info","name":" "}
`
	if err := os.WriteFile(filepath.Join(dir, "fixture.jsonl"), []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	for _, cwd := range []string{"local", "other"} {
		list, _, _, err := localToolHistory(context.Background(), home, "pi", cwd, "")
		if err != nil {
			t.Fatal(err)
		}
		rows := array(list["data"])
		if cwd == "other" {
			if len(rows) != 0 {
				t.Fatal("unrelated directory included")
			}
			continue
		}
		if len(rows) != 1 || object(rows[0])["title"] != "Explicit name" || object(rows[0])["preview"] != "First prompt" {
			t.Fatal(rows)
		}
	}
}

func TestMissingDefaultListing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, cliErr := codexCommand(context.Background(), t.TempDir(), t.TempDir(), "app-server")
	_, piErr := new(access).toolPath("pi", providerTool{id: "pi", label: "Pi", argv: []string{"pi"}}, nil)
	for _, err := range []error{cliErr, piErr} {
		if !emptyDefaultListing(err, false, false) || emptyDefaultListing(err, true, false) || emptyDefaultListing(err, false, true) || emptyDefaultListing(os.ErrPermission, false, false) || emptyDefaultListing(os.ErrNotExist, false, false) {
			t.Fatalf("only the unconfigured missing CLI should yield an empty listing: %v", err)
		}
	}
}
