package chief

import (
	"testing"
	"time"
)

func TestParseAtTimeReadsNaiveTimesInTheChiefTimezone(t *testing.T) {
	// 15:00 in Asia/Shanghai is 07:00 UTC, 15:00 in America/New_York is 19:00 UTC.
	for zone, want := range map[string]time.Time{
		"Asia/Shanghai":    time.Date(2026, 5, 1, 7, 0, 0, 0, time.UTC),
		"America/New_York": time.Date(2026, 5, 1, 19, 0, 0, 0, time.UTC),
	} {
		loc := pinnedTo(zone).Location()
		for _, raw := range []string{"2026-05-01 15:00", "2026-05-01 15:00:00", "2026-05-01T15:00", "2026-05-01T15:00:00"} {
			got, err := ParseAtTime(raw, loc)
			if err != nil {
				t.Fatalf("ParseAtTime(%q, %s): %v", raw, zone, err)
			}
			if !got.Equal(want) {
				t.Fatalf("ParseAtTime(%q, %s) = %s, want %s", raw, zone, got, want)
			}
		}
	}
}

func TestResolveCronSessionKey(t *testing.T) {
	tests := []struct {
		name   string
		jobKey string
		cfg    TelegramConfig
		want   string
	}{
		{"explicit wins", "telegram:7:topic:9", TelegramConfig{DefaultSessionKey: "telegram:1", DefaultChatID: 42}, "telegram:7:topic:9"},
		{"trim explicit", " main ", TelegramConfig{}, "main"},
		{"telegram default key", "", TelegramConfig{DefaultSessionKey: "telegram:1"}, "telegram:1"},
		{"telegram default chat", "", TelegramConfig{DefaultChatID: 42}, "telegram:42"},
		{"falls back to main", "", TelegramConfig{}, MainSessionKey},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := ResolveCronSessionKey(test.jobKey, test.cfg); got != test.want {
				t.Fatalf("ResolveCronSessionKey(%q, %+v) = %q, want %q", test.jobKey, test.cfg, got, test.want)
			}
		})
	}
	if MainSessionKey != "main" {
		t.Fatalf("MainSessionKey = %q, want main", MainSessionKey)
	}
}

func TestParseAtTimeKeepsAnExplicitZone(t *testing.T) {
	want := time.Date(2026, 5, 1, 6, 0, 0, 0, time.UTC)
	for _, zone := range []string{"Asia/Shanghai", "America/New_York"} {
		got, err := ParseAtTime("2026-05-01T15:00:00+09:00", pinnedTo(zone).Location())
		if err != nil {
			t.Fatalf("ParseAtTime with Chief zone %s: %v", zone, err)
		}
		if !got.Equal(want) {
			t.Fatalf("ParseAtTime with Chief zone %s = %s, want %s", zone, got, want)
		}
	}
}
