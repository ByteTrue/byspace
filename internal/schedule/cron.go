package schedule

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	// Cron cadences carry an IANA time zone. Windows has no system zone database, so without the
	// embedded copy every schedule with a time zone fails to compute its next run there.
	_ "time/tzdata"
)

// Cron expression parsing, ported from @bytetrue/protocol/schedule/cron-expression, and next-run
// computation, ported from server/schedule/cron.ts. Error messages match Node's: the client shows
// them as they come.

type cronBounds struct {
	min, max int
	name     string
}

var cronFields = []cronBounds{
	{0, 59, "minute"},
	{0, 23, "hour"},
	{1, 31, "day-of-month"},
	{1, 12, "month"},
	{0, 6, "day-of-week"},
}

// cronMatcher is one parsed field.
type cronMatcher map[int]bool

func (m cronMatcher) matches(value int) bool { return m[value] }

// parsedCron is a full five-field expression.
type parsedCron struct {
	minute, hour, dayOfMonth, month, dayOfWeek cronMatcher
	hasWildcardDay                             bool
}

var (
	cronRangePattern       = regexp.MustCompile(`^(\d+)-(\d+)$`)
	cronNumberPattern      = regexp.MustCompile(`^\d+$`)
	cronNumericStepPattern = regexp.MustCompile(`^\d+/`)
)

// ParseCron parses a five-field cron expression.
func ParseCron(expr string) (*parsedCron, error) {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return nil, errors.New("Cron expressions must have 5 fields")
	}
	matchers := make([]cronMatcher, 5)
	for i, field := range fields {
		m, err := parseCronField(field, cronFields[i])
		if err != nil {
			return nil, err
		}
		matchers[i] = m
	}
	return &parsedCron{
		minute:     matchers[0],
		hour:       matchers[1],
		dayOfMonth: matchers[2],
		month:      matchers[3],
		dayOfWeek:  matchers[4],
		// A day field beginning with * is wildcarded, including stepped forms.
		hasWildcardDay: strings.HasPrefix(fields[2], "*") || strings.HasPrefix(fields[4], "*"),
	}, nil
}

// parseCronField handles a comma-separated list of `*`, `N`, `A-B`, each with an optional /step.
// A step on a single value is ignored when evaluating legacy schedules.
func parseCronField(source string, bounds cronBounds) (cronMatcher, error) {
	trimmed := strings.TrimSpace(source)
	if trimmed == "" {
		return nil, fmt.Errorf("Invalid cron %s field", bounds.name)
	}
	out := make(cronMatcher, bounds.max-bounds.min+1)

	for _, rawPart := range strings.Split(trimmed, ",") {
		part := strings.TrimSpace(rawPart)
		if part == "" {
			return nil, fmt.Errorf("Invalid cron %s field", bounds.name)
		}
		base, step, err := splitCronStep(part, bounds)
		if err != nil {
			return nil, err
		}

		if base == "*" {
			for value := bounds.min; value <= bounds.max; value += step {
				out[value] = true
			}
			continue
		}
		if match := cronRangePattern.FindStringSubmatch(base); match != nil {
			start, _ := strconv.Atoi(match[1])
			end, _ := strconv.Atoi(match[2])
			if start > end || start < bounds.min || end > bounds.max {
				return nil, fmt.Errorf("Invalid cron %s range", bounds.name)
			}
			for value := start; value <= end; value += step {
				out[value] = true
			}
			continue
		}
		if !cronNumberPattern.MatchString(base) {
			return nil, fmt.Errorf("Invalid cron %s value", bounds.name)
		}
		value, convErr := strconv.Atoi(base)
		if convErr != nil || value < bounds.min || value > bounds.max {
			return nil, fmt.Errorf("Invalid cron %s value", bounds.name)
		}
		out[value] = true
	}
	return out, nil
}

// splitCronStep separates the base from an optional /step.
func splitCronStep(part string, bounds cronBounds) (base string, step int, err error) {
	pieces := strings.Split(part, "/")
	if len(pieces) > 2 {
		return "", 0, fmt.Errorf("Invalid cron %s step", bounds.name)
	}
	base = pieces[0]
	step = 1
	if len(pieces) == 2 {
		stepText := strings.TrimSpace(pieces[1])
		parsed, convErr := strconv.Atoi(stepText)
		if convErr != nil || parsed <= 0 || strconv.Itoa(parsed) != stepText {
			return "", 0, fmt.Errorf("Invalid cron %s step", bounds.name)
		}
		step = parsed
	}
	return base, step, nil
}

func (cron *parsedCron) matchesDay(local time.Time) bool {
	monthDay := cron.dayOfMonth.matches(local.Day())
	weekDay := cron.dayOfWeek.matches(int(local.Weekday()))
	if cron.hasWildcardDay {
		return monthDay && weekDay
	}
	return monthDay || weekDay
}

// loadCronZone resolves a cadence's IANA time zone.
func loadCronZone(timeZone string) (*time.Location, error) {
	// "Local" is the host's zone, which is not a time zone name a schedule can carry.
	if timeZone == "Local" {
		return nil, fmt.Errorf("Invalid cron time zone: %s", timeZone)
	}
	loc, err := time.LoadLocation(timeZone)
	if err != nil {
		return nil, fmt.Errorf("Invalid cron time zone: %s", timeZone)
	}
	return loc, nil
}

// ValidateCadence checks a cadence supplied on create or update. A cron step requires a wildcard
// or range, and an interval must be a positive number of milliseconds.
//
// Ported from validateScheduleCadence plus the protocol schema the Node store parses every record
// with: a zero interval would fire on every tick.
func ValidateCadence(cadence Cadence) error {
	if err := validateStoredCadence(cadence); err != nil {
		return err
	}
	if cadence.Type == "cron" {
		return validateCronNumericSteps(cadence.Expression)
	}
	return nil
}

// validateStoredCadence also accepts legacy cron expressions with numeric steps.
func validateStoredCadence(cadence Cadence) error {
	switch cadence.Type {
	case "every":
		if cadence.EveryMs <= 0 {
			return errors.New("everyMs must be a positive integer")
		}
		if cadence.EveryMs > math.MaxInt64/int64(time.Millisecond) {
			return errors.New("everyMs exceeds the maximum supported duration")
		}
		return nil
	case "cron":
		if _, err := ParseCron(cadence.Expression); err != nil {
			return err
		}
		if cadence.Timezone != "" {
			if _, err := loadCronZone(cadence.Timezone); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("Invalid schedule cadence type: %q", cadence.Type)
	}
}

// validateCronNumericSteps assumes the expression has already been parsed successfully.
func validateCronNumericSteps(expression string) error {
	for i, field := range strings.Fields(expression) {
		for _, part := range strings.Split(field, ",") {
			if cronNumericStepPattern.MatchString(part) {
				return fmt.Errorf("Invalid cron %s step: use * or a range before /", cronFields[i].name)
			}
		}
	}
	return nil
}

const (
	cronDay = 24 * time.Hour
	// The Gregorian calendar's dates and weekdays repeat every 400 years.
	// The extra days cover UTC days that straddle the cycle in a local time zone.
	cronSearchDays = 146097 + 2
)

// ComputeNextRunAt returns the next fire time strictly after `after`.
//
// Cron expressions are evaluated in their time zone (UTC by default).
// If both day fields are restricted, either may match. If either is wildcarded, both must match.
func ComputeNextRunAt(cadence Cadence, after time.Time) (time.Time, error) {
	if cadence.Type == "every" {
		// Recovery can encounter an invalid saved interval before any write
		// validates it. A zero or wrapped duration can stall the entire clock.
		if err := validateStoredCadence(cadence); err != nil {
			return time.Time{}, err
		}
		return after.Add(time.Duration(cadence.EveryMs) * time.Millisecond), nil
	}
	cron, err := ParseCron(cadence.Expression)
	if err != nil {
		return time.Time{}, err
	}
	loc := time.UTC
	if cadence.Timezone != "" {
		if loc, err = loadCronZone(cadence.Timezone); err != nil {
			return time.Time{}, err
		}
	}

	firstMinute := after.UTC().Truncate(time.Minute).Add(time.Minute)
	firstDay := firstMinute.Truncate(cronDay)
	limit := firstDay.AddDate(0, 0, cronSearchDays)
	for day := firstDay; day.Before(limit); day = day.Add(cronDay) {
		if !cron.mayMatchUTCDate(day, loc) {
			continue
		}
		start := day
		if start.Before(firstMinute) {
			start = firstMinute
		}
		if next, found := cron.nextMatchInDay(start, day.Add(cronDay), loc); found {
			return next, nil
		}
	}
	return time.Time{}, fmt.Errorf("Unable to compute next run time for cron expression: %s", cadence.Expression)
}

func (cron *parsedCron) matchesDate(date time.Time) bool {
	return cron.month.matches(int(date.Month())) && cron.matchesDay(date)
}

func (cron *parsedCron) mayMatchUTCDate(day time.Time, loc *time.Location) bool {
	if cron.matchesDate(day) {
		return true
	}
	if loc == time.UTC {
		return false
	}
	// An IANA offset can move part of a UTC day onto either adjacent local date.
	return cron.matchesDate(day.Add(-cronDay)) || cron.matchesDate(day.Add(cronDay))
}

func (cron *parsedCron) nextMatchInDay(start, end time.Time, loc *time.Location) (time.Time, bool) {
	// Walk UTC minutes only on candidate dates. This visits both occurrences of a
	// repeated wall time and never invents a minute in a gap.
	for cursor := start; cursor.Before(end); cursor = cursor.Add(time.Minute) {
		local := cursor.In(loc)
		if cron.minute.matches(local.Minute()) &&
			cron.hour.matches(local.Hour()) &&
			cron.matchesDate(local) {
			return cursor, true
		}
	}
	return time.Time{}, false
}
