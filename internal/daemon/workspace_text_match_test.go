package daemon

import "testing"

func TestWorkspaceSearchClasses(t *testing.T) {
	rows := []result{
		{"id": "a", "labels": []string{"Review", "ΟΣ"}},
		{"id": "b", "labels": []any{"İz"}},
		{"id": "c", "labels": []string{"iz"}},
		{"id": "d", "labels": []string{"Design"}},
		{"id": "e", "name": "Redesign"},
		{"id": "f", "title": "D-e-s-i-g-n"},
		{"id": "g", "projectDisplayName": "计划", "labels": []any{"Review", "ος"}},
	}
	// Expected textFieldsMatchClass results from PASEO 05ee512c.
	// The three tiers are paged in order, with equal recency throughout.
	for _, tc := range []struct{ query, word, inside, scattered string }{
		{"review ος", "ag", "", ""},
		{"REVIEW ΟΣ", "ag", "", ""},
		{"i\u0307z", "b", "", ""},
		{"İz", "b", "", ""},
		{"iz", "c", "", "b"},
		{"desgin", "", "", ""},
		{"design", "d", "e", "f"},
		{"Red", "e", "", ""},
		{"review οσ", "", "", ""},
		{"计划 review", "g", "", ""},
		{"review absent", "", "", ""},
		{"blue", "", "", ""},
	} {
		t.Run(tc.query, func(t *testing.T) {
			var r directoryRequest
			r.Filter.Query = tc.query
			r.Page.Limit = 1
			var tiers [3]string
			var matched []result
			for _, w := range rows {
				class := workspaceMatchClass(w, tc.query)
				if class != historyMiss {
					tiers[class] += str(w["id"])
					matched = append(matched, w)
				}
			}
			if want := [3]string{tc.word, tc.inside, tc.scattered}; tiers != want {
				t.Errorf("word/inside/scattered got %q want %q", tiers, want)
			}
			var got string
			for i := 0; i <= len(rows); i++ {
				out, err := workspacePage(r, append([]result(nil), matched...), nil)
				if err != nil {
					t.Fatal(err)
				}
				for _, w := range out["entries"].([]result) {
					got += str(w["id"])
				}
				r.Page.Cursor = str(out["pageInfo"].(result)["nextCursor"])
				if r.Page.Cursor == "" {
					break
				}
			}
			if got != tc.word+tc.inside+tc.scattered || r.Page.Cursor != "" {
				t.Errorf("paged IDs %q want %q", got, tc.word+tc.inside+tc.scattered)
			}
		})
	}
	if !prepareHistoryNameQuery("desgin")("Design") {
		t.Error("history names must remain typo tolerant")
	}
}
