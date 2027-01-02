package daemon

import (
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
)

var validWorkspaceID = regexp.MustCompile("^wks_[a-f0-9]{16}$")

func nowISO() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }
func nullable(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// Older blank workspaces had no timestamp until their first status change.
// Preserve explicit null (masked status) and actual transitions.
func decodeWorkspace(data []byte, dst *result) error {
	if err := json.Unmarshal(data, dst); err != nil {
		return err
	}
	w := *dst
	if _, ok := w["statusEnteredAt"]; !ok && w["status"] == "done" {
		w["statusEnteredAt"] = w["createdAt"]
	}
	return nil
}

var errWorkspaceNotFound = errors.New("workspace_not_found: Workspace not found")

func (d *directoryTx) loadWorkspace(id string) (result, error) {
	var b []byte
	err := d.QueryRow("SELECT descriptor FROM workspaces WHERE id=? AND archived IS NULL", id).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errWorkspaceNotFound
	}
	if err != nil {
		return nil, err
	}
	var w result
	err = decodeWorkspace(b, &w)
	return w, err
}

func (d *directoryTx) storeWorkspace(w result, archive any) error {
	if archive != nil {
		if e := d.suspendAgents(w); e != nil {
			return e
		}
	}
	d.head++
	w["syncSeq"] = d.head
	w["updatedAt"] = nowISO()
	// A rename or label edit must not alphabetize unchanged metadata.
	if _, ok := w["metadata"].(result); ok {
		original, e := d.storedMetadata(str(w["id"]))
		if e != nil {
			return e
		}
		if len(original) > 0 {
			w["metadata"] = original
		}
	}
	data, err := json.Marshal(w)
	if err != nil {
		return err
	}
	if _, err = d.Exec("UPDATE directory_state SET head=?", d.head); err != nil {
		return err
	}
	_, err = d.Exec(`INSERT INTO workspaces(id,cwd,project,archived,seq,descriptor) VALUES(?,?,?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET project=excluded.project,archived=excluded.archived,seq=excluded.seq,descriptor=excluded.descriptor`, w["id"], w["workspaceDirectory"], w["projectId"], archive, d.head, string(data))
	if err != nil {
		return err
	}
	event := result{"generation": d.generation, "seq": d.head, "kind": "upsert", "workspace": w}
	if archive != nil {
		event = result{"generation": d.generation, "seq": d.head, "kind": "remove", "id": w["id"]}
	}
	d.changes = append(d.changes, event)
	return nil
}

// ECMAScript trim and /\s/ include the byte order mark but exclude NEXT LINE.
func isECMAScriptSpace(r rune) bool {
	return r == '\ufeff' || (r != '\u0085' && unicode.IsSpace(r))
}

func trimDisplayName(s string) string {
	return strings.TrimFunc(s, isECMAScriptSpace)
}

func (d *directoryTx) workspace(r directoryRequest) (result, error) {
	switch r.Type {
	case "fetch_workspaces_request":
		return d.workspaces(r)
	case "workspace.create.request", "open_project_request":
		return d.createWorkspace(r)
	}
	if r.Type == "fetch_workspace_request" && r.localWorkspaceLookup {
		r.WorkspaceID = strings.TrimSpace(r.WorkspaceID)
		if r.WorkspaceID == "" {
			return result{"workspace": nil, "error": "workspaceId is required"}, nil
		}
	}
	w, err := d.loadWorkspace(r.WorkspaceID)
	if r.Type == "fetch_workspace_request" {
		if err != nil && r.localWorkspaceLookup {
			if errors.Is(err, errWorkspaceNotFound) {
				return result{"workspace": nil, "error": nil}, nil
			}
			return nil, err
		}
		if err != nil {
			return result{"workspace": nil, "error": err.Error()}, nil
		}
		return result{"workspace": w, "error": nil}, nil
	}
	if errors.Is(err, errWorkspaceNotFound) {
		field := map[string]string{"workspace.title.set.request": "title", "workspace.pin.set.request": "pinnedAt", "workspace.metadata.update.request": "metadata"}[r.Type]
		if field != "" {
			return result{"workspaceId": r.WorkspaceID, "accepted": false, field: nil, "error": "Workspace not found"}, nil
		}
	}
	if err != nil {
		return nil, err
	}
	out := result{"workspaceId": r.WorkspaceID, "accepted": true, "error": nil}
	switch r.Type {
	case "workspace.title.set.request":
		title := trimDisplayName(r.Title)
		w["title"], out["title"] = nullable(title), nullable(title)
		if title == "" {
			title = filepath.Base(w["workspaceDirectory"].(string))
			if w["projectId"] == nil {
				title = "New workspace"
			} else if branch := trimDisplayName(str(w["branch"])); branch != "" && !strings.EqualFold(branch, "HEAD") {
				title = branch
			}
		}
		w["name"] = title
	case "workspace.pin.set.request":
		w["pinnedAt"] = nil
		if r.Pinned {
			w["pinnedAt"] = nowISO()
		}
		out["pinnedAt"] = w["pinnedAt"]
	case "workspace.metadata.update.request":
		original, e := d.storedMetadata(r.WorkspaceID)
		if e != nil {
			return nil, e
		}
		meta := patchMetadata(original, json.RawMessage(r.Patch))
		out["metadata"], w["metadata"] = meta, meta
	default:
		return nil, invalid
	}
	return out, d.storeWorkspace(w, nil)
}

func (d *directoryTx) workspaceBackground(r directoryRequest) (bool, error) {
	if r.Background != nil {
		return *r.Background, nil
	}
	if r.CallerAgentID == "" {
		return false, nil
	}
	// An explicit false overrides both the agent and its workspace.
	var hidden bool
	err := d.QueryRow(`SELECT coalesce(json_extract(a.snapshot,'$.background'),0)
 OR coalesce(json_extract(w.descriptor,'$.background'),0)
 FROM agents a LEFT JOIN workspaces w ON w.id=a.workspace WHERE a.id=?`, r.CallerAgentID).Scan(&hidden)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return hidden, err
}

func (d *directoryTx) createWorkspace(r directoryRequest) (result, error) {
	out := result{"workspace": nil, "error": nil, "setupTerminalId": nil}
	if len(r.Agent) > 0 {
		return nil, errors.New("unsupported: Agent creation unavailable")
	}
	id := r.WorkspaceID
	if id == "" {
		id = opaque("wks")
	}
	if !validWorkspaceID.MatchString(id) {
		return nil, errors.New("invalid_workspace_id: Invalid workspace ID")
	}
	var exists bool
	if err := d.QueryRow("SELECT EXISTS(SELECT 1 FROM workspaces WHERE id=?)", id).Scan(&exists); err != nil {
		return nil, err
	}
	if exists {
		return nil, errors.New("workspace_exists: Workspace already exists")
	}
	if r.Type == "open_project_request" {
		r.Source.Kind = "directory"
		r.Source.Path = r.Cwd
	}
	var path, name string
	title := strings.TrimSpace(r.Title)
	now := nowISO()
	w := result{"id": id, "projectId": nil, "projectDisplayName": nil, "projectKind": nil, "projectRootPath": nil, "workspaceKind": "directory", "title": nullable(title), "status": "done", "statusEnteredAt": now, "lastUserMessageAt": nil, "activityAt": now, "createdAt": now, "labels": []string{}, "pinnedAt": nil, "branch": nil}
	background, err := d.workspaceBackground(r)
	if err != nil {
		return nil, err
	}
	if background {
		w["background"] = true
	}
	switch r.Source.Kind {
	case "directory":
		path = selectedDirectory(r.Source.Path)
		name = filepath.Base(path)
		if !isDir(path) {
			out["error"], out["errorCode"] = "Directory not found: "+path, "directory_not_found"
			return out, nil
		}
		if r.Type == "open_project_request" {
			var prior string
			query := "SELECT id FROM workspaces WHERE cwd=? AND archived IS NULL ORDER BY seq DESC LIMIT 1"
			if r.localWorkspaceLookup {
				// Opening an existing directory should not switch workspaces
				// just because another descriptor was edited more recently.
				query = `SELECT id FROM workspaces WHERE cwd=? AND archived IS NULL
 AND coalesce(json_extract(descriptor,'$.background'),0)=0
 ORDER BY coalesce(julianday(json_extract(descriptor,'$.createdAt')),1e99),id LIMIT 1`
			}
			err := d.QueryRow(query, path).Scan(&prior)
			if err == nil {
				w, err = d.loadWorkspace(prior)
				out["workspace"] = w
				return out, err
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
		}
		p, err := d.checkoutProject(path, r.Source.ProjectID, w)
		if err != nil {
			return nil, err
		}
		if r.Source.ProjectID != "" && r.Source.ProjectID != p["projectId"] {
			return nil, errors.New("project_mismatch: Project root mismatch")
		}
		for _, k := range []string{"projectId", "projectKind", "projectRootPath", "projectDisplayName", "projectCustomName"} {
			w[k] = p[k]
		}
		if w["projectKind"] == "git" && w["workspaceKind"] != "worktree" {
			w["workspaceKind"] = "local_checkout"
		}
	case "worktree":
		var err error
		path, err = d.newWorktree(r.Source, w)
		if err != nil {
			return nil, err
		}
		name = w["branch"].(string)
	case "managed_directory":
		parent := filepath.Join(d.a.home, "workspaces")
		if err := os.Mkdir(parent, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if st, err := os.Lstat(parent); err != nil || !st.IsDir() {
			return nil, errors.New("invalid_workspace_root: Invalid managed directory")
		}
		path = filepath.Join(parent, id)
		if err := os.Mkdir(path, 0700); err != nil {
			return nil, err
		}
		d.createdDir = path
		name = "New workspace"
	default:
		return nil, errors.New("unsupported: Unsupported workspace source")
	}
	if title != "" {
		name = title
	}
	w["name"], w["workspaceDirectory"] = name, path
	if r.Metadata != nil {
		w["metadata"] = json.RawMessage(r.Metadata)
	}
	out["workspace"] = w
	return out, d.storeWorkspace(w, nil)
}

func (d *directoryTx) workspaces(r directoryRequest) (result, error) {
	filter := r.Filter
	filter.IncludeBackground = false
	if r.Sync != nil && filter != (workspaceFilter{}) {
		return nil, errors.New("invalid_request: Sequenced workspace directory reads do not support filters.")
	}
	entries, empty, removals := []result{}, []result{}, []result{}
	sync := result{"generation": d.generation, "headSeq": d.head, "mode": "snapshot"}
	after := int64(0)
	if r.Sync != nil && r.Sync.Generation == d.generation && r.Sync.AfterSeq >= 0 && r.Sync.AfterSeq <= d.head {
		sync["mode"] = "changes"
		after = r.Sync.AfterSeq
	}
	rows, err := d.Query("SELECT descriptor FROM workspaces WHERE archived IS NULL AND seq>? ORDER BY seq DESC", after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var b []byte
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		var w result
		if err = decodeWorkspace(b, &w); err != nil {
			return nil, err
		}
		if r.Filter.Query != "" && w["metadata"] != nil {
			var raw struct{ Metadata json.RawMessage }
			if err = json.Unmarshal(b, &raw); err != nil {
				return nil, err
			}
			w["metadata"] = raw.Metadata
		}
		if !r.Filter.matches(w) {
			continue
		}
		entries = append(entries, w)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if sync["mode"] == "changes" {
		rows, err = d.Query("SELECT id,seq FROM workspaces WHERE archived IS NOT NULL AND seq>?", after)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var seq int64
			if err = rows.Scan(&id, &seq); err != nil {
				return nil, err
			}
			removals = append(removals, result{"id": id, "seq": seq})
		}
		if err = rows.Err(); err != nil {
			return nil, err
		}
	}
	sync["removals"] = removals
	if r.Page.Cursor == "" {
		rows, err = d.Query(`SELECT descriptor FROM projects WHERE (?='' OR id=?) AND NOT EXISTS(
 SELECT 1 FROM workspaces WHERE project=projects.id AND archived IS NULL AND (? OR coalesce(json_extract(descriptor,'$.background'),0)=0))`,
			strings.TrimSpace(r.Filter.ProjectID), strings.TrimSpace(r.Filter.ProjectID), r.Filter.IncludeBackground)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var b []byte
			var p result
			if err = rows.Scan(&b); err != nil {
				return nil, err
			}
			if err = json.Unmarshal(b, &p); err != nil {
				return nil, err
			}
			empty = append(empty, p)
		}
		if err = rows.Err(); err != nil {
			return nil, err
		}
	}
	if r.Sync != nil {
		return result{"entries": entries, "emptyProjects": empty, "sync": sync, "pageInfo": result{"totalCount": len(entries), "hasMore": false, "nextCursor": nil, "prevCursor": nil}}, nil
	}
	return workspacePage(r, entries, empty)
}

type workspaceFilter struct {
	Query, Cwd, ProjectID string
	IncludeBackground     bool
}

func (f workspaceFilter) matches(w result) bool {
	if id := strings.TrimSpace(f.ProjectID); id != "" && w["projectId"] != id {
		return false
	}
	if cwd := strings.TrimSpace(f.Cwd); cwd != "" {
		root := expand(cwd)
		rel, err := filepath.Rel(root, str(w["workspaceDirectory"]))
		if root == "" || err != nil || !filepath.IsLocal(rel) {
			return false
		}
	}
	if !f.IncludeBackground && w["background"] == true {
		return false
	}
	return workspaceMatchClass(w, f.Query) != historyMiss
}

type workspaceView struct {
	filter  workspaceFilter
	visible map[string]bool
}

// A title or label change may remove a previously visible workspace from
// one observer's results while upserting it for another.
func (v *workspaceView) apply(change result) result {
	id, _ := change["id"].(string)
	if w, ok := change["workspace"].(result); ok {
		id = w["id"].(string)
		if v.filter.matches(w) {
			v.visible[id] = true
			return maps.Clone(change)
		}
	}
	if !v.visible[id] && v.filter != (workspaceFilter{}) {
		return nil
	}
	delete(v.visible, id)
	payload := maps.Clone(change)
	payload["kind"], payload["id"] = "remove", id
	delete(payload, "workspace")
	return payload
}
