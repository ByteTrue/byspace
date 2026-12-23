package providers

import "testing"

func TestMuseApprovalModeDefaultsAndValidation(t *testing.T) {
	cases := map[string]string{"": "onRequest", "onRequest": "onRequest", "promptUnmatched": "promptUnmatched", "denyUnmatched": "denyUnmatched", "allowAll": "allowAll", "unknown": "onRequest"}
	for input, want := range cases {
		if got := museApprovalMode(input); got != want {
			t.Fatalf("mode %q = %q, want %q", input, got, want)
		}
	}
}
