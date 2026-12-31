package daemon

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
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

func (d *directoryTx) loadWorkspace(id string) (result, error) {
	var b []byte
	err := d.QueryRow("SELECT descriptor FROM workspaces WHERE id=? AND archived IS NULL", id).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("workspace_not_found: Workspace not found")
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

func (d *directoryTx) workspace(r directoryRequest) (result, error) {
	switch r.Type {
	case "fetch_workspaces_request":
		return d.workspaces(r)
	case "workspace.create.request", "open_project_request":
		return d.createWorkspace(r)
	}
	w, err := d.loadWorkspace(r.WorkspaceID)
	if r.Type == "fetch_workspace_request" {
		if err != nil {
			return result{"workspace": nil, "error": err.Error()}, nil
		}
		return result{"workspace": w, "error": nil}, nil
	}
	if err != nil {
		return nil, err
	}
	out := result{"workspaceId": r.WorkspaceID, "accepted": true, "error": nil}
	switch r.Type {
	case "workspace.title.set.request":
		title := strings.TrimSpace(r.Title)
		w["title"], out["title"] = nullable(title), nullable(title)
		if title == "" {
			title = filepath.Base(w["workspaceDirectory"].(string))
			if w["projectId"] == nil {
				title = "New workspace"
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
		meta, _ := w["metadata"].(result)
		if meta == nil {
			meta = result{}
		}
		for k, v := range r.Patch {
			if v == nil {
				delete(meta, k)
			} else {
				meta[k] = v
			}
		}
		out["metadata"], w["metadata"] = meta, meta
	default:
		return nil, invalid
	}
	return out, d.storeWorkspace(w, nil)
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
	path := expand(r.Source.Path)
	title := strings.TrimSpace(r.Title)
	name := filepath.Base(path)
	now := nowISO()
	w := result{"id": id, "projectId": nil, "projectDisplayName": nil, "projectKind": nil, "projectRootPath": nil, "workspaceKind": "directory", "title": nullable(title), "status": "done", "statusEnteredAt": now, "lastUserMessageAt": nil, "activityAt": now, "createdAt": now, "labels": []string{}, "pinnedAt": nil, "branch": nil}
	switch r.Source.Kind {
	case "directory":
		if !isDir(path) {
			out["error"], out["errorCode"] = "Directory not found: "+path, "directory_not_found"
			return out, nil
		}
		if r.Type == "open_project_request" {
			var prior string
			err := d.QueryRow("SELECT id FROM workspaces WHERE cwd=? AND archived IS NULL ORDER BY seq DESC LIMIT 1", path).Scan(&prior)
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
		w["metadata"] = r.Metadata
	}
	out["workspace"] = w
	return out, d.storeWorkspace(w, nil)
}

func (d *directoryTx) workspaces(r directoryRequest) (result, error) {
	if r.Sync != nil && r.Filter != (workspaceFilter{}) {
		return nil, errors.New("invalid_request: Sequenced workspace directory reads do not support filters.")
	}
	entries, empty, removals := []result{}, []result{}, []result{}
	sync := result{"generation": d.generation, "headSeq": d.head, "mode": "snapshot"}
	after := int64(0)
	if r.Filter == (workspaceFilter{}) && r.Sync != nil && r.Sync.Generation == d.generation && r.Sync.AfterSeq >= 0 && r.Sync.AfterSeq <= d.head {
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
		rows, err = d.Query("SELECT descriptor FROM projects WHERE NOT EXISTS(SELECT 1 FROM workspaces WHERE project=projects.id AND archived IS NULL)")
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
	slices.SortStableFunc(entries, func(a, b result) int {
		for _, s := range r.Sort {
			k := map[string]string{"name": "name", "project_id": "projectId", "activity_at": "activityAt", "status_priority": "status"}[s.Key]
			n := strings.Compare(fmt.Sprint(a[k]), fmt.Sprint(b[k]))
			if n != 0 {
				if s.Direction == "desc" {
					return -n
				}
				return n
			}
		}
		return 0
	})
	total := len(entries)
	start := 0
	if r.Page.Cursor != "" {
		start, err = strconv.Atoi(r.Page.Cursor)
		if err != nil || start < 0 || start > total {
			return nil, errors.New("invalid_cursor: Invalid page cursor")
		}
	}
	end := total
	if r.Page.Limit > 0 && r.Page.Limit <= 200 {
		end = min(total, start+r.Page.Limit)
	}
	page := result{"totalCount": total, "hasMore": end < total, "nextCursor": nil, "prevCursor": nil}
	if end < total {
		page["nextCursor"] = strconv.Itoa(end)
	}
	if start > 0 {
		page["prevCursor"] = strconv.Itoa(max(0, start-r.Page.Limit))
	}
	return result{"entries": entries[start:end], "pageInfo": page, "emptyProjects": empty, "sync": sync}, nil
}

type workspaceFilter struct {
	Query, Cwd, ProjectID string
	IncludeBackground     bool
}

func (f workspaceFilter) matches(w result) bool {
	if f.ProjectID != "" && w["projectId"] != f.ProjectID || f.Cwd != "" && w["workspaceDirectory"] != expand(f.Cwd) || !f.IncludeBackground && w["background"] == true {
		return false
	}
	q := strings.ToLower(strings.TrimSpace(f.Query))
	if q == "" || q == w["id"] {
		return true
	}
	for _, k := range []string{"name", "projectDisplayName", "branch", "labels", "status"} {
		if w[k] != nil && strings.Contains(strings.ToLower(fmt.Sprint(w[k])), q) {
			return true
		}
	}
	return false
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
