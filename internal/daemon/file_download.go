package daemon

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"time"
)

type download struct {
	request  fileRequest
	revision string
	until    time.Time
}

// For small editable files use the same content revision as the save path.
// Larger files are streamed from an open handle with a bounded sniff buffer.
func describeFile(root *os.Root, r fileRequest) (result, error) {
	st, e := safeEntry(root, r.Path)
	if e != nil {
		return nil, e
	}
	if !st.Mode().IsRegular() {
		return nil, outsideWorkspace
	}
	if r.MaxBytes > 0 && st.Size() > r.MaxBytes {
		return nil, tooLarge
	}
	if st.Size() <= 1<<20 {
		v, _, e := readEntry(root, r.Path, 1<<20)
		return v, e
	}
	f, e := openRegular(root, r.Path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	const sampleSize = 8192
	b, e := io.ReadAll(io.LimitReader(f, sampleSize))
	if e != nil {
		return nil, e
	}
	// Use the same checked handle as the sniff. A replacement can preserve
	// both size and mtime. Keep device and file identifiers out of the response.
	current, e := f.Stat()
	if e != nil {
		return nil, e
	}
	if current.Size() != st.Size() || !current.ModTime().Equal(st.ModTime()) || len(b) != sampleSize {
		return nil, changedFile
	}
	device, index, e := previewIdentity(f, current)
	if e != nil {
		return nil, e
	}
	metadata := fmt.Sprintf("%d:%d:%d:%d", device, index, current.Size(), current.ModTime().UnixNano())
	revision := fmt.Sprintf("large:%x", sha256.Sum256([]byte(metadata)))
	k, m := classify(r.Path, b)
	return result{"path": r.Path, "kind": k, "mimeType": m, "size": st.Size(), "modifiedAt": fileDate(st), "revision": revision}, nil
}

func (a *access) openDownload(p *peer, d download) (*os.File, result, error) {
	if !a.peers[p] || !a.caller(p).can("workspace.read") {
		return nil, nil, denied
	}
	root, e := a.readRoot(p, &d.request)
	if e != nil {
		return nil, nil, e
	}
	defer root.Close()
	if _, err := safeEntry(root, d.request.Path); err != nil {
		return nil, nil, err
	}
	f, e := openRegular(root, d.request.Path)
	if e != nil {
		return nil, nil, e
	}
	st, e := f.Stat()
	v, err := describeFile(root, d.request)
	next, err2 := root.Stat(d.request.Path)
	if e != nil || err != nil || err2 != nil || !os.SameFile(st, next) || d.revision != v["revision"] {
		f.Close()
		return nil, nil, changedFile
	}
	return f, v, nil
}

func (a *access) streamFile(p *peer, d download, f *os.File, write func([]byte) error) error {
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return e
	}
	b := make([]byte, 256<<10)
	for left := st.Size(); left > 0; {
		a.mu.Lock()
		ok := a.peers[p] && a.caller(p).can("workspace.read")
		a.mu.Unlock()
		if !ok {
			return denied
		}
		chunk := b[:min(left, int64(len(b)))]
		if _, e := io.ReadFull(f, chunk); e != nil {
			return changedFile
		}
		if e := write(chunk); e != nil {
			return e
		}
		left -= int64(len(chunk))
	}
	next, e := f.Stat()
	if e != nil || next.Size() != st.Size() || !next.ModTime().Equal(st.ModTime()) {
		return changedFile
	}
	return nil
}

func (a *access) binaryRead(p *peer, r fileRequest, root *os.Root, out result) {
	v, e := describeFile(root, r)
	if e != nil {
		out["error"] = e.Error()
		p.emit("file_explorer_response", out)
		return
	}
	if v["revision"] == r.IfRevision {
		out["notModified"] = true
		for k, x := range v {
			out[k] = x
		}
		p.emit("file_explorer_response", out)
		return
	}
	d := download{request: r, revision: str(v["revision"])}
	p.offer(outbound{transfer: func() error {
		a.mu.Lock()
		f, v, e := a.openDownload(p, d)
		a.mu.Unlock()
		fail := func(err error) error {
			out["error"] = err.Error()
			return p.ws.writeSession(result{"type": "session", "message": result{"type": "file_explorer_response", "payload": out}})
		}
		if e != nil {
			return fail(e)
		}
		frame := func(op byte, data []byte) error {
			b := append([]byte{op, byte(len(r.RequestID))}, r.RequestID...)
			if op == 16 {
				b = binary.BigEndian.AppendUint16(b, uint16(len(data)))
			}
			p.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
			return p.ws.writeFrame(1, append(b, data...))
		}
		encoding := "binary"
		if v["kind"] == "text" {
			encoding = "utf-8"
		}
		meta, _ := json.Marshal(result{"size": v["size"], "mime": v["mimeType"], "modifiedAt": v["modifiedAt"], "encoding": encoding, "revision": d.revision})
		if e := frame(16, meta); e != nil {
			f.Close()
			return e
		}
		if e := a.streamFile(p, d, f, func(b []byte) error { return frame(17, b) }); e != nil {
			return fail(e)
		}
		return frame(18, nil)
	}})
}

func (a *access) downloadToken(p *peer, r fileRequest) {
	out := result{"requestId": r.RequestID, "cwd": r.Cwd, "path": r.Path, "token": nil, "fileName": nil, "mimeType": nil, "size": nil, "error": nil}
	defer p.emit("file_download_token_response", out)
	root, e := a.fileRoot(r.Cwd)
	if e != nil {
		out["error"] = e.Error()
		return
	}
	defer root.Close()
	v, e := describeFile(root, r)
	if e != nil {
		out["error"] = e.Error()
		return
	}
	if p.downloads == nil {
		p.downloads = map[string]download{}
	}
	for k, d := range p.downloads {
		if time.Now().After(d.until) {
			delete(p.downloads, k)
		}
	}
	if len(p.downloads) >= 128 {
		out["error"] = "Too many pending downloads"
		return
	}
	token := rand.Text()
	p.downloads[token] = download{r, str(v["revision"]), time.Now().Add(time.Minute)}
	out["token"], out["fileName"], out["size"], out["mimeType"] = token, path.Base(r.Path), v["size"], v["mimeType"]
}
func (a *access) downloadFile(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	if token == "" {
		http.Error(w, "Missing download token", 400)
		return
	}
	a.mu.Lock()
	for p := range a.peers {
		d, ok := p.downloads[token]
		if !ok {
			continue
		}
		delete(p.downloads, token)
		if time.Now().After(d.until) {
			break
		}
		f, v, e := a.openDownload(p, d)
		a.mu.Unlock()
		if e != nil {
			if e == changedFile {
				http.Error(w, e.Error(), 409)
			} else {
				http.Error(w, "File is unavailable", 403)
			}
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(d.request.Path)}))
		w.Header().Set("Content-Length", fmt.Sprint(v["size"]))
		if e := a.streamFile(p, d, f, func(b []byte) error { _, err := w.Write(b); return err }); e != nil {
			panic(http.ErrAbortHandler)
		}
		return
	}
	a.mu.Unlock()
	http.Error(w, "Invalid or expired token", 403)
}
