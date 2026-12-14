package server

import "testing"

func TestSelectTimelinePageNestedTools(t *testing.T) {
	const count, limit = 400, 40
	var all []projectedEntry
	for seq := 1; seq <= count; seq++ {
		all = append(all, projectedEntry{SeqStart: seq, SeqEnd: 2*count + 1 - seq})
	}
	// A provider can report adjacent starts in reverse source order at a cut.
	all[39], all[40] = all[40], all[39]
	var starts []int
	for cursor := 0; cursor < 2*count; {
		page := selectTimelinePage(all, "after", cursor, limit, 1, 2*count)
		if page.startSeq != cursor+1 || page.endSeq <= cursor || len(page.entries) == 0 || len(page.entries) > 2*limit {
			t.Fatalf("after(%d) returned %d rows for %d..%d", cursor, len(page.entries), page.startSeq, page.endSeq)
		}
		var want []int
		for _, row := range all {
			if row.SeqStart > cursor && row.SeqStart <= page.endSeq || row.SeqEnd > cursor && row.SeqEnd <= page.endSeq {
				want = append(want, row.SeqStart)
			}
		}
		if got := seqs(page.entries); !eq(got, want) {
			t.Fatalf("after(%d) got %v, want %v", cursor, got, want)
		}
		for _, row := range page.entries {
			if row.SeqStart > cursor {
				starts = append(starts, row.SeqStart)
			}
		}
		cursor = page.endSeq
	}
	for i, seq := range starts {
		if seq != all[i].SeqStart {
			t.Fatalf("display row %d starts at %d, want %d", i, seq, all[i].SeqStart)
		}
	}
}

func TestSelectTimelinePageLongTool(t *testing.T) {
	const limit = 40
	for _, count := range []int{81, 401} {
		all := []projectedEntry{{SeqStart: 1, SeqEnd: count + 1}}
		for seq := 2; seq <= count; seq++ {
			all = append(all, projectedEntry{SeqStart: seq, SeqEnd: seq})
		}
		for _, from := range []int{0, 1} {
			next, updates := from+1, 0
			for cursor := from; cursor < count+1; {
				page := selectTimelinePage(all, "after", cursor, limit, 1, count+1)
				if len(page.entries) == 0 || len(page.entries) > 2*limit || page.endSeq <= cursor || page.hasNewer != (page.endSeq < count+1) {
					t.Fatalf("after(%d) returned %d rows through %d, newer=%t", cursor, len(page.entries), page.endSeq, page.hasNewer)
				}
				for _, row := range page.entries {
					if row.SeqStart == 1 && cursor > 0 {
						if page.endSeq != count+1 {
							t.Fatalf("tool replayed before completion on page ending at %d", page.endSeq)
						}
						updates++
						continue
					}
					if row.SeqStart != next {
						t.Fatalf("got start %d, want %d", row.SeqStart, next)
					}
					next++
				}
				cursor = page.endSeq
			}
			if next != count+1 || updates != 1 {
				t.Fatalf("after(%d) got through %d, updates=%d", from, next-1, updates)
			}
		}
	}
}
