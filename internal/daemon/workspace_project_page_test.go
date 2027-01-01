package daemon

import (
	"slices"
	"testing"
)

func TestWorkspaceProjectPages(t *testing.T) {
	for _, tc := range []struct {
		test      string
		a, b      string
		asc, desc string
	}{
		{"accent", "local:zeta", "local:école", "cba", "abc"},
		{"tied", "local:école", "LOCAL:ÉCOLE", "cab", "abc"},
	} {
		rows := []result{{"id": "c", "projectId": nil}, {"id": "b", "projectId": tc.b}, {"id": "a", "projectId": tc.a}}
		for _, direction := range []string{"asc", "desc"} {
			t.Run(tc.test+"/"+direction, func(t *testing.T) {
				want := tc.asc
				if direction == "desc" {
					want = tc.desc
				}
				for _, limit := range []int{1, 2, 3} {
					r := directoryRequest{Sort: []workspaceSort{{Key: "project_id", Direction: direction}}}
					r.Page.Limit = limit
					var ids string
					for offset := 0; offset < len(rows); offset += limit {
						out, err := workspacePage(r, slices.Clone(rows), nil)
						if err != nil {
							t.Fatal(err)
						}
						page := out["pageInfo"].(result)
						more := offset+limit < len(rows)
						if page["totalCount"] != len(rows) || page["hasMore"] != more || str(page["prevCursor"]) != r.Page.Cursor || (page["nextCursor"] != nil) != more {
							t.Fatal(page)
						}
						for _, w := range out["entries"].([]result) {
							ids += str(w["id"])
						}
						r.Page.Cursor = str(page["nextCursor"])
					}
					t.Logf("limit=%d order=%s", limit, ids)
					if ids != want {
						t.Errorf("limit=%d got %q want %q", limit, ids, want)
					}
				}
			})
		}
	}
}

func TestWorkspacePageOptions(t *testing.T) {
	for _, tc := range []struct {
		test                 string
		limit                int
		key, direction, want string
	}{
		{"omitted", 0, "project_id", "asc", ""},
		{"minimum", 1, "project_id", "asc", ""},
		{"maximum", 200, "project_id", "desc", ""},
		{"below", -1, "project_id", "asc", "invalid_limit: Invalid directory page size"},
		{"above", 201, "project_id", "asc", "invalid_limit: Invalid directory page size"},
		{"key", 10, "display", "asc", "invalid_sort: Invalid workspace sort"},
		{"direction", 10, "project_id", "up", "invalid_sort: Invalid directory sort"},
	} {
		t.Run(tc.test, func(t *testing.T) {
			r := directoryRequest{Sort: []workspaceSort{{Key: tc.key, Direction: tc.direction}}}
			r.Page.Limit = tc.limit
			out, err := workspacePage(r, []result{{"id": "a"}}, nil)
			if tc.want == "" {
				if err != nil || len(out["entries"].([]result)) != 1 {
					t.Fatal(out, err)
				}
				return
			}
			if out != nil || err == nil || err.Error() != tc.want {
				t.Fatal(out, err)
			}
			t.Log(err)
		})
	}
}

func TestWorkspaceStatusActivityOrder(t *testing.T) {
	rows := []result{
		{"id": "a", "status": "done", "updatedAt": "2026-03-01T00:00:00Z"},
		{"id": "b", "status": "failed", "updatedAt": "2026-01-01T00:00:00Z"},
		{"id": "c", "status": "failed", "updatedAt": "2026-02-01T00:00:00Z"},
	}
	r := directoryRequest{Sort: []workspaceSort{{Key: "status_priority", Direction: "asc"}, {Key: "activity_at", Direction: "desc"}}}
	out, err := workspacePage(r, rows, nil)
	if err != nil {
		t.Fatal(err)
	}
	var ids string
	for _, w := range out["entries"].([]result) {
		ids += str(w["id"])
	}
	if ids != "cba" {
		t.Fatal(ids)
	}
}
