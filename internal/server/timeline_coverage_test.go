package server

import (
	"context"
	"slices"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// A cursor inside a tool's lifetime must receive its update. Finishing the
// tool cannot advance past any of the other calls that began in the meantime.
func TestSelectTimelinePageOverlappingTools(t *testing.T) {
	all := []projectedEntry{
		{SeqStart: 1796, SeqEnd: 1796},
		{SeqStart: 1797, SeqEnd: 1809},
		{SeqStart: 1799, SeqEnd: 1799},
		{SeqStart: 1801, SeqEnd: 1801},
		{SeqStart: 1803, SeqEnd: 1803},
		{SeqStart: 1805, SeqEnd: 1808},
		{SeqStart: 1810, SeqEnd: 1836},
	}
	// The 40th row ends one seq before the preceding tool. The page
	// cursor still needs to advance through that tool's completion.
	for seq := 1864; seq < 1896; seq++ {
		all = append(all, projectedEntry{SeqStart: seq, SeqEnd: seq})
	}
	all = append(all, projectedEntry{SeqStart: 1936, SeqEnd: 1952}, projectedEntry{SeqStart: 1938, SeqEnd: 1951})
	for _, limit := range []int{1, 2, 5, 8, 40} {
		for _, from := range []int{1796, 1799, 1951} {
			var got, want []int
			for _, e := range all {
				if e.SeqEnd > from {
					want = append(want, e.SeqStart)
				}
			}
			for cursor := from; cursor < 1952; {
				page := selectTimelinePage(all, "after", cursor, limit, 1796, 1952)
				if page.startSeq != cursor+1 || page.endSeq <= cursor || page.hasNewer != (page.endSeq < 1952) {
					t.Fatalf("after(%d) limit %d failed to advance: %d..%d newer=%t", cursor, limit, page.startSeq, page.endSeq, page.hasNewer)
				}
				got = append(got, seqs(page.entries)...)
				cursor = page.endSeq
			}
			if !eq(got, want) {
				t.Errorf("after(%d) limit %d returned %v, want %v", from, limit, got, want)
			}
		}
	}
}

func TestProjectTimelineRowsPreservesOutOfOrderSources(t *testing.T) {
	tool := sdk.TimelineItem{Type: "tool_call", CallID: "parallel"}
	rows := projectTimelineRows([]sdk.TimelineEntry{
		{Seq: 4, SeqEnd: 6, Item: tool},
		{Seq: 2, Item: tool},
		{Seq: 9, Item: tool},
		{Seq: 5, SeqEnd: 7, Item: tool},
	}, "projected")
	want := []timelineSeqRange{{2, 2}, {4, 7}, {9, 9}}
	if len(rows) != 1 || rows[0].SeqStart != 2 || rows[0].SeqEnd != 9 || !slices.Equal(rows[0].SourceSeqRanges, want) {
		t.Fatalf("merged lifecycle lost source ranges: %+v", rows)
	}
}

func TestSelectTimelinePageNonmonotoneStarts(t *testing.T) {
	rows := []sdk.TimelineEntry{
		{Seq: 1, Item: sdk.TimelineItem{Type: "user_message"}},
		{Seq: 4, Item: sdk.TimelineItem{Type: "tool_call", CallID: "a"}},
		{Seq: 2, Item: sdk.TimelineItem{Type: "tool_call", CallID: "b"}},
		{Seq: 5, Item: sdk.TimelineItem{Type: "assistant_message"}},
		{Seq: 8, Item: sdk.TimelineItem{Type: "tool_call", CallID: "a", Status: "completed"}},
	}
	all := projectTimelineRows(rows, "projected")
	for _, limit := range []int{1, 2} {
		page := selectTimelinePage(all, "tail", 0, limit, 1, 8)
		var got []int
		for end := 8; ; {
			if page.endSeq != end || page.startSeq > end || len(page.entries) == 0 {
				t.Fatalf("invalid coverage %d..%d, expected through %d", page.startSeq, page.endSeq, end)
			}
			got = append(seqs(page.entries), got...)
			if !page.hasOlder {
				break
			}
			end = page.startSeq - 1
			page = selectTimelinePage(all, "before", page.startSeq, limit, 1, 8)
		}
		if !eq(got, []int{1, 4, 2, 5}) {
			t.Errorf("limit %d yielded %v, want original order [1 4 2 5]", limit, got)
		}
	}
}

type rewoundTimelineSession struct{ *idleStubSession }

func (*rewoundTimelineSession) StreamSeq() int { return 100 }

func TestFetchAgentTimelineRewoundWindow(t *testing.T) {
	srv := newStubFactoryTestServer(t, "pi", "")
	rec := coldAgent(t, srv, "agent_rewound", "pi")
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
		sess := &rewoundTimelineSession{&idleStubSession{}}
		sess.SeedTimeline([]sdk.TimelineEntry{
			{Seq: 4, SeqEnd: 8, Item: sdk.TimelineItem{Type: "tool_call", CallID: "a"}},
			{Seq: 2, Item: sdk.TimelineItem{Type: "tool_call", CallID: "b"}},
			{Seq: 5, Item: sdk.TimelineItem{Type: "assistant_message"}},
		})
		return sess, nil
	}
	for _, projection := range []string{"projected", "canonical"} {
		sink := &recordingSink{}
		srv.handleFetchAgentTimeline(context.Background(), sink, request(t, map[string]any{
			"requestId": "resume", "agentId": rec.ID, "direction": "after", "projection": projection,
			"cursor": map[string]any{"epoch": srv.epoch, "seq": 7},
		}))
		p := responsePayload(t, sink)
		window := p["window"].(map[string]any)
		if window["minSeq"] != float64(2) || window["maxSeq"] != float64(8) || window["nextSeq"] != float64(101) {
			t.Errorf("%s window = %v, want 2..8 and next 101", projection, window)
		}
		if len(p["entries"].([]any)) != 1 || p["startCursor"].(map[string]any)["seq"] != float64(8) || p["endCursor"].(map[string]any)["seq"] != float64(8) {
			t.Errorf("%s missing late update at 8: %v..%v", projection, p["startCursor"], p["endCursor"])
		}
	}
}

func TestFetchAgentTimelineProjectedCoverage(t *testing.T) {
	srv := newStubFactoryTestServer(t, "pi", "")
	rec := coldAgent(t, srv, "agent_pages", "pi")
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
		sess := &idleStubSession{}
		sess.SeedTimeline([]sdk.TimelineEntry{
			{Seq: 1679, Item: sdk.TimelineItem{Type: "user_message", Text: "first"}},
			{Seq: 1681, Item: sdk.TimelineItem{Type: "tool_call", CallID: "slow", Status: "running"}},
			{Seq: 1787, Item: sdk.TimelineItem{Type: "tool_call", CallID: "fast", Status: "running"}},
			{Seq: 1938, Item: sdk.TimelineItem{Type: "user_message", Text: "next"}},
			{Seq: 1952, Item: sdk.TimelineItem{Type: "tool_call", CallID: "fast", Status: "completed"}},
			{Seq: 1960, Item: sdk.TimelineItem{Type: "tool_call", CallID: "slow", Status: "completed"}},
		})
		return sess, nil
	}
	for _, tc := range []struct{ cursor, start, end, itemEnd int }{
		{1938, 1787, 1937, 1952}, {1787, 1681, 1786, 1960}, {1681, 1679, 1680, 1679},
	} {
		sink := &recordingSink{}
		srv.handleFetchAgentTimeline(context.Background(), sink, request(t, map[string]any{
			"requestId": "page", "agentId": rec.ID, "direction": "before", "limit": 1,
			"cursor": map[string]any{"epoch": srv.epoch, "seq": tc.cursor},
		}))
		p := responsePayload(t, sink)
		entries, _ := p["entries"].([]any)
		if len(entries) != 1 {
			t.Fatalf("before(%d): %+v", tc.cursor, p)
		}
		start := p["startCursor"].(map[string]any)["seq"]
		end := p["endCursor"].(map[string]any)["seq"]
		item := entries[0].(map[string]any)
		if start != float64(tc.start) || end != float64(tc.end) || item["seqEnd"] != float64(tc.itemEnd) {
			t.Errorf("before(%d) = %v..%v item end %v, want %d..%d item end %d", tc.cursor, start, end, item["seqEnd"], tc.start, tc.end, tc.itemEnd)
		}
	}
}
