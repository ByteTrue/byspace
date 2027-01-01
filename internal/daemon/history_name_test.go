package daemon

import "testing"

func TestPassiveHistoryNameMatch(t *testing.T) {
	for _, tc := range []struct {
		test, text, query string
		want              bool
	}{
		{"sigma", "ΟΣ", "ος", true},
		{"sigmaQuery", "ος", "ΟΣ", true},
		{"dottedI", "İz", "i\u0307z", true},
		{"dottedQuery", "i\u0307z", "İz", true},
		{"subsequence", "İz", "iz", true},
		{"distinctSigma", "ΟΣ", "οσ", false},
		{"noNormalization", "计划 Cafe\u0301", "计划 Café", false},
		{"ascii", "Invoices audit", "AUDIT", true},
		{"typo", "Invoices audit", "auidt", true},
		{"chinese", "年度计划", "计划", true},
	} {
		t.Run(tc.test, func(t *testing.T) {
			matches := prepareHistoryNameQuery(tc.query)
			for _, pos := range []int{0, 3} {
				fields := []string{"", "", "", ""}
				fields[pos] = tc.text
				if got := matches(fields...); got != tc.want {
					t.Errorf("field %d: %q query %q got %t want %t", pos, tc.text, tc.query, got, tc.want)
				}
			}
		})
	}
}

func TestPassiveHistoryBodyMatch(t *testing.T) {
	// Body search uses /iu folding and contiguous matches, not name matching.
	for _, tc := range []struct {
		text, query string
		want        int
	}{
		{"ΟΣ", "ος", 1}, {"ΟΣ", "οσ", 1}, {"İz", "i\u0307z", 0}, {"İz", "iz", 0},
		{"计划 Cafe\u0301", "计划 Café", 0}, {"**Audit** audit", "audit", 2},
	} {
		if got := markdownMatches(tc.text, timelineKey(tc.query)); got != tc.want {
			t.Errorf("%q query %q got %d want %d", tc.text, tc.query, got, tc.want)
		}
	}
}
