package daemon

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func assignLocalLabel(d *directoryTx, name, color string) (result, error) {
	d.labelEvent = nil
	r := directoryRequest{Type: "workspace.label.assignment.set.request", WorkspaceID: "a", Assigned: true}
	r.Label.Name, r.Label.Color = name, color
	return d.labels(r)
}

func TestLocalLabelUnicode(t *testing.T) {
	for _, tc := range []struct {
		first, second string
		same          bool
	}{
		{"ΟΣ", "ος", true}, {"İstanbul", "istanbul", false}, {"İstanbul", "i\u0307stanbul", true},
		{"ΟΣ", "οσ", false}, {" Team\u00a0 Red ", "team red", true},
	} {
		t.Run(tc.first+"-"+tc.second, func(t *testing.T) {
			d := localDirectoryFixture(t)
			seedLocalRow(t, d, "a", "Alpha", "done", 1)
			if _, err := assignLocalLabel(d, tc.first, "red"); err != nil {
				t.Fatal(err)
			}
			out, err := assignLocalLabel(d, tc.second, "blue")
			if err != nil {
				t.Fatal(err)
			}
			first := result{"name": normalizeLabel(tc.first), "color": "red"}
			want := []result{first}
			refs := []any{"Urgent", first["name"]}
			if !tc.same {
				want = append(want, result{"name": tc.second, "color": "blue"})
				refs = append(refs, tc.second)
			}
			delta := localRead(t, d, `{"type":"workspace.label.list.request","sync":{"generation":"gen","afterSeq":0}}`)
			if !reflect.DeepEqual(out["label"], want[len(want)-1]) || !reflect.DeepEqual(out["workspaceLabels"], refs) || !reflect.DeepEqual(delta["labels"], want) || d.labelHead != int64(len(want)) {
				t.Fatalf("assignment %v delta %v", out, delta)
			}
		})
	}
}

func TestLocalLabelUnicodeRename(t *testing.T) {
	d := localDirectoryFixture(t)
	seedLocalRow(t, d, "a", "Alpha", "done", 1)
	for _, name := range []string{"ΟΣ", "Draft"} {
		if _, err := assignLocalLabel(d, name, "red"); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ to, code string }{{"ος", "label_name_taken:"}, {" \u00a0 ", "label_name_empty:"}} {
		d.labelEvent = nil
		_, err := d.labels(directoryRequest{Type: "workspace.label.update.request", Name: "Draft", NewName: &tc.to, Color: "blue"})
		if err == nil || !strings.HasPrefix(err.Error(), tc.code) || d.labelHead != 2 || d.labelEvent != nil {
			t.Fatalf("expected %s, got %v event %v", tc.code, err, d.labelEvent)
		}
	}
	var refs, color string
	if err := d.QueryRow(`SELECT json_extract(descriptor,'$.labels'),(SELECT color FROM workspace_labels WHERE name='Draft') FROM workspaces WHERE id='a'`).Scan(&refs, &color); err != nil || refs != `["Urgent","ΟΣ","Draft"]` || color != "red" {
		t.Fatal(err, refs, color)
	}
	localRead(t, d, `{"type":"workspace.label.update.request","name":"ΟΣ","newName":"ος","color":"sky"}`)
	delta := localRead(t, d, `{"type":"workspace.label.list.request","sync":{"generation":"gen","afterSeq":2}}`)
	if !reflect.DeepEqual(delta["labels"], []result{{"name": "ος", "color": "sky"}}) || len(delta["sync"].(result)["removals"].([]result)) != 0 {
		t.Fatal(delta)
	}
}

// Commit and close the only connection. A new connection has no temporary journal.
func reopenLabelFixture(t *testing.T, d *directoryTx, db *sql.DB, path string) (*directoryTx, *sql.DB) {
	t.Helper()
	if err := d.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { next.Close() })
	tx, err := next.Begin()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tx.Rollback() })
	d = &directoryTx{Tx: tx}
	if err = tx.QueryRow("SELECT generation,head,label_head FROM directory_state").Scan(&d.generation, &d.head, &d.labelHead); err != nil {
		t.Fatal(err)
	}
	return d, next
}

func TestLocalLabelLegacyKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "labels.sqlite")
	d, db := localDirectoryFixtureAt(t, path)
	seedLocalRow(t, d, "a", "Alpha", "done", 1)
	seedLocalRow(t, d, "b", "Beta", "done", 2)
	if _, err := d.Exec(`INSERT INTO workspace_labels(rowid,key,name,color) VALUES(4,'οσ','ΟΣ','red'),(9,'istanbul','İstanbul','sky');
 UPDATE workspaces SET descriptor=json_set(descriptor,'$.labels',json('["ΟΣ","İstanbul"]'));
 UPDATE workspaces SET archived='2026' WHERE id='b'`); err != nil {
		t.Fatal(err)
	}
	d, db = reopenLabelFixture(t, d, db, path)
	if v, err := assignLocalLabel(d, "ος", "orange"); err != nil || v["label"].(result)["name"] != "ΟΣ" || d.labelHead != 0 {
		t.Fatal(v, err)
	}
	if _, err := assignLocalLabel(d, "istanbul", "blue"); err != nil {
		t.Fatal(err)
	}
	d.labelEvent = nil
	if out := localRead(t, d, `{"type":"workspace.label.update.request","name":"ος","newName":"Final"}`); out["affectedWorkspaceCount"] != 2 {
		t.Fatal(out)
	}
	delta := localRead(t, d, `{"type":"workspace.label.list.request","sync":{"generation":"gen","afterSeq":0}}`)
	want := []result{{"name": "istanbul", "color": "blue"}, {"name": "Final", "color": "red"}}
	if !reflect.DeepEqual(delta["labels"], want) || !reflect.DeepEqual(delta["sync"].(result)["removals"], []result{{"name": "ΟΣ", "seq": int64(2)}}) {
		t.Fatal(delta)
	}
	d, _ = reopenLabelFixture(t, d, db, path)
	out := localRead(t, d, `{"type":"workspace.label.list.request","sync":{"generation":"gen","afterSeq":0}}`)
	if out["sync"].(result)["mode"] != "snapshot" || !reflect.DeepEqual(out["labels"], []result{want[1], {"name": "İstanbul", "color": "sky"}, want[0]}) {
		t.Fatal(out)
	}
	var ids string
	if err := d.QueryRow("SELECT group_concat(rowid,',') FROM (SELECT rowid FROM workspace_labels ORDER BY rowid)").Scan(&ids); err != nil || ids != "4,9,10" {
		t.Fatal(ids, err)
	}
	for id, wantRefs := range map[string]string{"a": `["Final","İstanbul","istanbul"]`, "b": `["Final","İstanbul"]`} {
		var refs string
		if err := d.QueryRow(`SELECT json_extract(descriptor,'$.labels') FROM workspaces WHERE id=?`, id).Scan(&refs); err != nil || refs != wantRefs {
			t.Fatal(id, refs, err)
		}
	}
}

func TestLocalLabelLegacyCollision(t *testing.T) {
	path := filepath.Join(t.TempDir(), "collision.sqlite")
	d, db := localDirectoryFixtureAt(t, path)
	seedLocalRow(t, d, "a", "Alpha", "done", 1)
	if _, err := d.Exec(`INSERT INTO workspace_labels VALUES('οσ','ΟΣ','red'),('ος','ος','blue');
 UPDATE workspaces SET descriptor=json_set(descriptor,'$.labels',json('["ΟΣ","ος"]'))`); err != nil {
		t.Fatal(err)
	}
	d, db = reopenLabelFixture(t, d, db, path)
	snapshot := func(d *directoryTx) string {
		var state string
		if err := d.QueryRow(`SELECT json_array((SELECT json_group_array(json_array(rowid,key,name,color)) FROM workspace_labels),descriptor,head,label_head) FROM workspaces,directory_state`).Scan(&state); err != nil {
			t.Fatal(err)
		}
		return state
	}
	before := snapshot(d)
	for _, op := range []string{"update", "delete", "assignment.set"} {
		r := directoryRequest{Type: "workspace.label." + op + ".request", Name: "ος", Color: "teal", WorkspaceID: "a"}
		r.Label.Name = "ΟΣ"
		if _, err := d.labels(r); err == nil || !strings.Contains(err.Error(), "ambiguous") {
			t.Fatalf("%s: %v", op, err)
		}
		if snapshot(d) != before || d.labelEvent != nil || d.labelHead != 0 {
			t.Fatal("partial write", op)
		}
	}
	// The old simple key for ΟΣ must not be reclaimed while its destination is ambiguous.
	if _, err := assignLocalLabel(d, "οσ", "pink"); err == nil || !strings.Contains(err.Error(), "ambiguous") || snapshot(d) != before {
		t.Fatal("conflicting physical key", err)
	}
	d, _ = reopenLabelFixture(t, d, db, path)
	if snapshot(d) != before || len(localRead(t, d, `{"type":"workspace.label.list.request"}`)["labels"].([]result)) != 2 {
		t.Fatal("collision changed durable rows")
	}
	if _, err := assignLocalLabel(d, "Draft", "sky"); err != nil {
		t.Fatal(err)
	}
	d.labelEvent = nil
	withDraft := snapshot(d)
	target := "ος"
	if _, err := d.labels(directoryRequest{Type: "workspace.label.update.request", Name: "Draft", NewName: &target, Color: "pink"}); err == nil || !strings.Contains(err.Error(), "ambiguous") || snapshot(d) != withDraft {
		t.Fatal("ambiguous destination", err)
	}
}

func TestLocalLabelUnicodeRemoval(t *testing.T) {
	d := localDirectoryFixture(t)
	seedLocalRow(t, d, "a", "Alpha", "done", 1)
	if _, err := assignLocalLabel(d, "İstanbul", "red"); err != nil {
		t.Fatal(err)
	}
	d.labelEvent = nil
	if out := localRead(t, d, `{"type":"workspace.label.delete.inspect.request","name":"i\u0307stanbul"}`); out["affectedWorkspaceCount"] != 1 {
		t.Fatal(out)
	}
	localRead(t, d, `{"type":"workspace.label.delete.request","name":"i\u0307stanbul"}`)
	if _, err := assignLocalLabel(d, "istanbul", "blue"); err != nil {
		t.Fatal(err)
	}
	delta := localRead(t, d, `{"type":"workspace.label.list.request","sync":{"generation":"gen","afterSeq":1}}`)
	if !reflect.DeepEqual(delta["labels"], []result{{"name": "istanbul", "color": "blue"}}) || !reflect.DeepEqual(delta["sync"].(result)["removals"], []result{{"name": "İstanbul", "seq": int64(2)}}) {
		t.Fatal(delta)
	}
}
