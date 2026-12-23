package providers

import (
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"testing"
)

func TestMuseUsageNotificationCachesAndEmitsUsage(t *testing.T) {
	s := &MuseSession{id: "m", subs: map[int]func(map[string]any){}, timeline: []sdk.TimelineEntry{}}
	var got map[string]any
	s.OnEvent(func(e map[string]any) {
		if e["type"] == "usage_updated" {
			got = e
		}
	})
	s.handleNotification("session/tokenUsage", map[string]any{"sessionId": "m", "cumulative": map[string]any{"promptTokens": 12.0, "outputTokens": 7.0, "cacheReadTokens": 3.0, "cost": map[string]any{"usd": 0.4, "partial": false}}})
	u := s.Usage(nil)
	if u == nil || u.InputTokens != 12 || u.OutputTokens != 7 || u.CachedInputTokens != 3 || u.TotalCostUSD != 0.4 || got == nil {
		t.Fatalf("usage=%+v event=%v", u, got)
	}
}
