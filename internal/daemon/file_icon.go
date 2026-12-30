package daemon

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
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
		b, e := base64.StdEncoding.Strict().DecodeString(r.iconSource.Data)
		cfg, format, decode := image.DecodeConfig(bytes.NewReader(b))
		if e != nil || decode != nil || cfg.Width != cfg.Height || cfg.Width < 1 || cfg.Width > 1024 || len(b) > 512<<10 {
			out["error"] = "Invalid project icon"
			return out, nil
		}
		rev = opaque("icon")
		_, err = d.Exec("INSERT OR REPLACE INTO project_icons VALUES(?,?,?)", id, base64.StdEncoding.EncodeToString(b), "image/"+format)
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
	d.projectHead++
	project["syncSeq"], project["projectCustomIconRevision"] = d.projectHead, rev
	desc, err = json.Marshal(project)
	if err != nil {
		return nil, err
	}
	if _, err = d.Exec("UPDATE projects SET seq=?,descriptor=? WHERE id=?", d.projectHead, string(desc), id); err != nil {
		return nil, err
	}
	if _, err = d.Exec("UPDATE directory_state SET project_head=?", d.projectHead); err != nil {
		return nil, err
	}
	d.events = append(d.events, result{"kind": "upsert", "project": project, "generation": d.generation, "seq": d.projectHead})
	rows, err := d.Query("SELECT descriptor FROM workspaces WHERE project=? AND archived IS NULL", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []result
	for rows.Next() {
		var b []byte
		var w result
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(b, &w); err != nil {
			return nil, err
		}
		w["projectCustomIconRevision"] = rev
		list = append(list, w)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for _, w := range list {
		if err = d.storeWorkspace(w, nil); err != nil {
			return nil, err
		}
	}
	out["accepted"] = true
	return out, nil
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
