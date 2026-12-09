//go:build windows

package chief

import "testing"

func TestWindowsRegistryZoneIsLoadable(t *testing.T) {
	candidates := systemTimezoneCandidates()
	if len(candidates) == 0 {
		t.Skip("host has no TimeZoneKeyName")
	}
	for _, candidate := range candidates {
		if _, ok := loadZone(candidate); !ok {
			t.Fatalf("registry candidate %q is not a loadable zone", candidate)
		}
	}
}
