package daemon

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"testing"
)

func TestLocalProjectIconBitmap(t *testing.T) {
	b := make([]byte, 4286)
	copy(b, []byte{0, 0, 1, 0, 1, 0, 32, 32, 0, 0, 1, 0, 32, 0})
	for off, value := range map[int]uint32{14: 4264, 18: 22, 22: 40, 26: 32, 30: 64, 34: 1 | 32<<16, 46: 3780, 50: 3780} {
		binary.LittleEndian.PutUint32(b[off:], value)
	}
	for i := 0; i < 1024; i++ {
		p := b[62+i*4:]
		p[3] = 255
		if i >= 512 {
			p[2] = 255
		} else {
			p[0] = 255
		}
	}
	t.Logf("synthetic ICO %x", sha256.Sum256(b))
	t.Run("pixels", func(t *testing.T) {
		p := bitmapIconPixels(b)
		if len(p) != 4096 {
			t.Fatal("missing decoded pixels")
		}
		for i := 0; i < 1024; i++ {
			red, blue := byte(255), byte(0)
			if i >= 512 {
				red, blue = blue, red
			}
			if p[i*4] != blue || p[i*4+1] != 0 || p[i*4+2] != red || p[i*4+3] != 255 {
				t.Fatalf("pixel %d: %v", i, p[i*4:i*4+4])
			}
		}
	})
	t.Run("upload", func(t *testing.T) {
		data := base64.StdEncoding.EncodeToString(b)
		v, msg := uploadedProjectIcon(data)
		if msg != "" || v.MIME != "image/x-icon" || v.Data != data {
			t.Error(msg, v.MIME)
		}
	})
	t.Run("automatic", func(t *testing.T) {
		if v := automaticImage("favicon.ico", b); v == nil || v.MIME != "image/x-icon" || v.Data != base64.StdEncoding.EncodeToString(b) {
			t.Error("missing or changed icon")
		}
	})
	t.Run("reopen", func(t *testing.T) {
		custom := append([]byte(nil), b...)
		custom[62] = 128
		checkIconPersistence(t, b, b, custom, "image/x-icon")
	})
	for label, offset := range map[string]int{"rectangle": 7, "offset": 18, "depth": 36, "compression": 38, "mismatch": 26, "palette": 54, "length": 14, "mask": 30, "imageSize": 42} {
		t.Run(label, func(t *testing.T) {
			bad := append([]byte(nil), b...)
			bad[offset]++
			if _, msg := uploadedProjectIcon(base64.StdEncoding.EncodeToString(bad)); msg == "" || automaticImage("favicon.ico", bad) != nil {
				t.Fatal("accepted inconsistent bitmap")
			}
		})
	}
}
