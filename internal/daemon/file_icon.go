package daemon

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/png"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

func (d *directoryTx) projectIcon(r directoryRequest) (result, error) {
	out := result{"icon": nil, "error": nil}
	var id, root string
	var desc []byte
	query := "SELECT id,root,descriptor FROM projects WHERE id=?"
	key := r.ProjectID
	if r.Type == "project_icon_request" {
		query = "SELECT id,root,descriptor FROM projects WHERE root=?"
		key = r.Cwd
		out["cwd"] = key
	} else {
		out["projectId"] = key
	}
	if r.Type == "project.icon.set.request" {
		out["accepted"] = false
	}
	if err := d.QueryRow(query, key).Scan(&id, &root, &desc); err != nil {
		if r.Type == "project_icon_request" && d.QueryRow("SELECT cwd FROM workspaces WHERE cwd=? AND archived IS NULL", key).Scan(&root) == nil {
			out["icon"] = d.a.automaticIcon(root)
			return out, nil
		}
		out["error"] = "Project not found"
		return out, nil
	}
	if r.Type != "project.icon.set.request" {
		var icon avatar
		if d.QueryRow("SELECT data,mime FROM project_icons WHERE project=?", id).Scan(&icon.Data, &icon.MIME) == nil {
			out["icon"] = icon
		} else {
			out["icon"] = d.a.automaticIcon(root)
		}
		return out, nil
	}
	var rev any
	var err error
	switch r.iconSource.Type {
	case "automatic":
		_, err = d.Exec("DELETE FROM project_icons WHERE project=?", id)
	case "upload":
		icon, reason := uploadedProjectIcon(r.iconSource.Data)
		if reason != "" {
			out["error"] = reason
			return out, nil
		}
		rev = opaque("icon")
		_, err = d.Exec("INSERT OR REPLACE INTO project_icons VALUES(?,?,?)", id, icon.Data, icon.MIME)
	default:
		out["error"] = "Invalid icon source"
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	var project result
	if err = json.Unmarshal(desc, &project); err != nil {
		return nil, err
	}
	project["projectCustomIconRevision"] = rev
	if err = d.updateProject(project); err != nil {
		return nil, err
	}
	out["accepted"] = true
	return out, nil
}

const (
	maxProjectIconBytes = 512 << 10
	maxProjectIconSide  = 1024
	iconSizeError       = "Icon must be 512 KB or smaller"
	iconShapeError      = "Icon must be a square image up to 1024\u00d71024"
	iconFormatError     = "Unsupported or invalid icon file"
)

func uploadedProjectIcon(data string) (avatar, string) {
	if len(data) == 0 || len(data) > base64.StdEncoding.EncodedLen(maxProjectIconBytes) {
		return avatar{}, iconSizeError
	}
	b, err := base64.StdEncoding.Strict().DecodeString(data)
	if err != nil {
		return avatar{}, iconFormatError
	}
	if len(b) == 0 || len(b) > maxProjectIconBytes {
		return avatar{}, iconSizeError
	}

	if bytes.HasPrefix(b, []byte{0, 0, 1, 0}) {
		b = projectIconPNGFrame(b)
		if b == nil {
			return avatar{}, iconFormatError
		}
	}
	var width, height int
	var mime string
	if bytes.HasPrefix(b, []byte("RIFF")) {
		var ok bool
		width, height, ok = projectWebPSize(b)
		if !ok {
			return avatar{}, iconFormatError
		}
		mime = "image/webp"
	} else {
		cfg, format, e := image.DecodeConfig(bytes.NewReader(b))
		if e != nil || (format != "png" && format != "jpeg" && format != "gif") {
			return avatar{}, iconFormatError
		}
		width, height, mime = cfg.Width, cfg.Height, "image/"+format
	}
	if width < 1 || width != height || width > maxProjectIconSide {
		return avatar{}, iconShapeError
	}
	return avatar{Data: base64.StdEncoding.EncodeToString(b), MIME: mime}, ""
}

// Inspect only simple single-frame WebP headers, as in PASEO. Require the
// declared RIFF and padded chunk lengths to match the bounded upload.
func projectWebPSize(b []byte) (int, int, bool) {
	le := binary.LittleEndian
	if len(b) < 30 || string(b[:4]) != "RIFF" || int(le.Uint32(b[4:])) != len(b)-8 || string(b[8:12]) != "WEBP" {
		return 0, 0, false
	}
	n := int(le.Uint32(b[16:]))
	if n < 1 || n+n%2 != len(b)-20 {
		return 0, 0, false
	}
	switch string(b[12:16]) {
	case "VP8 ":
		// Key frame with a start code and a bounded first partition.
		tag := le.Uint32(b[20:]) & 0xffffff
		if n <= 10 || tag&1 != 0 || tag>>5 == 0 || int(tag>>5) >= n-10 || string(b[23:26]) != "\x9d\x01\x2a" {
			return 0, 0, false
		}
		return int(le.Uint16(b[26:]) & 0x3fff), int(le.Uint16(b[28:]) & 0x3fff), true
	case "VP8L":
		bits := le.Uint32(b[21:])
		if b[20] != 0x2f || bits>>29 != 0 {
			return 0, 0, false
		}
		return int(bits&0x3fff) + 1, int((bits>>14)&0x3fff) + 1, true
	}
	return 0, 0, false
}

// Inspect directory entries only, then decode just the largest PNG frame.
// ICO encodes a 256-pixel side as zero. No bitmap or cursor decoding.
func projectIconPNGFrame(b []byte) []byte {
	if len(b) < 6 || !bytes.HasPrefix(b, []byte{0, 0, 1, 0}) {
		return nil
	}
	le := binary.LittleEndian
	end := 6 + 16*int(le.Uint16(b[4:]))
	if end > len(b) {
		return nil
	}
	var best []byte
	var width, height int
	for i := 6; i < end; i += 16 {
		e := b[i : i+16]
		offset, size := int(le.Uint32(e[12:])), int(le.Uint32(e[8:]))
		if offset < end || offset > len(b) || size <= 0 || size > len(b)-offset {
			return nil
		}
		frame := b[offset : offset+size]
		w, h := int(e[0]), int(e[1])
		if w == 0 {
			w = 256
		}
		if h == 0 {
			h = 256
		}
		if w > width && bytes.HasPrefix(frame, []byte("\x89PNG\r\n\x1a\n")) {
			best, width, height = frame, w, h
		}
	}
	if best == nil {
		return nil
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(best))
	if err != nil || cfg.Width != width || cfg.Height != height {
		return nil
	}
	reader := bytes.NewReader(best)
	if _, err = png.Decode(reader); err != nil || reader.Len() != 0 {
		return nil
	}
	return best
}

func (a *access) automaticIcon(cwd string) *avatar {
	root, e := a.openWorkspaceRoot(cwd)
	if e != nil {
		return nil
	}
	defer root.Close()
	for _, dir := range []string{"public", "static", "priv/static", "assets", "images", "img", "."} {
		if _, e := safeEntry(root, dir); e != nil {
			continue
		}
		entries, e := fs.ReadDir(root.FS(), dir)
		if e != nil {
			continue
		}
		for _, pattern := range []string{"favicon.svg", "favicon.png", "favicon-*.svg", "favicon-*.png", "favico.svg", "favico.png", "icon.svg", "icon.png", "app-icon.svg", "app-icon.png", "apple-touch-icon*.png", "icon-*.png", "android-chrome-*.png", "safari-pinned-tab.svg", "mstile-*.png", "logo.svg", "logo.png", "favicon.ico", "favico.ico"} {
			for _, entry := range entries {
				if ok, _ := path.Match(pattern, entry.Name()); !ok {
					continue
				}
				_, b, e := readEntry(root, path.Join(dir, entry.Name()), 32<<10)
				if e != nil {
					continue
				}
				mime := http.DetectContentType(b)
				if mime == "image/x-icon" {
					if frame := projectIconPNGFrame(b); frame != nil {
						b, mime = frame, "image/png"
					}
				}
				if path.Ext(pattern) == ".svg" && strings.Contains(string(b), "<svg") {
					mime = "image/svg+xml"
				}
				if strings.HasPrefix(mime, "image/") {
					return &avatar{Data: base64.StdEncoding.EncodeToString(b), MIME: mime}
				}
			}
		}
	}
	return nil
}
