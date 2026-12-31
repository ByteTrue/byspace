package daemon

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func previewPNG(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 640, 640))
	draw.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	if err := enc.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Check just the in-memory conditional response. No writer, socket or
// transfer callback runs in this test.
func previewDecision(t *testing.T, a *access, r fileRequest) string {
	t.Helper()
	root, e := a.fileRoot(r.Cwd)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	p := &peer{queue: make(chan outbound, 1)}
	a.binaryRead(p, r, root, result{})
	select {
	case event := <-p.queue:
		if event.transfer != nil {
			return "changed"
		}
		v := object(object(event.frame["message"])["payload"])
		if v["notModified"] == true && v["revision"] == r.IfRevision && v["error"] == nil {
			return "unchanged"
		}
		if v["error"] != nil && v["notModified"] != true {
			return "error"
		}
		t.Fatal(v)
	default:
		t.Fatal("missing decision")
	}
	return ""
}

func TestLocalPreviewReplacement(t *testing.T) {
	red, blue := color.RGBA{R: 255, A: 255}, color.RGBA{B: 255, A: 255}
	for _, tc := range []struct {
		name     string
		one, two []byte
	}{
		{"sample.png", previewPNG(t, red), previewPNG(t, blue)},
		{"small.txt", []byte("one"), []byte("two")},
		{"limit.bin", bytes.Repeat([]byte("a"), 1<<20), bytes.Repeat([]byte("b"), 1<<20)},
		{"over.bin", bytes.Repeat([]byte("a"), 1<<20+1), bytes.Repeat([]byte("b"), 1<<20+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := ordinaryStore(t)
			a.home = t.TempDir()
			dir, e := filepath.EvalSymlinks(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			headExec(t, a.db, "UPDATE workspaces SET cwd=? WHERE id='w'", dir)
			r := fileRequest{Cwd: dir, Path: tc.name, MaxBytes: int64(len(tc.one))}
			stamp := time.Unix(1700000000, 0)
			file := filepath.Join(dir, r.Path)
			write := func(name string, b []byte) os.FileInfo {
				if e := os.WriteFile(name, b, 0600); e != nil {
					t.Fatal(e)
				}
				if e := os.Chtimes(name, stamp, stamp); e != nil {
					t.Fatal(e)
				}
				// Windows path-based FileInfo may defer fetching the file ID until
				// SameFile, after the name has already been replaced. Capture it now.
				f, e := os.Open(name)
				if e != nil {
					t.Fatal(e)
				}
				defer f.Close()
				st, e := f.Stat()
				if e != nil {
					t.Fatal(e)
				}
				return st
			}
			checkPixel := func(want color.RGBA) {
				if tc.name != "sample.png" {
					return
				}
				f, e := os.Open(file)
				if e != nil {
					t.Fatal(e)
				}
				defer f.Close()
				im, e := png.Decode(f)
				if e != nil {
					t.Fatal(e)
				}
				got := color.RGBAModel.Convert(im.At(320, 320))
				if got != want || im.Bounds() != image.Rect(0, 0, 640, 640) {
					t.Fatal(got, im.Bounds())
				}
				t.Logf("PNG %v pixel %v", im.Bounds(), got)
			}
			version := func() string {
				v := a.fileVersion(r)
				if v["status"] != "ready" || str(v["revision"]) == "" || v["size"] != r.MaxBytes {
					t.Fatal(v)
				}
				return str(v["revision"])
			}
			before := write(file, tc.one)
			checkPixel(red)
			r.IfRevision = version()
			if version() != r.IfRevision || previewDecision(t, a, r) != "unchanged" {
				t.Fatal("unstable after reopen")
			}
			temp := filepath.Join(dir, "replacement")
			write(temp, tc.two)
			if e := os.Rename(temp, file); e != nil {
				t.Fatal(e)
			}
			after, e := os.Stat(file)
			if e != nil {
				t.Fatal(e)
			}
			if os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
				t.Fatal("expected a new identity with identical size and time")
			}
			checkPixel(blue)
			now := version()
			decision := previewDecision(t, a, r)
			t.Logf("%d bytes, identity changed, same mtime, revision changed=%t decision=%s", before.Size(), now != r.IfRevision, decision)
			if now == r.IfRevision || decision != "changed" {
				t.Error("stale replacement")
			}
			r.IfRevision = now
			if previewDecision(t, a, r) != "unchanged" {
				t.Fatal("reopened replacement")
			}
			later := stamp.Add(time.Minute)
			if e := os.Chtimes(file, later, later); e != nil {
				t.Fatal(e)
			}
			if version() == now || previewDecision(t, a, r) != "changed" {
				t.Fatal("mtime change missed")
			}
			r.IfRevision = version()
			r.MaxBytes--
			if previewDecision(t, a, r) != "error" {
				t.Fatal("limit")
			}
			r.Path = "missing"
			if previewDecision(t, a, r) != "error" {
				t.Fatal("missing")
			}
		})
	}
}
func TestLocalPreviewOrder(t *testing.T) {
	dir := t.TempDir()
	root, e := os.OpenRoot(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	for _, name := range []string{"Beta", "alpha", "Zebra", "demo", "README", "readMe2", "Apple", "apple2", "zzz"} {
		if e := root.WriteFile(name, nil, 0600); e != nil {
			t.Fatal(e)
		}
		stamp := time.Unix(1700000000, 0)
		if name == "zzz" {
			stamp = stamp.Add(time.Minute)
		}
		if e := os.Chtimes(filepath.Join(dir, name), stamp, stamp); e != nil {
			t.Fatal(e)
		}
	}
	o, e := listEntries(root, ".")
	if e != nil {
		t.Fatal(e)
	}
	var got []string
	for _, row := range o["entries"].([]result) {
		got = append(got, str(row["name"]))
	}
	if strings.Join(got, ",") != "zzz,alpha,Apple,apple2,Beta,demo,README,readMe2,Zebra" {
		t.Fatal(got)
	}
}
func TestLocalPreviewZip(t *testing.T) {
	root, e := os.OpenRoot(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	for _, name := range []string{"empty.ZIP", "empty.txt"} {
		if e := root.WriteFile(name, nil, 0600); e != nil {
			t.Fatal(e)
		}
		v, e := describeFile(root, fileRequest{Path: name})
		if e != nil {
			t.Fatal(e)
		}
		kind, mime := "text", "text/plain"
		if name == "empty.ZIP" {
			kind, mime = "binary", "application/zip"
		}
		if v["kind"] != kind || v["mimeType"] != mime {
			t.Error(v)
		}
	}
}
