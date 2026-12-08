package chief

import "testing"

// Dream runs every two hours by default, with no minimum-entry threshold and with neither a cron
// expression nor a model override until one is configured.
func TestDreamConfigDefaults(t *testing.T) {
	cfg := DefaultConfig()
	if !cfg.Dream.Enabled {
		t.Fatal("Dream is disabled by default")
	}
	if cfg.Dream.IntervalHours != 2 {
		t.Fatalf("default dream interval = %d hours, want 2", cfg.Dream.IntervalHours)
	}
	if cfg.Dream.Cron != "" || cfg.Dream.ModelOverride != "" {
		t.Fatalf("default dream config names a cron or a model: %#v", cfg.Dream)
	}
	dream, ok := cfg.ToMap()["dream"].(map[string]any)
	if !ok {
		t.Fatal("config map has no dream block")
	}
	if _, present := dream["minEntries"]; present {
		t.Fatalf("config map still carries minEntries: %#v", dream)
	}
}

// A minimum-entry key left behind by an older daemon is ignored, whatever its value, and is not
// written back.
func TestDreamConfigIgnoresStaleMinEntries(t *testing.T) {
	for _, stale := range []any{6, -1, "six", nil} {
		cfg := ParseConfigMap(map[string]any{"dream": map[string]any{"intervalHours": 3, "minEntries": stale}})
		if cfg.Dream.IntervalHours != 3 {
			t.Fatalf("stale minEntries %v changed the dream config: %#v", stale, cfg.Dream)
		}
		if _, present := cfg.ToMap()["dream"].(map[string]any)["minEntries"]; present {
			t.Fatalf("stale minEntries %v is written back", stale)
		}
	}
}

// The cron expression and the model override survive a round trip through the config map, and a
// blank value means "not set".
func TestDreamCronAndModelOverrideRoundTrip(t *testing.T) {
	cfg := ParseConfigMap(map[string]any{"dream": map[string]any{
		"cron":          " 0 3 * * * ",
		"modelOverride": " anthropic/claude-haiku-4-5 ",
	}})
	if cfg.Dream.Cron != "0 3 * * *" {
		t.Fatalf("dream cron = %q", cfg.Dream.Cron)
	}
	if cfg.Dream.ModelOverride != "anthropic/claude-haiku-4-5" {
		t.Fatalf("dream model override = %q", cfg.Dream.ModelOverride)
	}
	if again := ParseConfigMap(cfg.ToMap()); again.Dream != cfg.Dream {
		t.Fatalf("round trip changed the dream config: %#v -> %#v", cfg.Dream, again.Dream)
	}

	blank := ParseConfigMap(map[string]any{"dream": map[string]any{"cron": "   ", "modelOverride": ""}})
	if blank.Dream.Cron != "" || blank.Dream.ModelOverride != "" {
		t.Fatalf("blank dream cron or model override was kept: %#v", blank.Dream)
	}
	if again := ParseConfigMap(blank.ToMap()); again.Dream != blank.Dream {
		t.Fatalf("round trip changed the blank dream config: %#v -> %#v", blank.Dream, again.Dream)
	}
}
