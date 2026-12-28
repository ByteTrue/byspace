package schedule

import (
	"testing"
	"time"
)

func TestCronFindsSparseDatesAcrossYears(t *testing.T) {
	tests := []struct {
		name, expression, after, want string
	}{
		{"leap day beyond one year", "0 9 29 2 *", "2026-10-17T00:00:00Z", "2028-02-29T09:00:00Z"},
		{"century is not a leap year", "0 9 29 2 *", "2097-03-01T00:00:00Z", "2104-02-29T09:00:00Z"},
		{"weekday can match an impossible month day", "0 9 30 2 1", "2026-10-17T00:00:00Z", "2027-02-01T09:00:00Z"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkNextCronInstant(t, cron(tt.expression), tt.after, tt.want)
		})
	}
}

func TestCronFindsLocalTimeAcrossOffsetChanges(t *testing.T) {
	tests := []struct {
		name, expression, zone, after, want string
	}{
		{"spring skips absent wall time", "30 2 * * *", "America/New_York", "2026-03-08T06:59:00Z", "2026-03-09T06:30:00Z"},
		{"annual spring gap skips to next valid year", "30 2 14 3 *", "America/New_York", "2027-03-14T00:00:00Z", "2028-03-14T06:30:00Z"},
		{"first fall occurrence", "30 1 * * *", "America/New_York", "2026-11-01T04:59:00Z", "2026-11-01T05:30:00Z"},
		{"second fall occurrence", "30 1 * * *", "America/New_York", "2026-11-01T05:30:00Z", "2026-11-01T06:30:00Z"},
		{"fall occurrence has passed twice", "30 1 * * *", "America/New_York", "2026-11-01T06:30:00Z", "2026-11-02T06:30:00Z"},
		{"half-hour fall repeat", "45 1 * * *", "Australia/Lord_Howe", "2026-04-04T14:45:00Z", "2026-04-04T15:15:00Z"},
		{"date line skips the entire local date", "0 9 30 12 *", "Pacific/Apia", "2011-12-29T12:00:00Z", "2012-12-29T19:00:00Z"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cadence := Cadence{Type: "cron", Expression: tt.expression, Timezone: tt.zone}
			checkNextCronInstant(t, cadence, tt.after, tt.want)
		})
	}
}

func checkNextCronInstant(t *testing.T, cadence Cadence, afterSource, want string) {
	t.Helper()
	after, err := time.Parse(time.RFC3339, afterSource)
	if err != nil {
		t.Fatal(err)
	}
	if got := nextRun(t, cadence, after).Format(time.RFC3339); got != want {
		t.Fatalf("next = %s, want %s", got, want)
	}
}

func TestSparseCronDoesNotBlockAnotherDueSchedule(t *testing.T) {
	h := newHarness(t)
	h.clock.Set(time.Date(2024, 2, 29, 9, 0, 0, 0, time.UTC))
	runOnCreate := true
	tests := []struct {
		expression, next string
	}{
		{"0 9 29 2 *", "2028-02-29T09:00:00.000Z"},
		{"0 9 * * *", "2024-03-01T09:00:00.000Z"},
	}
	ids := make([]string, 0, len(tests))
	for _, tt := range tests {
		record, err := h.svc.Create(CreateInput{
			Prompt: "disposable fixture", Target: newAgentTarget(),
			Cadence: cron(tt.expression), RunOnCreate: &runOnCreate,
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, record.ID)
	}

	// Drive one tick directly with a fixed clock and fake executor.
	h.svc.Tick()
	h.waitIdle(t)
	for i, id := range ids {
		record, err := h.svc.Inspect(id)
		if err != nil {
			t.Fatal(err)
		}
		if len(record.Runs) != 1 || record.Runs[0].Status != "succeeded" {
			t.Errorf("%q runs = %+v, want one success", tests[i].expression, record.Runs)
		}
		if record.NextRunAt == nil || *record.NextRunAt != tests[i].next {
			t.Errorf("%q did not advance to %s", tests[i].expression, tests[i].next)
		}
	}
}
