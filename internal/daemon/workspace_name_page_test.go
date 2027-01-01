package daemon

import (
	"slices"
	"testing"
)

// Orders from the reference pager with the Windows en-US default locale.
func TestWorkspaceUnicodeNamePages(t *testing.T) {
	const at = "2026-03-01T00:00:00.000Z"
	for _, tc := range []struct {
		test      string
		names     [3]string
		asc, desc string
	}{
		{"dottedI", [3]string{"İstanbul", "istanbul", "i\u0307stanbul"}, "bac", "acb"},
		{"sigma", [3]string{"ΟΣ", "οσ", "ος"}, "bac", "acb"},
		{"ascii", [3]string{"Zulu", "alpha", "Alpha"}, "bca", "abc"},
		{"tied", [3]string{"Notes", "Notes", "Notes"}, "abc", "abc"},
	} {
		// Reverse the input so a stable sort alone cannot satisfy the ID tie-break.
		var rows []result
		for i := 2; i >= 0; i-- {
			rows = append(rows, result{"id": string(rune('a' + i)), "name": tc.names[i], "createdAt": at, "updatedAt": at, "lastUserMessageAt": at})
		}
		for _, dir := range []string{"asc", "desc"} {
			t.Run(tc.test+"/"+dir, func(t *testing.T) {
				want := tc.asc
				if dir == "desc" {
					want = tc.desc
				}
				for _, limit := range []int{1, 2, 3} {
					r := directoryRequest{Sort: []workspaceSort{{Key: "name", Direction: dir}}}
					r.Page.Limit = limit
					var got string
					for offset := 0; offset < len(rows); offset += limit {
						out, err := workspacePage(r, slices.Clone(rows), nil)
						if err != nil {
							t.Fatal(err)
						}
						page := out["pageInfo"].(result)
						entries := out["entries"].([]result)
						more := offset+limit < len(rows)
						next := str(page["nextCursor"])
						if page["totalCount"] != len(rows) || len(entries) != min(limit, len(rows)-offset) || page["hasMore"] != more || (next != "") != more || str(page["prevCursor"]) != r.Page.Cursor {
							t.Fatalf("limit=%d offset=%d invalid page %#v", limit, offset, page)
						}
						for _, row := range entries {
							got += str(row["id"])
						}
						r.Page.Cursor = next
					}
					t.Logf("limit=%d order=%s", limit, got)
					if got != want {
						t.Errorf("limit=%d got %s want %s", limit, got, want)
					}
				}
			})
		}
	}
}
