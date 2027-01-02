package daemon

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

func managedRoot(home, cwd string) bool {
	for _, dir := range []string{"workspaces", "worktrees"} {
		base := filepath.Join(home, dir)
		if cwd != base && insideDir(base, cwd) {
			return true
		}
	}
	return false
}

type fileWatch struct {
	timer *time.Timer
	last  result
}

func (a *access) fileVersion(r fileRequest) result {
	root, e := a.fileRoot(r.Cwd)
	if e == nil {
		defer root.Close()
		var v result
		v, e = describeFile(root, r)
		if e == nil {
			v["cwd"], v["status"] = r.Cwd, "ready"
			return v
		}
	}
	if errors.Is(e, os.ErrNotExist) {
		return result{"status": "missing", "cwd": r.Cwd, "path": r.Path}
	}
	return result{"status": "error", "cwd": r.Cwd, "path": r.Path, "error": e.Error()}
}

func (a *access) editFile(p *peer, r fileRequest) {
	out := result{"requestId": r.RequestID}
	defer p.emit(strings.TrimSuffix(r.Type, "request")+"response", out)
	if r.Type == "fs.file.write.request" {
		v, e := a.saveFile(r)
		if e != nil {
			v = result{"status": "error", "error": e.Error()}
		} else if v["status"] == "written" {
			a.refreshEditedCheckout(r.Cwd)
		}
		out["result"] = v
		return
	}
	id := r.SubscriptionID
	if id == "" {
		id = rand.Text()
	}
	out["subscriptionId"] = id
	if w := p.files[id]; w != nil {
		w.timer.Stop()
		delete(p.files, id)
	}
	if r.Type == "fs.file.unsubscribe.request" {
		return
	}
	if len(p.files) >= 128 {
		out["initial"] = result{"cwd": r.Cwd, "path": r.Path, "status": "error", "error": "Too many subscriptions"}
		return
	}
	if p.files == nil {
		p.files = map[string]*fileWatch{}
	}
	w := &fileWatch{last: a.fileVersion(r)}
	out["initial"] = w.last
	p.files[id] = w
	const interval = 750 * time.Millisecond
	w.timer = time.AfterFunc(interval, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if !a.peers[p] || p.files[id] != w || !a.caller(p).can("workspace.read") {
			return
		}
		v := a.fileVersion(r)
		if !reflect.DeepEqual(v, w.last) {
			w.last = v
			p.emit("fs.file.update", result{"subscriptionId": id, "version": v})
		}
		w.timer.Reset(interval)
	})
}

// Permit page breaks in text, but retain the stricter control byte check on saves.
func editableText(data []byte) bool {
	if binaryText(data) {
		return false
	}
	for _, b := range data {
		if b < 32 && b != '\n' && b != '\r' && b != '\t' && b != '\f' {
			return false
		}
	}
	return true
}

// Session dispatch serializes daemon writers. Recheck disk after flushing
// the sibling file, so intervening saves from local editors cause conflict.
func (a *access) saveFile(r fileRequest) (result, error) {
	const limit = 1 << 20
	if r.Content == nil || r.ExpectedModifiedAt == "" {
		return nil, errors.New("Invalid file write")
	}
	b := []byte(*r.Content)
	switch r.ContentEncoding {
	case "", "utf-8":
	case "base64":
		var e error
		b, e = base64.StdEncoding.DecodeString(*r.Content)
		if e != nil {
			return nil, e
		}
	default:
		return nil, errors.New("Invalid file encoding")
	}
	if len(b) > limit {
		return nil, errors.New("File is too large to edit")
	}
	root, e := a.fileRoot(r.Cwd)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	conflict := func() (result, error) { return result{"status": "conflict", "version": a.fileVersion(r)}, nil }
	v, current, e := readEntry(root, r.Path, limit)
	if errors.Is(e, os.ErrNotExist) {
		return conflict()
	}
	if e == tooLarge {
		return nil, errors.New("File is too large to edit")
	}
	if e != nil {
		return nil, e
	}
	if r.ExpectedRevision != "" && v["revision"] != r.ExpectedRevision || r.ExpectedRevision == "" && v["modifiedAt"] != r.ExpectedModifiedAt {
		return conflict()
	}
	if r.ContentEncoding != "base64" && (v["kind"] == "binary" || !editableText(current) || !editableText(b)) {
		return nil, errors.New("Binary files cannot be edited")
	}
	st, e := safeEntry(root, r.Path)
	if e != nil {
		return nil, e
	}
	tmp := path.Join(path.Dir(r.Path), ".byspace-save-"+rand.Text())
	f, e := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return nil, e
	}
	defer root.Remove(tmp)
	_, e = f.Write(b)
	if e == nil {
		e = f.Chmod(st.Mode().Perm())
	}
	if e == nil {
		e = f.Sync()
	}
	if err := f.Close(); e == nil {
		e = err
	}
	if e != nil {
		return nil, e
	}
	if next, _, err := readEntry(root, r.Path, limit); err != nil || next["revision"] != v["revision"] {
		return conflict()
	}
	if e = root.Rename(tmp, r.Path); e != nil {
		return nil, e
	}
	next, _, e := readEntry(root, r.Path, limit)
	if e != nil {
		return nil, e
	}
	next["status"] = "written"
	return next, nil
}
