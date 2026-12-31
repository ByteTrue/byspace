package daemon

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

type fileRequest struct {
	uploadID                                                              string
	Name, ParentPath, Kind                                                string
	FileName, MimeType, ModifiedAt                                        string
	Size                                                                  int64
	Type, RequestID, Cwd, Path, Mode, IfRevision                          string
	SubscriptionID, ExpectedRevision, ExpectedModifiedAt, ContentEncoding string
	Content                                                               *string
	MaxBytes                                                              int64
	AcceptBinary                                                          bool
}

var outsideWorkspace = errors.New("Access outside of workspace is not allowed")
var tooLarge = errors.New("File is too large to display")
var changedFile = errors.New("File changed during transfer")

func insideDir(root, name string) bool {
	rel, e := filepath.Rel(root, name)
	return e == nil && filepath.IsLocal(rel)
}

// A client cannot grant itself access by passing a new cwd. Do not follow
// a replaced workspace root or allow an ancestor of private daemon state.
func (a *access) fileRoot(cwd string) (*os.Root, error) {
	var ok bool
	if !filepath.IsAbs(cwd) || a.db.QueryRow("SELECT EXISTS(SELECT 1 FROM workspaces WHERE cwd=? AND archived IS NULL)", cwd).Scan(&ok) != nil || !ok {
		return nil, outsideWorkspace
	}
	return a.openWorkspaceRoot(cwd)
}
func (a *access) openWorkspaceRoot(cwd string) (*os.Root, error) {
	real, e := filepath.EvalSymlinks(cwd)
	if e != nil || real != cwd || insideDir(a.home, real) && !managedRoot(a.home, real) || insideDir(real, a.home) {
		return nil, outsideWorkspace
	}
	return os.OpenRoot(real)
}

func safeEntry(root *os.Root, name string) (os.FileInfo, error) {
	if !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00") || privateFile.MatchString(name) {
		return nil, outsideWorkspace
	}
	var st os.FileInfo
	for i := 0; i <= len(name); i++ {
		if i < len(name) && name[i] != '/' {
			continue
		}
		var err error
		st, err = root.Lstat(name[:i])
		if err != nil {
			return nil, err
		}
		if !st.IsDir() && !st.Mode().IsRegular() {
			return nil, outsideWorkspace
		}
	}
	return st, nil
}
func fileDate(st os.FileInfo) string { return st.ModTime().UTC().Format("2006-01-02T15:04:05.000Z") }
func listEntries(root *os.Root, name string) (result, error) {
	if _, e := safeEntry(root, name); e != nil {
		return nil, e
	}
	dir, e := root.Open(name)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	files, e := dir.ReadDir(-1)
	if e != nil {
		return nil, e
	}
	list := []result{}
	for _, f := range files {
		p := path.Join(name, f.Name())
		st, e := safeEntry(root, p)
		if e != nil {
			continue
		}
		k := "file"
		if st.IsDir() {
			k = "directory"
		}
		list = append(list, result{"name": f.Name(), "path": p, "size": st.Size(), "modifiedAt": fileDate(st), "kind": k})
	}
	// Match the Windows reference's en-US localeCompare on timestamp ties.
	var names *collate.Collator
	sort.SliceStable(list, func(i, j int) bool {
		if list[i]["modifiedAt"] == list[j]["modifiedAt"] {
			if names == nil {
				names = collate.New(language.AmericanEnglish)
			}
			return names.CompareString(str(list[i]["name"]), str(list[j]["name"])) < 0
		}
		return str(list[i]["modifiedAt"]) > str(list[j]["modifiedAt"])
	})
	return result{"path": name, "entries": list}, nil
}

// Match the explorer's binary heuristic. Never treat NUL or invalid UTF-8 as text.
func binaryText(b []byte) bool {
	if !utf8.Valid(b) {
		return true
	}
	suspicious := 0
	for _, v := range b {
		if v == 0 {
			return true
		}
		if v < 32 && v != '\n' && v != '\r' && v != '\t' || v == 127 {
			suspicious++
		}
	}
	return suspicious*10 > len(b)*3
}
func classify(name string, b []byte) (string, string) {
	ext := strings.ToLower(path.Ext(name))
	if m := map[string]string{".png": "image/png", ".jpeg": "image/jpeg", ".jpg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp", ".svg": "image/svg+xml"}[ext]; m != "" {
		return "image", m
	}
	if ext == ".pdf" || ext == ".zip" || binaryText(b) {
		m := map[string]string{".pdf": "application/pdf", ".zip": "application/zip", ".gz": "application/gzip", ".mp3": "audio/mpeg", ".mp4": "video/mp4", ".woff2": "font/woff2"}[ext]
		if m == "" {
			m = "application/octet-stream"
		}
		return "binary", m
	}
	if ext == ".json" {
		return "text", "application/json"
	}
	return "text", "text/plain"
}
func readEntry(root *os.Root, name string, limit int64) (result, []byte, error) {
	st, e := safeEntry(root, name)
	if e != nil {
		return nil, nil, e
	}
	if !st.Mode().IsRegular() {
		return nil, nil, errors.New("Requested path is not a file")
	}
	if st.Size() > limit {
		return nil, nil, tooLarge
	}
	f, e := openRegular(root, name)
	if e != nil {
		return nil, nil, e
	}
	defer f.Close()
	opened, e := f.Stat()
	if e != nil || !os.SameFile(st, opened) {
		return nil, nil, changedFile
	}
	b, e := io.ReadAll(io.LimitReader(f, st.Size()+1))
	if e != nil {
		return nil, nil, e
	}
	next, e := f.Stat()
	if e != nil || !next.ModTime().Equal(st.ModTime()) || int64(len(b)) != st.Size() {
		return nil, nil, changedFile
	}
	k, m := classify(name, b)
	return result{"path": name, "kind": k, "mimeType": m, "size": st.Size(), "modifiedAt": fileDate(st), "revision": fmt.Sprintf("%d:%x", st.ModTime().UnixNano(), sha256.Sum256(b))}, b, nil
}

func (a *access) fileFrame(p *peer, raw []byte) bool {
	var r fileRequest
	if json.Unmarshal(raw, &r) != nil {
		return false
	}
	// Expo sends slash-separated Windows paths. Preserve all components for validation.
	r.Cwd = filepath.FromSlash(r.Cwd)
	perm := "workspace.read"
	switch r.Type {
	case "fs.entry.create.request", "fs.entry.delete.request", "fs.entry.rename.request", "fs.entry.duplicate.request", "file.upload.request", "fs.file.write.request":
		perm = "workspace.write"
	case "file_download_token_request", "fs.file.subscribe.request", "fs.file.unsubscribe.request", "file_explorer_request":
	default:
		return false
	}
	if !a.caller(p).can(perm) {
		p.emit("rpc_error", result{"requestId": r.RequestID, "requestType": r.Type, "error": "Permission denied", "code": "permission_denied"})
		return true
	}
	if filepath.IsAbs(r.Path) {
		if r.Type == "file_explorer_request" && r.Mode == "file" && filepath.Clean(r.Cwd) == filepath.VolumeName(r.Path)+string(filepath.Separator) && insideDir(filepath.Join(a.home, "uploads"), r.Path) {
			r.uploadID = filepath.Base(filepath.Dir(r.Path))
		} else if rel, e := filepath.Rel(r.Cwd, r.Path); e == nil && filepath.IsLocal(rel) {
			r.Path = filepath.ToSlash(rel)
		}
	} else {
		r.Path = filepath.ToSlash(r.Path)
	}
	if strings.HasPrefix(r.Type, "fs.entry.") {
		a.mutateEntry(p, r)
		return true
	}
	if r.Type == "file.upload.request" {
		a.startUpload(p, r)
		return true
	}
	if r.Path == "" {
		r.Path = "."
	}
	if r.Type == "file_download_token_request" {
		a.downloadToken(p, r)
		return true
	}
	if r.Type != "file_explorer_request" {
		a.editFile(p, r)
		return true
	}
	out := result{"requestId": r.RequestID, "cwd": r.Cwd, "path": r.Path, "mode": r.Mode, "file": nil, "directory": nil, "error": nil}
	root, e := a.readRoot(p, &r)
	if e == nil {
		defer root.Close()
		if r.Mode == "file" && r.AcceptBinary && len(r.RequestID) <= 255 {
			a.binaryRead(p, r, root, out)
			return true
		}
		if r.Mode == "list" {
			out["directory"], e = listEntries(root, r.Path)
		} else {
			limit := int64(10 << 20)
			if r.MaxBytes > 0 {
				limit = min(limit, r.MaxBytes)
			}
			var file result
			var b []byte
			file, b, e = readEntry(root, r.Path, limit)
			if e == nil {
				if r.IfRevision == file["revision"] {
					out["notModified"] = true
					for k, v := range file {
						out[k] = v
					}
				} else {
					switch file["kind"] {
					case "text":
						file["encoding"], file["content"] = "utf-8", string(b)
					case "image":
						file["encoding"], file["content"] = "base64", base64.StdEncoding.EncodeToString(b)
					default:
						file["encoding"] = "none"
					}
					out["file"] = file
				}
			}
		}
	}
	if e != nil {
		out["error"] = e.Error()
	}
	p.emit("file_explorer_response", out)
	return true
}

// os.Root enforces path containment, but a hard link may also name a
// file outside the selected tree. Check the open handle before reading.
func openRegular(root *os.Root, name string) (*os.File, error) {
	f, e := root.Open(name)
	if e != nil {
		return nil, e
	}
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || !singleFileLink(f, st) {
		f.Close()
		return nil, outsideWorkspace
	}
	return f, nil
}
