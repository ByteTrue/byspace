package daemon

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLocalWorkspaceTitle(t *testing.T) {
	for _, tc := range []struct {
		test, kind, branch, input, name string
		title                           any
	}{
		{"branch", "worktree", "feature/notes", "", "feature/notes", nil},
		{"blank", "directory", "", "\ufeff\u3000", "sub", nil},
		{"managed", "managed_directory", "", " ", "New workspace", nil},
		{"ordinary", "directory", "", "", "sub", nil},
		{"detached", "local_checkout", " hEaD ", "", "sub", nil},
		{"checkout", "local_checkout", " main ", " ", "main", nil},
		{"custom", "worktree", "feature/notes", "  Daily  notes  ", "Daily  notes", "Daily  notes"},
		{"interior", "directory", "", "\ufeff x\ufeffy \u3000", "x\ufeffy", "x\ufeffy"},
		{"nextLine", "directory", "", "\u0085", "\u0085", "\u0085"},
	} {
		t.Run(tc.test, func(t *testing.T) {
			d := localDirectoryFixture(t)
			var project any = "p"
			kind := tc.kind
			if kind == "managed_directory" {
				kind = "directory"
				project = nil
			}
			path := "/p/sub"
			if tc.kind == "worktree" {
				path = "/p/notes"
			}
			if err := d.storeWorkspace(result{"id": "a", "name": "Draft", "title": "Draft", "projectId": project, "workspaceKind": kind, "workspaceDirectory": path, "branch": tc.branch}, nil); err != nil {
				t.Fatal(err)
			}
			input, _ := json.Marshal(tc.input)
			out := localRead(t, d, `{"type":"workspace.title.set.request","workspaceId":"a","title":`+string(input)+`}`)
			w, err := d.loadWorkspace("a")
			title, ok := out["title"]
			if err != nil || !ok || out["accepted"] != true || out["error"] != nil || title != tc.title ||
				w["title"] != tc.title || w["name"] != tc.name || w["branch"] != tc.branch ||
				d.changes[len(d.changes)-1]["workspace"].(result)["name"] != tc.name {
				t.Fatalf("response=%#v stored=%#v error=%v, want title=%#v name=%q", out, w, err, tc.title, tc.name)
			}
		})
	}
}

func TestLocalWorkspaceTitleReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "titles.sqlite")
	d, db := localDirectoryFixtureAt(t, path)
	const metadata = `{"z":1,"a":{"second":2,"first":1}}`
	if err := d.storeWorkspace(result{"id": "a", "name": "Draft", "title": "Draft", "projectId": "p", "workspaceKind": "worktree", "workspaceDirectory": "/p/notes", "branch": "feature/notes", "labels": []string{"Z", "A"}, "metadata": json.RawMessage(metadata)}, nil); err != nil {
		t.Fatal(err)
	}
	localRead(t, d, `{"type":"workspace.title.set.request","workspaceId":"a","title":null}`)
	d, _ = reopenLabelFixture(t, d, db, path)
	w, err := d.loadWorkspace("a")
	if err != nil || w["title"] != nil || w["name"] != "feature/notes" || w["branch"] != "feature/notes" || !reflect.DeepEqual(w["labels"], []any{"Z", "A"}) {
		t.Fatal(w, err)
	}
	if raw, err := d.storedMetadata("a"); err != nil || string(raw) != metadata {
		t.Fatal(string(raw), err)
	}
}
