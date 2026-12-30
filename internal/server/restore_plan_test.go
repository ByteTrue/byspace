package server

import "testing"

type restoreIn = struct {
	Mode            string `json:"mode"`
	Resume          *bool  `json:"resume"`
	ScrollbackLines *int   `json:"scrollbackLines"`
	Size            *struct {
		Rows int `json:"rows"`
		Cols int `json:"cols"`
	} `json:"size"`
}

func intPtr(v int) *int { return &v }

// The three modes exist because catching up is a trade: replaying bytes is exact but unbounded,
// a snapshot is bounded but loses scrollback fidelity. Without the distinction every reconnect
// received both.
func TestPlanTerminalRestoreModes(t *testing.T) {
	cases := []struct {
		name string
		in   *restoreIn
		want terminalRestorePlan
	}{
		{
			name: "no restore sends one retained screen",
			in:   nil,
			want: terminalRestorePlan{scrollbackLines: 1000},
		},
		{
			name: "live replays only",
			in:   &restoreIn{Mode: "live"},
			want: terminalRestorePlan{live: true, scrollbackLines: 1000},
		},
		{
			name: "visible-snapshot bounds scrollback",
			in:   &restoreIn{Mode: "visible-snapshot", ScrollbackLines: intPtr(50)},
			want: terminalRestorePlan{scrollbackLines: 50},
		},
		{
			name: "visible-snapshot defaults to 200 lines",
			in:   &restoreIn{Mode: "visible-snapshot"},
			want: terminalRestorePlan{scrollbackLines: 200},
		},
		{
			name: "visible-snapshot clamps to 1000",
			in:   &restoreIn{Mode: "visible-snapshot", ScrollbackLines: intPtr(99999)},
			want: terminalRestorePlan{scrollbackLines: 1000},
		},
		{
			name: "full-snapshot includes all retained rows",
			in:   &restoreIn{Mode: "full-snapshot"},
			want: terminalRestorePlan{scrollbackLines: 1000},
		},
	}
	for _, tc := range cases {
		got := planTerminalRestore(tc.in)
		if got != tc.want {
			t.Fatalf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
}
