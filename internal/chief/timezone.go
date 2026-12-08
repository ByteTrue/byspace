package chief

import (
	"log/slog"
	"os"
	"strings"
	"time"

	_ "time/tzdata" // zone names must resolve on hosts without a system zone database
)

const (
	TimezoneModeAuto   = "auto"
	TimezoneModeManual = "manual"
)

// DetectHostTimezone returns the host zone as an IANA name, or UTC when the host zone cannot be determined.
func DetectHostTimezone() string {
	return detectHostTimezone(hostTimezoneCandidates())
}

// Location is the zone Chief schedules run in.
func (c Config) Location() *time.Location {
	if c.TimezoneMode == TimezoneModeManual {
		if loc, ok := loadZone(c.Timezone); ok {
			return loc
		}
		slog.Warn("chief: pinned timezone is not a known IANA zone, using the host zone", "timezone", c.Timezone)
	}
	loc, _ := loadZone(DetectHostTimezone()) // detection only yields names that load, UTC included
	return loc
}

func detectHostTimezone(candidates []string) string {
	for _, candidate := range candidates {
		if _, ok := loadZone(candidate); ok {
			return strings.TrimSpace(candidate)
		}
	}
	return "UTC"
}

func hostTimezoneCandidates() []string {
	var candidates []string
	if tz := strings.TrimPrefix(strings.TrimSpace(os.Getenv("TZ")), ":"); tz != "" {
		candidates = append(candidates, tz)
	}
	return append(candidates, systemTimezoneCandidates()...)
}

// zoneNameFromLocaltimeLink extracts the zone name from an /etc/localtime symlink target such as /usr/share/zoneinfo/Asia/Shanghai.
func zoneNameFromLocaltimeLink(target string) string {
	idx := strings.LastIndex(target, "zoneinfo/")
	if idx < 0 {
		return ""
	}
	return strings.TrimSpace(target[idx+len("zoneinfo/"):])
}

func loadZone(name string) (*time.Location, bool) {
	name = strings.TrimSpace(name)
	if name == "" || name == "Local" {
		return nil, false
	}
	loc, err := time.LoadLocation(name)
	return loc, err == nil
}
