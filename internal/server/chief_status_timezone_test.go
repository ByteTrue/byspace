package server

import (
	"testing"

	"github.com/ByteTrue/byspace/internal/chief"
)

// The settings card for Chief memory and archiving shows the zone Chief actually schedules in,
// which is not always the pinned one: an unknown pin or an auto mode falls back to the host zone.
func TestChiefStatusPayloadReportsEffectiveTimezone(t *testing.T) {
	hostZone := chief.DetectHostTimezone()

	cases := []struct {
		name     string
		chiefCfg map[string]any
		wantZone string
		wantMode string
	}{
		{
			name:     "an unset timezone is auto on the host zone",
			chiefCfg: nil,
			wantZone: hostZone,
			wantMode: chief.TimezoneModeAuto,
		},
		{
			name:     "a manual pin wins",
			chiefCfg: map[string]any{"timezoneMode": chief.TimezoneModeManual, "timezone": "Asia/Shanghai"},
			wantZone: "Asia/Shanghai",
			wantMode: chief.TimezoneModeManual,
		},
		{
			name:     "a zone written without a mode pins it",
			chiefCfg: map[string]any{"timezone": "Europe/Berlin"},
			wantZone: "Europe/Berlin",
			wantMode: chief.TimezoneModeManual,
		},
		{
			name:     "auto ignores a leftover pin",
			chiefCfg: map[string]any{"timezoneMode": chief.TimezoneModeAuto, "timezone": "Asia/Shanghai"},
			wantZone: hostZone,
			wantMode: chief.TimezoneModeAuto,
		},
		{
			name:     "an unknown pin falls back to the host zone",
			chiefCfg: map[string]any{"timezoneMode": chief.TimezoneModeManual, "timezone": "Mars/Olympus"},
			wantZone: hostZone,
			wantMode: chief.TimezoneModeManual,
		},
		{
			name:     "a mode the daemon would reject runs as auto",
			chiefCfg: map[string]any{"timezoneMode": "local", "timezone": "Asia/Shanghai"},
			wantZone: hostZone,
			wantMode: chief.TimezoneModeAuto,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newTestServer(t, t.TempDir())
			if tc.chiefCfg != nil {
				srv.store.SaveDaemonConfig(map[string]any{"chief": tc.chiefCfg})
			}
			bridge := newChiefBridge(srv)

			payload := bridge.StatusPayload(false)

			if got := payload["timezone"]; got != tc.wantZone {
				t.Fatalf("timezone = %v, want %q", got, tc.wantZone)
			}
			if got := payload["timezoneMode"]; got != tc.wantMode {
				t.Fatalf("timezoneMode = %v, want %q", got, tc.wantMode)
			}
		})
	}
}
