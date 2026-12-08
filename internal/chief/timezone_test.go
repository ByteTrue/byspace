package chief

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

func TestManualTimezoneOverridesHostDetection(t *testing.T) {
	cfg := ParseConfigMap(map[string]any{
		"timezoneMode": "manual",
		"timezone":     "Asia/Shanghai",
	})
	if got := cfg.Location().String(); got != "Asia/Shanghai" {
		t.Fatalf("location = %q, want Asia/Shanghai", got)
	}
}

func TestZoneWithoutModePinsIt(t *testing.T) {
	cfg := ParseConfigMap(map[string]any{"timezone": "Asia/Tokyo"})
	if got := cfg.Location().String(); got != "Asia/Tokyo" {
		t.Fatalf("location = %q, want Asia/Tokyo", got)
	}
}

func TestBlankZoneWithoutModeStaysAutomatic(t *testing.T) {
	cfg := ParseConfigMap(map[string]any{"timezone": "  "})
	if cfg.TimezoneMode != TimezoneModeAuto {
		t.Fatalf("mode = %q, want auto", cfg.TimezoneMode)
	}
}

func pinnedTo(zone string) Config {
	return ParseConfigMap(map[string]any{"timezoneMode": "manual", "timezone": zone})
}

func TestTimezoneRoundTripsThroughConfigMap(t *testing.T) {
	cfg := ParseConfigMap(map[string]any{
		"timezoneMode": "manual",
		"timezone":     "Asia/Tokyo",
	})
	again := ParseConfigMap(cfg.ToMap())
	if again.TimezoneMode != "manual" || again.Timezone != "Asia/Tokyo" {
		t.Fatalf("round trip = %q/%q, want manual/Asia/Tokyo", again.TimezoneMode, again.Timezone)
	}
	if got := again.Location().String(); got != "Asia/Tokyo" {
		t.Fatalf("location after round trip = %q, want Asia/Tokyo", got)
	}
}

func TestAutoModeUsesTheHostTimezone(t *testing.T) {
	t.Setenv("TZ", "Asia/Tokyo")
	cfg := ParseConfigMap(map[string]any{
		"timezoneMode": "auto",
		"timezone":     "Asia/Shanghai",
	})
	if got := cfg.Location().String(); got != "Asia/Tokyo" {
		t.Fatalf("location = %q, want Asia/Tokyo", got)
	}
}

func TestDetectHostTimezonePrefersTZ(t *testing.T) {
	t.Setenv("TZ", "Asia/Tokyo")
	if got := DetectHostTimezone(); got != "Asia/Tokyo" {
		t.Fatalf("detected = %q, want Asia/Tokyo", got)
	}
}

func TestDetectHostTimezoneSkipsUnusableCandidates(t *testing.T) {
	got := detectHostTimezone([]string{"Not/AZone", "Local", "  ", "Asia/Tokyo"})
	if got != "Asia/Tokyo" {
		t.Fatalf("detected = %q, want Asia/Tokyo", got)
	}
}

func TestDetectHostTimezoneFallsBackToUTCWhenNothingIsUsable(t *testing.T) {
	got := detectHostTimezone([]string{"Not/AZone", "Local", ""})
	if got != "UTC" {
		t.Fatalf("detected = %q, want UTC", got)
	}
}

func TestWindowsZoneKeysMapToIANAZones(t *testing.T) {
	for key, want := range map[string]string{
		"China Standard Time":     "Asia/Shanghai",
		"Singapore Standard Time": "Asia/Singapore",
		"Romance Standard Time":   "Europe/Paris",
		"Pacific Standard Time":   "America/Los_Angeles",
		"UTC":                     "Etc/UTC",
	} {
		if got := ianaZoneForWindowsKey(key); got != want {
			t.Fatalf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestUnknownWindowsZoneKeyHasNoIANAZone(t *testing.T) {
	if got := ianaZoneForWindowsKey("Middle Earth Standard Time"); got != "" {
		t.Fatalf("unknown key = %q, want empty", got)
	}
}

func TestZoneNameFromLocaltimeLink(t *testing.T) {
	for target, want := range map[string]string{
		"/usr/share/zoneinfo/Asia/Shanghai":      "Asia/Shanghai",
		"/var/db/timezone/zoneinfo/Europe/Paris": "Europe/Paris",
		"/etc/localtime":                         "",
	} {
		if got := zoneNameFromLocaltimeLink(target); got != want {
			t.Fatalf("%s = %q, want %q", target, got, want)
		}
	}
}

func TestCronSkillDocumentsTheDefaultTimezone(t *testing.T) {
	skill := MustReadEmbeddedTemplate("skills/cron/SKILL.md")
	if !strings.Contains(skill, "Chief timezone") {
		t.Fatalf("cron skill does not document the default timezone")
	}
}

func TestNoTemplateNamesAnIANATimezone(t *testing.T) {
	ianaZone := regexp.MustCompile(`\b(Africa|America|Antarctica|Arctic|Asia|Atlantic|Australia|Europe|Indian|Pacific)/[A-Za-z_]+`)
	err := fs.WalkDir(embeddedTemplates, "templates", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		data, err := embeddedTemplates.ReadFile(path)
		if err != nil {
			return err
		}
		if match := ianaZone.Find(data); match != nil {
			t.Errorf("%s names the timezone %q", path, match)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
