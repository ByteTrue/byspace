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

type testIconFrame struct {
	side, bits int
	data       []byte
}

func testBitmapFrame(n, bits int) testIconFrame {
	stride := (n*(bits/8) + 3) &^ 3
	b := make([]byte, 40+n*(stride+4*((n+31)/32)))
	le := binary.LittleEndian
	le.PutUint32(b, 40)
	le.PutUint32(b[4:], uint32(n))
	le.PutUint32(b[8:], uint32(2*n))
	le.PutUint16(b[12:], 1)
	le.PutUint16(b[14:], uint16(bits))
	le.PutUint32(b[20:], uint32(n*stride))
	// Bottom-up BGR gradient, opaque with a zero AND mask.
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			p := b[40+(n-1-y)*stride+x*(bits/8):]
			p[0], p[1], p[2] = byte(x), byte(y), byte(n)
			if bits == 32 {
				p[3] = 255
			}
		}
	}
	return testIconFrame{n, bits, b}
}

func testIconDirectory(frames ...testIconFrame) []byte {
	b := make([]byte, 6+16*len(frames))
	b[2] = 1
	le := binary.LittleEndian
	le.PutUint16(b[4:], uint16(len(frames)))
	for i, f := range frames {
		e := b[6+16*i:]
		e[0], e[1], e[4], e[6] = byte(f.side), byte(f.side), 1, byte(f.bits)
		le.PutUint32(e[8:], uint32(len(f.data)))
		le.PutUint32(e[12:], uint32(len(b)))
		b = append(b, f.data...)
	}
	return b
}

func TestProjectIconBitmapFrames(t *testing.T) {
	small, large := testBitmapFrame(16, 32), testBitmapFrame(32, 32)
	rgb, padded := testBitmapFrame(16, 24), testBitmapFrame(17, 24)
	pngFrame := testIconFrame{16, 8, iconPNG(t, 16, 16)}
	for _, tc := range []struct {
		name   string
		frames []testIconFrame
		size   int
		want   testIconFrame
	}{
		{"twoSizes", []testIconFrame{small, large}, 5430, large},
		{"small32", []testIconFrame{small}, 1150, small},
		{"rgb24", []testIconFrame{rgb}, 894, rgb},
		{"padded24", []testIconFrame{padded}, 1014, padded},
		{"largestFirst", []testIconFrame{large, rgb}, 0, large},
		{"preferPNG", []testIconFrame{large, pngFrame}, 0, pngFrame},
		{"pngOnly", []testIconFrame{pngFrame}, 0, pngFrame},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := testIconDirectory(tc.frames...)
			if tc.size != 0 && len(b) != tc.size {
				t.Fatalf("fixture length %d", len(b))
			}
			t.Logf("%d bytes, sha256 %x", len(b), sha256.Sum256(b))
			enc := base64.StdEncoding.EncodeToString
			want, mime := enc(b), "image/x-icon"
			if tc.want.bits == 8 {
				want, mime = enc(tc.want.data), "image/png"
			}
			if v, msg := uploadedProjectIcon(enc(b)); msg != "" || v.MIME != mime || v.Data != want {
				t.Errorf("format: %q %q", msg, v.MIME)
			}
			if v := automaticImage("favicon.ico", b); v == nil || v.MIME != mime || v.Data != want {
				t.Error("automatic format or bytes differ")
			}
			if tc.want.bits == 8 {
				return
			}
			p := bitmapIconPixels(b)
			n := tc.want.side
			if len(p) != 4*n*n {
				t.Fatalf("expected %d pixels, got %d", n*n, len(p)/4)
			}
			for i := 0; i < n*n; i++ {
				q := p[4*i : 4*i+4]
				if q[0] != byte(i%n) || q[1] != byte(i/n) || q[2] != byte(n) || (tc.want.bits == 32 && q[3] != 255) {
					t.Fatalf("pixel %d: %v", i, q)
				}
			}
			t.Logf("verified %d pixels, %d bpp source", n*n, tc.want.bits)
		})
	}
}
