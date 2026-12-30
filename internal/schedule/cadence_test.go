package schedule_test

import (
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/schedule"
)

func TestNext(t *testing.T) {
	for _, tc := range []struct{ expr, zone, from, want string }{
		{"0 9 * * 1-5", "", "2026-03-06T09:00:00Z", "2026-03-09T09:00:00Z"},
		{"30 2 * * *", "America/New_York", "2026-03-07T07:30:00Z", "2026-03-09T06:30:00Z"},
		{"30 1 * * *", "America/New_York", "2026-11-01T05:30:00Z", "2026-11-01T06:30:00Z"},
		{"*/15 8,9 1 * 1", "Asia/Kathmandu", "2026-03-02T02:16:00Z", "2026-03-02T02:30:00Z"},
	} {
		from, _ := time.Parse(time.RFC3339, tc.from)
		got, e := (schedule.Cadence{Type: "cron", Expression: tc.expr, Timezone: tc.zone}).Next(from)
		if e != nil || got.UTC().Format(time.RFC3339) != tc.want {
			t.Fatal(tc, got, e)
		}
	}
	for _, expr := range []string{"0 0 31 2 *", "0/10 * * * *", "* * * * 7", "* * * *", "* 25 * * *"} {
		if _, e := (schedule.Cadence{Type: "cron", Expression: expr}).Next(time.Now()); e == nil {
			t.Fatal(expr)
		}
	}
}
