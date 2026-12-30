// Package schedule computes the next local calendar slot for daemon schedules.
package schedule

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Windows and minimal containers need the IANA database too.
)

type Cadence struct {
	Type       string `json:"type"`
	Expression string `json:"expression,omitempty"`
	Timezone   string `json:"timezone,omitempty"`
	EveryMs    int64  `json:"everyMs,omitempty"`
}

type field [60]bool

func (f *field) parse(source string, lo, hi int) error {
	for _, part := range strings.Split(source, ",") {
		base, n, stepped := strings.Cut(part, "/")
		step := 1
		if stepped {
			step, _ = strconv.Atoi(n)
			if step < 1 || strconv.Itoa(step) != n || (base != "*" && !strings.Contains(base, "-")) {
				return errors.New("invalid step")
			}
		}
		start, end := lo, hi
		if base != "*" {
			s, e, rng := strings.Cut(base, "-")
			if !rng {
				e = s
			}
			var err error
			start, err = strconv.Atoi(s)
			if err != nil || strings.HasPrefix(s, "+") {
				return errors.New("invalid value")
			}
			end, err = strconv.Atoi(e)
			if err != nil || strings.HasPrefix(e, "+") || start < lo || end > hi || start > end {
				return errors.New("invalid range")
			}
		}
		for i := start; i <= end; i += min(step, 60) {
			f[i] = true
		}
	}
	return nil
}

// Next searches forward in real time. At an offset transition recompute
// local fields so missing minutes vanish and repeated minutes can fire twice.
func (c Cadence) Next(after time.Time) (time.Time, error) {
	if c.Type == "every" && c.EveryMs > 0 && c.EveryMs <= 9223372036854 {
		return after.Add(time.Duration(c.EveryMs) * time.Millisecond), nil
	}
	parts := strings.Fields(c.Expression)
	if c.Type != "cron" || len(parts) != 5 {
		return time.Time{}, errors.New("Cron expressions must have 5 fields")
	}
	loc, e := time.LoadLocation(c.Timezone)
	if e != nil || c.Timezone == "Local" {
		return time.Time{}, fmt.Errorf("Invalid cron time zone: %s", c.Timezone)
	}
	var fields [5]field
	for i, b := range [][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 6}} {
		if e := fields[i].parse(parts[i], b[0], b[1]); e != nil {
			return time.Time{}, fmt.Errorf("Invalid cron field %d: %w", i+1, e)
		}
	}
	either := !strings.HasPrefix(parts[2], "*") && !strings.HasPrefix(parts[4], "*")
	t := after.In(loc).Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(400, 0, 2)
	for t.Before(limit) {
		day, week := fields[2][t.Day()], fields[4][t.Weekday()]
		minutes := 1
		switch {
		case !fields[3][t.Month()] || !(day && week || either && (day || week)):
			minutes = 1440 - t.Hour()*60 - t.Minute()
		case !fields[1][t.Hour()]:
			minutes = 60 - t.Minute()
		case fields[0][t.Minute()]:
			return t.UTC(), nil
		}
		next := t.Add(time.Duration(minutes) * time.Minute)
		if _, end := t.ZoneBounds(); !end.IsZero() && end.After(t) && end.Before(next) {
			next = end
		}
		t = next
	}
	return time.Time{}, fmt.Errorf("Unable to compute next run time for cron expression: %s", c.Expression)
}
