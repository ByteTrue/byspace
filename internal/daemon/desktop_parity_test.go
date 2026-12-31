package daemon

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestPageBreakAndPDF(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	a := &access{home: t.TempDir(), db: db}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("CREATE TABLE workspaces(cwd TEXT, archived TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO workspaces(cwd) VALUES(?)", dir); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, original, edit string
		allowed              bool
	}{
		{"pages.txt", "First page\fSecond page\n", "First page\fRevised page\n", true},
		{"minimal.PDF", "%PDF-1.4\n%%EOF\n", "plain", false},
		{"null.txt", "abc\x00text", "plain", false},
		{"invalid.txt", "abc\xfftext", "plain", false},
		{"escape.txt", "ab\x1btest", "plain", false},
		{"dense.txt", "\f\f\f", "plain", false},
		{"insert.txt", "plain", "invalid\x00", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(dir, tc.name)
			if err := os.WriteFile(file, []byte(tc.original), 0600); err != nil {
				t.Fatal(err)
			}
			st, err := os.Stat(file)
			if err != nil {
				t.Fatal(err)
			}
			_, err = a.saveFile(fileRequest{Cwd: dir, Path: tc.name, Content: &tc.edit, ContentEncoding: "utf-8", ExpectedModifiedAt: fileDate(st)})
			want := tc.original
			if tc.allowed {
				want = tc.edit
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || err.Error() != "Binary files cannot be edited" {
				t.Fatalf("unexpected result %v", err)
			}
			if got, err := os.ReadFile(file); err != nil || string(got) != want {
				t.Fatalf("disk %q, error %v", got, err)
			}
		})
	}
}

func TestLegacyDoneTime(t *testing.T) {
	for _, tc := range []struct {
		fields string
		want   any
	}{
		{"", "created"},
		{",\"statusEnteredAt\":null", nil},
		{",\"statusEnteredAt\":\"transition\"", "transition"},
	} {
		var w result
		if err := decodeWorkspace([]byte("{\"createdAt\":\"created\",\"status\":\"done\""+tc.fields+"}"), &w); err != nil || w["statusEnteredAt"] != tc.want {
			t.Fatal(w, err)
		}
	}
}
