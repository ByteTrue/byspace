package daemon

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLocalProjectWhitespace(t *testing.T) {
	for _, tc := range []struct {
		test, input, display string
		custom               any
	}{
		{"clear", " \ufeff\u3000", "p", nil},
		{"nextLine", "\u0085计划  A\u0085", "\u0085计划  A\u0085", "\u0085计划  A\u0085"},
		{"interior", "  A\ufeff  B  ", "A\ufeff  B", "A\ufeff  B"},
	} {
		t.Run(tc.test, func(t *testing.T) {
			d := localDirectoryFixture(t)
			seedLocalRow(t, d, "a", "Alpha", "done", 1)
			for _, s := range []string{"Atlas", tc.input} {
				raw, err := json.Marshal(s)
				if err != nil {
					t.Fatal(err)
				}
				out, err := d.renameProject(directoryRequest{ProjectID: "p", CustomName: raw})
				if err != nil || out["accepted"] != true {
					t.Fatal(out, err)
				}
				if s == "Atlas" {
					continue
				}
				w, err := d.loadWorkspace("a")
				if err != nil || out["customName"] != tc.custom || w["projectCustomName"] != tc.custom || w["projectDisplayName"] != tc.display || w["name"] != "Alpha" {
					t.Fatalf("response=%#v workspace=%#v error=%v", out, w, err)
				}
			}
		})
	}
}

func TestLocalLabelWhitespace(t *testing.T) {
	for _, tc := range []struct {
		test, input string
		reuse       bool
	}{
		{"collapse", "Team\ufeff\u3000A", true},
		{"nextLine", "Team\u0085A", false},
	} {
		t.Run(tc.test, func(t *testing.T) {
			d := localDirectoryFixture(t)
			seedLocalRow(t, d, "a", "Alpha", "done", 1)
			if _, err := assignLocalLabel(d, "Team A", "red"); err != nil {
				t.Fatal(err)
			}
			out, err := assignLocalLabel(d, tc.input, "sky")
			if err != nil {
				t.Fatal(err)
			}
			catalog := []result{{"name": "Team A", "color": "red"}}
			refs := []any{"Urgent", "Team A"}
			if !tc.reuse {
				catalog = append(catalog, result{"name": tc.input, "color": "sky"})
				refs = append(refs, tc.input)
			}
			delta := localRead(t, d, `{"type":"workspace.label.list.request","sync":{"generation":"gen","afterSeq":0}}`)
			if !reflect.DeepEqual(delta["labels"], catalog) {
				t.Fatal(delta)
			}
			listed, err := d.labels(directoryRequest{Type: "workspace.label.list.request"})
			if err != nil || !reflect.DeepEqual(listed["labels"], catalog) || !reflect.DeepEqual(out["workspaceLabels"], refs) || !reflect.DeepEqual(out["label"], catalog[len(catalog)-1]) || d.labelHead != int64(len(catalog)) {
				t.Fatalf("catalog=%#v assignment=%#v error=%v", listed, out, err)
			}
		})
	}
}

func TestLocalLabelWhitespaceRename(t *testing.T) {
	d := localDirectoryFixture(t)
	seedLocalRow(t, d, "a", "Alpha", "done", 1)
	if _, err := assignLocalLabel(d, "Draft", "red"); err != nil {
		t.Fatal(err)
	}
	d.labelEvent = nil
	name := "\ufeff\u3000"
	r := directoryRequest{Type: "workspace.label.update.request", Name: "Draft", NewName: &name}
	if _, err := d.labels(r); err == nil || !strings.HasPrefix(err.Error(), "label_name_empty:") || d.labelHead != 1 {
		t.Fatal(err)
	}
	name = "\ufeffTeam\u0085A \ufeff\u3000 B "
	out, err := d.labels(r)
	want := "Team\u0085A B"
	if err != nil || !reflect.DeepEqual(out["label"], result{"name": want, "color": "red"}) || out["affectedWorkspaceCount"] != 1 {
		t.Fatal(out, err)
	}
	w, err := d.loadWorkspace("a")
	if err != nil || !reflect.DeepEqual(w["labels"], []any{"Urgent", want}) {
		t.Fatal(w, err)
	}
}

func TestLocalWhitespaceLegacyReopen(t *testing.T) {
	for _, mode := range []string{"unique", "collision"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "names.sqlite")
			d, db := localDirectoryFixtureAt(t, path)
			const old = "Team\ufeffA"
			seedLocalRow(t, d, "a", "Active", "done", 1)
			seedLocalRow(t, d, "b", "Archived", "done", 2)
			if _, err := d.Exec("INSERT INTO workspace_labels(rowid,key,name,color) VALUES(4,?,?,'red')", "team\ufeffa", old); err != nil {
				t.Fatal(err)
			}
			second := "Other"
			if mode == "collision" {
				second = "Team A"
			}
			if _, err := d.Exec("INSERT INTO workspace_labels(rowid,key,name,color) VALUES(9,lower(?),?,'sky')", second, second); err != nil {
				t.Fatal(err)
			}
			if _, err := d.Exec("UPDATE workspaces SET archived=CASE WHEN id='b' THEN '2026' END,descriptor=json_set(descriptor,'$.labels',json_array(?,?))", old, second); err != nil {
				t.Fatal(err)
			}
			d, db = reopenLabelFixture(t, d, db, path)
			snapshot := func(d *directoryTx) string {
				var state string
				if err := d.QueryRow("SELECT json_array((SELECT json_group_array(json_array(rowid,key,name,color)) FROM workspace_labels),(SELECT json_group_array(json_array(id,archived,descriptor)) FROM workspaces),head,label_head) FROM directory_state").Scan(&state); err != nil {
					t.Fatal(err)
				}
				return state
			}
			before := snapshot(d)
			out, err := assignLocalLabel(d, "Team A", "pink")
			if mode == "collision" {
				if !errors.Is(err, errAmbiguousLabel) {
					t.Fatal(out, err)
				}
				for _, op := range []string{"update", "delete"} {
					if _, err = d.labels(directoryRequest{Type: "workspace.label." + op + ".request", Name: old, Color: "pink"}); !errors.Is(err, errAmbiguousLabel) {
						t.Fatal(op, err)
					}
				}
			} else {
				if err != nil || !reflect.DeepEqual(out["label"], result{"name": old, "color": "red"}) {
					t.Fatal(out, err)
				}
				inspect, err := d.labels(directoryRequest{Type: "workspace.label.delete.inspect.request", Name: "team a"})
				if err != nil || inspect["affectedWorkspaceCount"] != 2 {
					t.Fatal(inspect, err)
				}
			}
			d, _ = reopenLabelFixture(t, d, db, path)
			listed, err := d.labels(directoryRequest{Type: "workspace.label.list.request"})
			if err != nil || snapshot(d) != before || !reflect.DeepEqual(listed["labels"], []result{{"name": old, "color": "red"}, {"name": second, "color": "sky"}}) {
				t.Fatal(listed, err)
			}
		})
	}
}
