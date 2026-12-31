package daemon

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

func iconDiscoveryFixture(t *testing.T) (*directoryTx, string) {
	t.Helper()
	d := localDirectoryFixture(t)
	d.a = &access{home: t.TempDir()}
	root := t.TempDir()
	if _, err := d.Exec(uploadSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec("UPDATE projects SET root=?,descriptor=json_set(descriptor,'$.projectRootPath',?) WHERE id='p'", root, root); err != nil {
		t.Fatal(err)
	}
	return d, root
}

func putTestIcon(t *testing.T, root, name string, data []byte) {
	t.Helper()
	target := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func checkDiscoveredIcon(t *testing.T, d *directoryTx, r directoryRequest, want []byte) {
	t.Helper()
	out, err := d.run(r)
	if err != nil || out["error"] != nil {
		t.Fatal(err, out["error"])
	}
	var v avatar
	switch i := out["icon"].(type) {
	case avatar:
		v = i
	case *avatar:
		if i != nil {
			v = *i
		}
	}
	if want == nil && v.Data == "" && v.MIME == "" {
		return
	}
	if want == nil || v.Data != base64.StdEncoding.EncodeToString(want) || v.MIME != "image/png" {
		t.Errorf("got %s (%d encoded bytes), expected %d PNG bytes", v.MIME, len(v.Data), len(want))
	}
}

func TestLocalProjectIconDiscovery(t *testing.T) {
	square, other, rect := iconPNG(t, 16, 16), iconPNG(t, 32, 32), iconPNG(t, 24, 12)
	for _, tc := range []struct {
		name  string
		files map[string][]byte
		want  []byte
	}{
		{"empty", nil, nil},
		{"logo", map[string][]byte{"logo.png": square}, square},
		{"rectangle", map[string][]byte{"favicon.png": rect}, nil},
		{"continue", map[string][]byte{"favicon.png": rect, "logo.png": square}, square},
		{"packages", map[string][]byte{"packages/demo/public/favicon.png": square}, square},
		{"apps", map[string][]byte{"apps/demo/assets/icon.png": square}, square},
		{"packageRoot", map[string][]byte{"packages/demo/icon.png": square}, square},
		{"priority", map[string][]byte{"public/favicon.png": square, "packages/demo/public/favicon.png": other}, square},
		{"beforeRoot", map[string][]byte{"favicon.png": other, "packages/demo/public/favicon.png": square}, square},
		{"skipRectangle", map[string][]byte{"packages/demo/public/favicon.png": rect, "logo.png": square}, square},
		{"noRecursion", map[string][]byte{"packages/demo/extra/public/favicon.png": square}, nil},
		{"ignoreBuild", map[string][]byte{"apps/build/public/favicon.png": square}, nil},
		{"maxSize", map[string][]byte{"favicon.png": iconPadded(square, 32<<10)}, iconPadded(square, 32<<10)},
		{"tooLarge", map[string][]byte{"favicon.png": iconPadded(square, 32<<10+1), "logo.png": other}, other},
		{"tooWide", map[string][]byte{"favicon.png": iconPNG(t, 1025, 1025)}, nil},
		{"icoRectangle", map[string][]byte{"favicon.ico": iconICO(t, rect)}, nil},
		{"brokenPNG", map[string][]byte{"favicon.png": square[:33], "logo.png": other}, other},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, root := iconDiscoveryFixture(t)
			for name, b := range tc.files {
				putTestIcon(t, root, name, b)
			}
			checkDiscoveredIcon(t, d, directoryRequest{Type: "project.icon.get.request", ProjectID: "p"}, tc.want)
		})
	}
}

// Magic bytes determine the type, including PNGs saved as favicon.ico.
func TestLocalProjectIconRasterPixels(t *testing.T) {
	for _, kind := range []string{"png", "jpeg", "gif", "ico-png"} {
		t.Run(kind, func(t *testing.T) {
			d, root := iconDiscoveryFixture(t)
			img := image.NewGray(image.Rect(0, 0, 16, 16))
			var out bytes.Buffer
			var err error
			expected := kind
			switch kind {
			case "png":
				out.Write(iconPNG(t, 16, 16))
			case "jpeg":
				err = jpeg.Encode(&out, img, nil)
			case "gif":
				err = gif.Encode(&out, img, nil)
			case "ico-png":
				out.Write(iconICO(t, iconPNG(t, 16, 16)))
				expected = "png"
			}
			if err != nil {
				t.Fatal(err)
			}
			putTestIcon(t, root, "favicon.ico", out.Bytes())
			res, err := d.run(directoryRequest{Type: "project.icon.get.request", ProjectID: "p"})
			if err != nil {
				t.Fatal(err)
			}
			icon, ok := res["icon"].(*avatar)
			if !ok || icon == nil || icon.MIME != "image/"+expected {
				t.Fatal("missing raster or incorrect MIME")
			}
			raw, err := base64.StdEncoding.DecodeString(icon.Data)
			if err != nil {
				t.Fatal(err)
			}
			decoded, format, err := image.Decode(bytes.NewReader(raw))
			if err != nil || format != expected || decoded.Bounds() != img.Bounds() {
				t.Fatal("pixel decode", format, err)
			}
			r, g, b, a := decoded.At(8, 8).RGBA()
			if r != 0 || g != 0 || b != 0 || a != 65535 {
				t.Fatal("unexpected sample", r, g, b, a)
			}
		})
	}
}

func TestLocalProjectIconDirectoryLookup(t *testing.T) {
	d, root := iconDiscoveryFixture(t)
	auto, custom := iconPNG(t, 32, 32), iconPNG(t, 16, 16)
	putTestIcon(t, root, "logo.png", auto)
	set := func(s avatarSource) {
		t.Helper()
		out, err := d.run(directoryRequest{Type: "project.icon.set.request", ProjectID: "p", iconSource: s})
		if err != nil || out["accepted"] != true {
			t.Fatal(err, out)
		}
	}
	set(avatarSource{Type: "upload", Data: base64.StdEncoding.EncodeToString(custom)})
	byID := directoryRequest{Type: "project.icon.get.request", ProjectID: "p"}
	checkDiscoveredIcon(t, d, byID, custom)
	checkDiscoveredIcon(t, d, directoryRequest{Type: "project_icon_request", Cwd: root}, auto)
	checkDiscoveredIcon(t, d, byID, custom)
	set(avatarSource{Type: "automatic"})
	checkDiscoveredIcon(t, d, byID, auto)
}

func TestLocalProjectIconPackageLimit(t *testing.T) {
	d, root := iconDiscoveryFixture(t)
	for i := 0; i < 17; i++ {
		if err := os.MkdirAll(filepath.Join(root, "packages", fmt.Sprintf("demo%02d", i)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	putTestIcon(t, root, "packages/demo16/public/favicon.png", iconPNG(t, 16, 16))
	other := iconPNG(t, 32, 32)
	putTestIcon(t, root, "logo.png", other)
	checkDiscoveredIcon(t, d, directoryRequest{Type: "project.icon.get.request", ProjectID: "p"}, other)
}
