package chief

import "testing"

// The idle window is 15 minutes unless the config says otherwise: a Chief session that has been
// quiet for that long archives a checkpoint on its own.
func TestSessionTTLDefaultsToFifteenMinutes(t *testing.T) {
	if got := DefaultConfig().SessionTTLMinutes; got != 15 {
		t.Fatalf("default sessionTtlMinutes = %d, want 15", got)
	}
	if got := ParseConfigMap(nil).SessionTTLMinutes; got != 15 {
		t.Fatalf("parsed sessionTtlMinutes = %d, want 15", got)
	}
	if got := ParseConfigMap(map[string]any{"model": "x"}).SessionTTLMinutes; got != 15 {
		t.Fatalf("sessionTtlMinutes beside other keys = %d, want 15", got)
	}
}

// 0 turns idle archiving off instead of falling back to the default.
func TestSessionTTLReadsItsKeyAndZero(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  map[string]any
		want int
	}{
		{"int", map[string]any{"sessionTtlMinutes": 5}, 5},
		{"json number", map[string]any{"sessionTtlMinutes": float64(9)}, 9},
		{"zero disables", map[string]any{"sessionTtlMinutes": 0}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ParseConfigMap(tc.raw).SessionTTLMinutes; got != tc.want {
				t.Fatalf("sessionTtlMinutes = %d, want %d", got, tc.want)
			}
		})
	}
}

// A hand-edited config can carry a value config validation would have refused. It must not turn
// into an endless window or an instant archive: the default stands.
func TestSessionTTLIgnoresUnusableValues(t *testing.T) {
	for _, raw := range []map[string]any{
		{"sessionTtlMinutes": -5},
		{"sessionTtlMinutes": 1.5},
		{"sessionTtlMinutes": "15"},
		{"sessionTtlMinutes": true},
	} {
		if got := ParseConfigMap(raw).SessionTTLMinutes; got != 15 {
			t.Fatalf("%v -> sessionTtlMinutes = %d, want the default 15", raw, got)
		}
	}
}

// ToMap writes the key ParseConfigMap reads, so a config written back keeps the window.
func TestSessionTTLToMapRoundTrips(t *testing.T) {
	out := ParseConfigMap(map[string]any{"sessionTtlMinutes": 3}).ToMap()
	if out["sessionTtlMinutes"] != 3 {
		t.Fatalf("ToMap sessionTtlMinutes = %v, want 3", out["sessionTtlMinutes"])
	}
	if got := ParseConfigMap(out).SessionTTLMinutes; got != 3 {
		t.Fatalf("round-tripped sessionTtlMinutes = %d, want 3", got)
	}
	if got := ParseConfigMap(DefaultConfig().ToMap()).SessionTTLMinutes; got != 15 {
		t.Fatalf("round-tripped default sessionTtlMinutes = %d, want 15", got)
	}
}
