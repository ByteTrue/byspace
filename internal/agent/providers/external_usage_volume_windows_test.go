//go:build windows

package providers

import "testing"

func TestUsageKeyNativeVolumeLocality(t *testing.T) {
	for _, target := range []string{`\Device\HarddiskVolume4`, `\Device\CdRom0`} {
		if !localUsageVolume(target) {
			t.Fatal("native local volume rejected")
		}
	}
	for _, target := range []string{`\Device\Mup\server\share`, `\Device\LanmanRedirector\server\share`, `\??\UNC\server\share`, `\??\C:\alias`, `\Device\UnknownRedirector`, `\Device\HarddiskVolume4\redirect`, `\Device\HarddiskVolumeBad`} {
		if localUsageVolume(target) {
			t.Fatal("unverified or redirected native volume accepted")
		}
	}
}
