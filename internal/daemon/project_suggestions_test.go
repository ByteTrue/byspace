package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestDesktopProjectSuggestions(t *testing.T) {
	a, err := openAccess(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Close()
	now := time.Now().UTC()
	root := t.TempDir()
	add := func(name string) string {
		path := filepath.Join(root, name)
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	garden, other, active := add("Garden"), add("Other"), add("Active")
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := a.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO projects VALUES('p',?,1,'{}')", active)
	for i, item := range []struct {
		root, provider string
		days           int
	}{
		{garden, "pi", 2}, {garden, "codex", 1}, {other, "pi", 5}, {active, "pi", 1},
		{filepath.Join(root, "missing"), "pi", 1}, {garden, "pi", 31}, {garden, "pi", 3},
	} {
		id := string(rune('a' + i))
		at := now.AddDate(0, 0, -item.days).Format(time.RFC3339Nano)
		w, _ := json.Marshal(result{"projectRootPath": item.root, "workspaceKind": "worktree"})
		snap, _ := json.Marshal(result{"createdAt": at, "provider": item.provider, "background": i == 6})
		exec("INSERT INTO workspaces VALUES(?,?,NULL,?,?,?)", id, filepath.Join(item.root, "sub"), at, i+1, string(w))
		exec("INSERT INTO agents VALUES(?,?,?,?)", id, id, i+1, string(snap))
	}
	r := directoryRequest{Type: "project.suggestions.request"}
	for _, p := range []*peer{{account: "owner"}, {private: true, account: "owner", ceiling: []string{}}, {private: true, account: "other"}} {
		if _, err := a.directory(p, r); err != denied {
			t.Fatal("unexpected suggestion access", err)
		}
	}
	if a.directoryFrame(&peer{account: "owner"}, []byte(`{"type":"project.suggestions.request","requestId":"not-desktop"}`)) {
		t.Fatal("public handler enabled")
	}
	list := func(n int) []result {
		t.Helper()
		out, e := a.directory(&peer{private: true, account: "owner"}, r)
		if e != nil {
			t.Fatal(e)
		}
		items := out["suggestions"].([]result)
		if len(items) != n {
			t.Fatalf("want %d, got %v", n, items)
		}
		return items
	}
	items := list(2)
	if items[0]["rootPath"] != garden || items[0]["sessionCount"] != 2 || !slices.Equal(items[0]["providerIds"].([]string), []string{"codex", "pi"}) || items[1]["rootPath"] != other {
		t.Fatal(items)
	}
	r.Providers = []string{"pi"}
	r.Limit = 1
	if list(1)[0]["sessionCount"] != 1 {
		t.Fatal("provider filter")
	}
	r.Since = now.Add(-36 * time.Hour).Format(time.RFC3339)
	list(0)
	r.Since = "invalid"
	if _, err := a.localProjectSuggestions(r, now); err == nil {
		t.Fatal("invalid timestamp accepted")
	}
}
