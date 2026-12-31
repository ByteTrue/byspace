package daemon

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func iconPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func iconICO(t *testing.T, frames ...[]byte) []byte {
	t.Helper()
	b := make([]byte, 6+16*len(frames))
	b[2] = 1
	binary.LittleEndian.PutUint16(b[4:], uint16(len(frames)))
	for i, p := range frames {
		cfg, err := png.DecodeConfig(bytes.NewReader(p))
		if err != nil {
			t.Fatal(err)
		}
		e := b[6+16*i:]
		e[0], e[1], e[4], e[6] = byte(cfg.Width), byte(cfg.Height), 1, 8
		binary.LittleEndian.PutUint32(e[8:], uint32(len(p)))
		binary.LittleEndian.PutUint32(e[12:], uint32(len(b)))
		b = append(b, p...)
	}
	return b
}

// Add an ancillary PNG chunk before IEND so the exact limit is a valid image.
func iconPadded(p []byte, n int) []byte {
	chunk := make([]byte, n-len(p))
	binary.BigEndian.PutUint32(chunk, uint32(len(chunk)-12))
	copy(chunk[4:], "paDd")
	binary.BigEndian.PutUint32(chunk[len(chunk)-4:], crc32.ChecksumIEEE(chunk[4:len(chunk)-4]))
	b := append([]byte{}, p[:len(p)-12]...)
	return append(append(b, chunk...), p[len(p)-12:]...)
}

func TestLocalProjectIconUpload(t *testing.T) {
	d := localDirectoryFixture(t)
	if _, err := d.Exec(uploadSchema); err != nil {
		t.Fatal(err)
	}
	small, big := iconPNG(t, 16, 16), iconPNG(t, 256, 256)
	var j, g bytes.Buffer
	img := image.NewGray(image.Rect(0, 0, 8, 8))
	if err := jpeg.Encode(&j, img, nil); err != nil {
		t.Fatal(err)
	}
	if err := gif.Encode(&g, img, nil); err != nil {
		t.Fatal(err)
	}
	enc := base64.StdEncoding.EncodeToString
	const invalid = "Unsupported or invalid icon file"
	const size = "Icon must be 512 KB or smaller"
	const square = "Icon must be a square image up to 1024\u00d71024"
	// Solid #336699 samples generated offline using the workspace's sharp encoder.
	const lossy = "UklGRjgAAABXRUJQVlA4ICwAAADwAQCdASoIAAgAAUAmJaACdLoB+AAETAAA/u+9V/43bjDfgu/33oDeBgAAAA=="
	const lossless = "UklGRh4AAABXRUJQVlA4TBEAAAAvB8ABAAdQs840s/+BiOh/AAA="
	for _, tc := range []struct{ name, data, mime, reason string }{
		{"png", enc(small), "image/png", ""}, {"gif", enc(g.Bytes()), "image/gif", ""}, {"jpeg", enc(j.Bytes()), "image/jpeg", ""},
		{"ico", enc(iconICO(t, small, big, small)), "image/png", ""},
		{"vp8", lossy, "image/webp", ""}, {"vp8l", lossless, "image/webp", ""},
		{"maxBytes", enc(iconPadded(small, 512<<10)), "image/png", ""},
		{"maxPixels", enc(iconPNG(t, 1024, 1024)), "image/png", ""},
		{"overBytes", enc(iconPadded(small, 512<<10+1)), "", size},
		{"empty", "", "", size}, {"invalidBase64", "%%%", "", invalid},
		{"svg", enc([]byte("<svg/>")), "", invalid},
		{"rectangle", enc(iconPNG(t, 12, 13)), "", square},
		{"overPixels", enc(iconPNG(t, 1025, 1025)), "", square},
		{"icoRectangle", enc(iconICO(t, iconPNG(t, 16, 8))), "", square},
		{"truncatedICO", enc(iconICO(t, small)[:22]), "", invalid},
		{"webpRectangle", "UklGRh4AAABXRUJQVlA4TBEAAAAvB8AAAAdQs840s/+BiOh/AAA=", "", square},
		{"webpLarge", "UklGRlAAAABXRUJQVlA4TEQAAAAvAAQAAQdQs840s/8BAUnS//2BEf3P+M9//vOf//znP//5z3/+85///Oc///nPf/7zn//85z//+c9//vOf//znP///BA==", "", square},
		{"truncatedWebP", lossy[:40], "", invalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := d.projectHead
			out, e := d.run(directoryRequest{Type: "project.icon.set.request", ProjectID: "p", iconSource: avatarSource{Type: "upload", Data: tc.data}})
			if e != nil {
				t.Fatal(e)
			}
			if tc.reason != "" {
				if out["accepted"] != false || out["error"] != tc.reason || before != d.projectHead {
					t.Errorf("expected %q, got %v", tc.reason, out)
				}
				return
			}
			if out["accepted"] != true || d.projectHead != before+1 {
				t.Fatal(out)
			}
			want := tc.data
			if tc.name == "ico" {
				want = enc(big)
			}
			var data, mime string
			if e = d.QueryRow("SELECT data,mime FROM project_icons WHERE project='p'").Scan(&data, &mime); e != nil || data != want || mime != tc.mime {
				t.Errorf("stored %q, %v", mime, e)
			}
		})
	}
}

func TestLocalProjectIconPersistence(t *testing.T) {
	checkIconPersistence(t, iconICO(t, iconPNG(t, 32, 32)), iconPNG(t, 32, 32), iconPNG(t, 16, 16), "image/png")
}

func checkIconPersistence(t *testing.T, fileBytes, auto, custom []byte, mime string) {
	home, root := t.TempDir(), t.TempDir()
	file := filepath.Join(home, "icons.db")

	if e := os.WriteFile(filepath.Join(root, "favicon.ico"), fileBytes, 0600); e != nil {
		t.Fatal(e)
	}
	// Close the synthetic DB between edits and reads.
	step := func(source avatarSource, want []byte, customized bool) {
		t.Helper()
		db, e := sql.Open("sqlite3", file)
		if e != nil {
			t.Fatal(e)
		}
		defer db.Close()
		tx, e := db.Begin()
		if e != nil {
			t.Fatal(e)
		}
		defer tx.Rollback()
		d := &directoryTx{Tx: tx, a: &access{home: home}}
		if _, e = tx.Exec(`CREATE TABLE IF NOT EXISTS projects(id TEXT PRIMARY KEY,root TEXT,seq INTEGER,descriptor TEXT);
 CREATE TABLE IF NOT EXISTS workspaces(project TEXT,archived TEXT,descriptor TEXT);
 CREATE TABLE IF NOT EXISTS directory_state(project_head INTEGER);` + uploadSchema); e != nil {
			t.Fatal(e)
		}
		if _, e = tx.Exec(`INSERT OR IGNORE INTO projects VALUES('p',?,0,'{"projectId":"p"}')`, root); e != nil {
			t.Fatal(e)
		}
		if source.Type != "" {
			out, e := d.run(directoryRequest{Type: "project.icon.set.request", ProjectID: "p", iconSource: source})
			if e != nil || out["accepted"] != true {
				t.Fatal(out, e)
			}
			if source.Type == "upload" {
				// A later failed edit must leave the saved bytes and revision intact.
				previous := d.projectHead
				rejected, e := d.run(directoryRequest{Type: "project.icon.set.request", ProjectID: "p", iconSource: avatarSource{Type: "upload", Data: base64.StdEncoding.EncodeToString(iconPNG(t, 4, 8))}})
				if e != nil || rejected["accepted"] != false || d.projectHead != previous {
					t.Fatal(rejected, e)
				}
			}
		} else {
			out, e := d.run(directoryRequest{Type: "project.icon.get.request", ProjectID: "p"})
			if e != nil {
				t.Fatal(e)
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
			if v.MIME != mime || v.Data != base64.StdEncoding.EncodeToString(want) {
				t.Fatalf("unexpected restored icon %q", v.MIME)
			}
			var rev sql.NullString
			if e = tx.QueryRow("SELECT json_extract(descriptor,'$.projectCustomIconRevision') FROM projects WHERE id='p'").Scan(&rev); e != nil || rev.Valid != customized {
				t.Fatal(rev, e)
			}
		}
		if e = tx.Commit(); e != nil {
			t.Fatal(e)
		}
	}
	step(avatarSource{Type: "upload", Data: base64.StdEncoding.EncodeToString(custom)}, nil, false)
	step(avatarSource{}, custom, true)
	step(avatarSource{Type: "automatic"}, nil, false)
	step(avatarSource{}, auto, false)
}
