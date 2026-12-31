package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestLocalRegistrationRetention(t *testing.T) {
	for _, mode := range []string{"populated", "replaced", "unchanged"} {
		t.Run(mode, func(t *testing.T) {
			a := ordinaryStore(t)
			tx, e := a.db.Begin()
			if e != nil {
				t.Fatal(e)
			}
			defer tx.Rollback()
			d := directoryTx{Tx: tx, a: a}
			parent := t.TempDir()
			out, e := d.run(directoryRequest{Type: "project.create_directory.request", ParentPath: parent, Name: "fresh"})
			path := filepath.Join(parent, "fresh")
			if e != nil || out["project"] == nil || out["directoryPath"] != path {
				t.Fatal(out, e)
			}
			content := filepath.Join(path, "note.txt")
			switch mode {
			case "populated":
				if e = os.WriteFile(content, []byte("preserve"), 0600); e != nil {
					t.Fatal(e)
				}
			case "replaced":
				if e = os.Rename(path, filepath.Join(parent, "original")); e != nil {
					t.Fatal(e)
				}
				if e = os.Mkdir(path, 0700); e != nil {
					t.Fatal(e)
				}
			}
			failed := d.registrationFailure(path)
			if failed["errorCode"] != "registration_failed" || failed["project"] != nil {
				t.Fatal(failed)
			}
			if isDir(path) != (mode != "unchanged") {
				t.Fatal("wrong directory cleanup", failed)
			}
			if mode == "populated" {
				if b, e := os.ReadFile(content); e != nil || string(b) != "preserve" {
					t.Fatal(string(b), e)
				}
			}
			if mode == "replaced" && !isDir(filepath.Join(parent, "original")) {
				t.Fatal("lost original")
			}
		})
	}
}

func TestLocalMetadataOrder(t *testing.T) {
	var m metadataObject
	if json.Unmarshal([]byte(`["invalid"]`), &m) == nil {
		t.Fatal("non-object accepted")
	}
	if e := json.Unmarshal([]byte(`{"z":true,"a":false}`), &m); e != nil {
		t.Fatal(e)
	}
	if b, e := json.Marshal(m); e != nil || string(b) != `{"z":true,"a":false}` {
		t.Fatal(string(b), e)
	}
	raw := patchMetadata([]byte(`{"z":"before","delete":"gone","a":[null," ",false],"10":"ten","2":"two"}`), []byte(`{"z":"after","delete":null,"issues":[{"title":"first","deep":["ignored"]}],"nested":{"z":"late","a":1}}`))
	fields := metadataSearchFields(raw)
	if !slices.Equal(fields, []string{"first", "two", "ten", "after", "false", "late", "1"}) {
		t.Fatal(fields)
	}
}
