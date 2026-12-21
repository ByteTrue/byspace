package providers

import "testing"

func TestMuseProviderSpecIsOptInNativeMSP(t *testing.T) {
	spec := GetProviderSpec("muse")
	if spec.Protocol != "msp" || spec.Binary != "muse" || len(spec.DefaultArgs) != 0 {
		t.Fatalf("spec=%+v", spec)
	}
}
