package cli

import (
	"context"
	"errors"
	"github.com/ByteTrue/byspace/internal/daemon"
	"strings"
	"testing"
)

func TestLocalListCursor(t *testing.T) {
	for _, mode := range []string{"finish", "repeated", "missing", "error"} {
		t.Run(mode, func(t *testing.T) {
			count := 0
			got, err := readDirectoryList(context.Background(), options{cmd: "workspace"}, func(_ context.Context, _ string, r daemon.AccessRequest) (result, error) {
				count++
				if !r.ListRows || r.Type != "fetch_workspaces_request" || count > 2 || (count == 1 && r.WorkspaceListCursor != "") || (count == 2 && r.WorkspaceListCursor != "next") {
					t.Fatalf("unexpected page %d", count)
				}
				cursor, id, more := "next", "a", true
				if count == 2 {
					id = "b"
					switch mode {
					case "finish":
						cursor, more = "", false
					case "missing":
						cursor = ""
					case "error":
						return nil, errors.New("read failed")
					}
				}
				return result{"entries": []any{result{"id": id}}, "pageInfo": result{"nextCursor": cursor, "hasMore": more}}, nil
			})
			if count != 2 {
				t.Fatal(count)
			}
			if mode == "finish" {
				if err != nil {
					t.Fatal(err)
				}
				rows := got["rows"].([]listRow)
				if len(rows) != 2 || rows[0][0] != "a" || rows[1][0] != "b" {
					t.Fatal(rows)
				}
			} else if err == nil || got != nil {
				t.Fatal("returned a partial list")
			}
		})
	}
}

func TestLocalListProjection(t *testing.T) {
	for _, tc := range []struct {
		kind    string
		project any
		owned   bool
		want    string
	}{
		{"worktree", nil, true, "worktree"}, {"local_checkout", nil, false, "managed"}, {"directory", "p", true, "managed"}, {"directory", "p", false, "local"},
	} {
		row := workspaceListRow(result{"workspaceKind": tc.kind, "projectId": tc.project, "isPaseoOwnedDirectory": tc.owned})
		if row[3] != tc.want || row[1] != "No project" || row[6] != false {
			t.Fatal(row)
		}
	}
}

func TestLocalListFormat(t *testing.T) {
	home := t.TempDir()
	for _, format := range []string{"cli", "table", "json", "yaml"} {
		o, err := parse([]string{"--home=" + home, "project", "ls", "--format=" + format})
		if err != nil || o.format != format {
			t.Fatal(o.format, err)
		}
	}
	for _, args := range [][]string{{"--home=" + home, "--home", "other"}, {"--json", "--raw-json"}, {"--format", "unknown"}} {
		if _, err := parse(append([]string{"project", "ls"}, args...)); err == nil {
			t.Fatal(args)
		}
	}
	var b strings.Builder
	rows := []listRow{{"id", "中文\n\x1b", "directory", "C:\\Demo"}}
	if err := writeListTable(&b, projectColumns, rows, true, true); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(b.String(), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "\x1b[1mPROJECT ID") || !strings.HasSuffix(lines[0], "\x1b[22m") || strings.Contains(lines[1], "\x1b") {
		t.Fatal(lines)
	}
}
