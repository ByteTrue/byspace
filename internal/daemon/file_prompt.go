package daemon

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

func messageContent(text string, attachments, images []result) string {
	if len(attachments)+len(images) == 0 {
		return text
	}
	raw, _ := json.Marshal([][]result{attachments, images})
	return fmt.Sprintf("%s\x00%x", text, sha256.Sum256(raw))
}

// Upload requests predate workspace selection (new workspace composer).
// Bind at first send, after checking the original device and all metadata.
// Never open a path supplied by a message.
func (a *access) prepareAttachments(p *peer, workspace string, items, images []result) ([]result, bool) {
	if len(items)+len(images) == 0 {
		return nil, true
	}
	if !a.caller(p).can("workspace.read") || workspace == "" {
		return nil, false
	}
	var out []result
	for _, img := range images {
		b, e := base64.StdEncoding.DecodeString(str(img["data"]))
		mime := http.DetectContentType(b)
		if e != nil || !strings.HasPrefix(mime, "image/") {
			return nil, false
		}
		name := "image." + strings.TrimPrefix(mime, "image/")
		id := "upload_" + newAgentID()
		dir := filepath.Join(a.home, "uploads", id)
		if safeTreeParent(filepath.Dir(dir), true) != nil || os.Mkdir(dir, 0700) != nil {
			return nil, false
		}
		file := filepath.Join(dir, name)
		if os.WriteFile(file, b, 0600) != nil {
			return nil, false
		}
		image := result{"id": id, "type": "uploaded_file", "fileName": name, "size": len(b), "mimeType": mime, "path": file}
		raw, _ := json.Marshal(image)
		sum := sha256.Sum256(b)
		if _, e = a.db.Exec("INSERT INTO uploads(id,owner,device,workspace,descriptor,digest) VALUES(?,?,?,?,?,?)", id, p.account, p.fileDevice(), workspace, string(raw), sum[:]); e != nil {
			return nil, false
		}
		image["role"] = "image"
		out = append(out, image)
	}
	for _, v := range items {
		switch v["type"] {
		case "review", "forge_change_request", "forge_issue", "github_issue", "github_pr":
			if reviewText(v) == "" {
				return nil, false
			}
			if v["type"] == "review" {
				var cwd string
				if a.db.QueryRow("SELECT cwd FROM workspaces WHERE id=? AND archived IS NULL", workspace).Scan(&cwd) != nil || cwd != filepath.FromSlash(str(v["cwd"])) {
					return nil, false
				}
			}
		case "text":
			if v["mimeType"] != "text/plain" || str(v["text"]) == "" {
				return nil, false
			}
		case "uploaded_file":
			var raw, digest []byte
			if a.db.QueryRow("SELECT descriptor,digest FROM uploads WHERE id=? AND owner=? AND device=? AND (workspace IS NULL OR workspace=?)", str(v["id"]), p.account, p.fileDevice(), workspace).Scan(&raw, &digest) != nil {
				return nil, false
			}
			var saved result
			if json.Unmarshal(raw, &saved) != nil {
				return nil, false
			}
			for _, k := range []string{"id", "fileName", "mimeType", "path", "size"} {
				if saved[k] != v[k] {
					return nil, false
				}
			}
			name := str(saved["path"])
			if !sameUpload(name, digest, v["role"] == "image") {
				return nil, false
			}
			if _, e := a.db.Exec("UPDATE uploads SET workspace=? WHERE id=?", workspace, v["id"]); e != nil {
				return nil, false
			}
			if v["role"] == "image" {
				saved["role"] = "image"
			}
			v = saved
		default:
			return nil, false
		}
		out = append(out, v)
	}
	return out, true
}
func sameUpload(name string, digest []byte, image bool) bool {
	real, e := filepath.EvalSymlinks(name)
	if e != nil || real != name {
		return false
	}
	f, e := os.Open(real)
	if e != nil {
		return false
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || !singleFileLink(f, st) || image && st.Size() > 50<<20 {
		return false
	}
	if image {
		var b [512]byte
		n, _ := f.ReadAt(b[:], 0)
		if !strings.HasPrefix(http.DetectContentType(b[:n]), "image/") {
			return false
		}
	}
	h := sha256.New()
	_, e = io.Copy(h, f)
	return e == nil && bytes.Equal(digest, h.Sum(nil))
}

func promptBlocks(text string, attachments []result) []result {
	var blocks []result
	add := func(s string) { blocks = append(blocks, result{"type": "text", "text": s, "text_elements": []any{}}) }
	for _, v := range attachments {
		if v["contextKind"] == "chat_history" {
			add(str(v["text"]))
		}
	}
	if text != "" {
		add(text)
	}
	for _, v := range attachments {
		if v["role"] == "image" && v["type"] == "uploaded_file" {
			blocks = append(blocks, result{"type": "localImage", "path": v["path"]})
		}
	}
	for _, v := range attachments {
		if v["contextKind"] == "chat_history" {
			continue
		}
		switch v["type"] {
		case "review", "forge_change_request", "forge_issue", "github_issue", "github_pr":
			add(reviewText(v))
		case "text":
			add(str(v["text"]))
		case "uploaded_file":
			if v["role"] != "image" {
				prefix := ""
				if len(blocks) > 0 && blocks[len(blocks)-1]["type"] == "text" {
					prefix = "\n\n"
				}
				add(fmt.Sprintf("%sUploaded file: %s\nPath: %s\nMIME: %s\nSize: %v bytes", prefix, v["fileName"], v["path"], v["mimeType"], v["size"]))
			}
		}
	}
	return blocks
}

// History previews use a filesystem-root cwd and the absolute upload path.
// Resolve only a registered device-owned file, never the requested root.
func (a *access) readRoot(p *peer, r *fileRequest) (*os.Root, error) {
	if r.uploadID == "" {
		return a.fileRoot(r.Cwd)
	}
	var raw, digest []byte
	if a.db.QueryRow("SELECT descriptor,digest FROM uploads u WHERE id=? AND owner=? AND device=? AND (workspace IS NULL OR EXISTS (SELECT 1 FROM workspaces WHERE id=u.workspace AND archived IS NULL))", r.uploadID, p.account, p.fileDevice()).Scan(&raw, &digest) != nil {
		return nil, outsideWorkspace
	}
	var item result
	if json.Unmarshal(raw, &item) != nil {
		return nil, outsideWorkspace
	}
	name := str(item["path"])
	if r.Path != name && r.Path != filepath.Base(name) || !sameUpload(name, digest, false) {
		return nil, outsideWorkspace
	}
	r.Path = filepath.Base(name)
	return os.OpenRoot(filepath.Dir(name))
}

// A password-only socket has no persistent device identity. Do not conflate
// it with private IPC, or with another password login on the same account.
func (p *peer) fileDevice() string {
	if p.private {
		return "private"
	}
	if p.credential != "" {
		return p.credential
	}
	return p.id
}

// A queue item can outlive the submitting socket. Before dispatch, recheck
// the original grant, workspace binding, and contents of every stored upload.
func (a *access) attachmentsAvailable(items []result, owner, device, workspace string) bool {
	if len(items) == 0 {
		return true
	}
	account := a.data.account(owner)
	if account == nil || !account.can("workspace.read") || !account.can("workspace.write") {
		return false
	}
	allowed := device == "private" && owner == "owner"
	for _, c := range a.data.Credentials {
		if c.AccountID == owner && c.ID == device && c.RevokedAt == nil {
			allowed = true
			break
		}
	}
	if !allowed {
		for p := range a.peers {
			if p.account == owner && p.fileDevice() == device {
				allowed = true
				break
			}
		}
	}
	if !allowed {
		return false
	}
	for _, v := range items {
		if v["type"] == "text" || reviewText(v) != "" {
			continue
		}
		var raw, digest []byte
		if a.db.QueryRow("SELECT descriptor,digest FROM uploads WHERE id=? AND owner=? AND device=? AND workspace=?", str(v["id"]), owner, device, workspace).Scan(&raw, &digest) != nil {
			return false
		}
		var saved result
		if json.Unmarshal(raw, &saved) != nil || saved["path"] != v["path"] || !sameUpload(str(saved["path"]), digest, v["role"] == "image") {
			return false
		}
	}
	return true
}
