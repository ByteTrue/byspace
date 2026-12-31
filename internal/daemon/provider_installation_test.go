package daemon

import (
	"reflect"
	"testing"
)

// Pure snapshot fixtures. No CLI lookup, account or connection is needed.
func TestCodexInstallationPresentation(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  result
	}{
		{"disabled", result{"enabled": false}},
		{"unsupported", result{"options": result{}}},
		{"custom", result{"command": []any{"custom"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := new(access)
			a.sessions.instances = result{"codex": tc.cfg}
			blocked := result{"provider": "codex", "status": "unavailable", "enabled": tc.name != "disabled", "error": "Disabled or unsupported Codex configuration"}
			for _, pair := range []struct{ lookup, want string }{{"ready", "installed"}, {"unavailable", "not_installed"}} {
				raw := result{"status": pair.lookup}
				got := a.installationInspection("codex", blocked, raw, false)
				if !reflect.DeepEqual(got, result{"status": pair.want}) {
					t.Fatalf("lookup %s: %v", pair.lookup, got)
				}
				if a.codexInstance("codex") || blocked["status"] != "unavailable" || raw["status"] != pair.lookup {
					t.Fatal("inspection changed runtime eligibility or snapshot")
				}
				if a.installationInspection("other", blocked, raw, false)["status"] != "not_installed" {
					t.Fatal("unrelated provider inherited Codex status")
				}
			}
		})
	}
}
