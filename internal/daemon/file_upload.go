package daemon

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"hash"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const uploadSchema = `CREATE TABLE IF NOT EXISTS project_icons(project TEXT PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE, data TEXT, mime TEXT);
 CREATE TABLE IF NOT EXISTS uploads(id TEXT PRIMARY KEY, owner TEXT, device TEXT, workspace TEXT, descriptor TEXT, digest BLOB);`

type pendingFile struct {
	file     *os.File
	request  fileRequest
	id       string
	received int64
	started  bool
	timer    *time.Timer
	digest   hash.Hash
}

func (p *peer) discardUpload(id string) {
	if u := p.uploads[id]; u != nil {
		u.timer.Stop()
		u.file.Close()
		os.Remove(u.file.Name())
		os.Remove(filepath.Dir(u.file.Name()))
		delete(p.uploads, id)
	}
}
func (p *peer) uploadError(id, msg string) {
	p.discardUpload(id)
	p.emit("file.upload.response", result{"requestId": id, "file": nil, "error": msg})
}
func (a *access) startUpload(p *peer, r fileRequest) {
	id := r.RequestID
	p.discardUpload(id)
	if id == "" || len(id) > 255 || r.Size < 0 || len(p.uploads) >= 16 || !validName(r.FileName) || r.MimeType == "" || r.ModifiedAt == "" {
		p.uploadError(id, "Invalid upload")
		return
	}
	u := &pendingFile{request: r, id: "upload_" + newAgentID(), digest: sha256.New()}
	parent := filepath.Join(a.home, "uploads")
	if e := os.Mkdir(parent, 0700); e != nil && !os.IsExist(e) {
		p.uploadError(id, "Upload directory unavailable")
		return
	}
	dir := filepath.Join(parent, u.id)
	if st, e := os.Lstat(parent); e != nil || !st.IsDir() || os.Mkdir(dir, 0700) != nil {
		p.uploadError(id, "Upload directory unavailable")
		return
	}
	f, e := os.OpenFile(filepath.Join(dir, r.FileName), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		os.Remove(dir)
		p.uploadError(id, "Cannot create upload")
		return
	}
	u.file = f
	if p.uploads == nil {
		p.uploads = map[string]*pendingFile{}
	}
	p.uploads[id] = u
	u.timer = time.AfterFunc(time.Minute, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if p.uploads[id] == u {
			p.uploadError(id, "Upload timed out")
		}
	})
}
func validName(s string) bool {
	return len(s) <= 255 && strings.TrimSpace(s) != "" && s != "." && s != ".." && filepath.IsLocal(s) && !strings.ContainsAny(s, "/\\:\x00\r\n")
}
func (a *access) uploadFrame(p *peer, b []byte) {
	n := 2 + int(b[1])
	id, body := string(b[2:n]), b[n:]
	u := p.uploads[id]
	if u == nil {
		return
	}
	if !a.caller(p).can("workspace.write") {
		p.uploadError(id, "Permission denied")
		return
	}
	r := u.request
	u.timer.Reset(time.Minute)
	switch b[0] {
	case 16:
		var m struct {
			Mime, FileName, Encoding, ModifiedAt string
			Size                                 int64
		}
		if u.started || len(body) < 2 || int(binary.BigEndian.Uint16(body)) != len(body)-2 || json.Unmarshal(body[2:], &m) != nil || m.Mime != r.MimeType || m.FileName != r.FileName || m.Encoding != "binary" || m.Size != r.Size || m.ModifiedAt != r.ModifiedAt {
			p.uploadError(id, "Upload metadata mismatch")
			return
		}
		u.started = true
	case 17:
		if !u.started || int64(len(body)) > r.Size-u.received {
			p.uploadError(id, "Upload size mismatch")
			return
		}
		if _, e := u.file.Write(body); e != nil {
			p.uploadError(id, "Upload failed")
			return
		}
		u.digest.Write(body)
		u.received += int64(len(body))
	case 18:
		if !u.started || len(body) != 0 || u.received != r.Size {
			p.uploadError(id, "Upload incomplete")
			return
		}
		if u.file.Close() != nil {
			p.uploadError(id, "Upload failed")
			return
		}
		file := result{"type": "uploaded_file", "id": u.id, "fileName": r.FileName, "path": u.file.Name(), "size": r.Size, "mimeType": r.MimeType}
		raw, _ := json.Marshal(file)
		if _, e := a.db.Exec("INSERT INTO uploads(id,owner,device,descriptor,digest) VALUES(?,?,?,?,?)", u.id, p.account, p.fileDevice(), string(raw), u.digest.Sum(nil)); e != nil {
			p.uploadError(id, "Upload not saved")
			return
		}
		u.timer.Stop()
		delete(p.uploads, id)
		p.emit("file.upload.response", result{"requestId": id, "error": nil, "file": file})
	}
}
