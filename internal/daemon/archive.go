package daemon

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func managedPath(home, id string) (string, error) {
	parent := filepath.Join(home, "workspaces")
	st, err := os.Lstat(parent)
	if !validWorkspaceID.MatchString(id) || err != nil || !st.IsDir() {
		return "", errors.New("invalid_workspace_root: Invalid managed workspace directory")
	}
	path := filepath.Join(parent, id)
	if st, err = os.Lstat(path); !errors.Is(err, os.ErrNotExist) && (err != nil || !st.IsDir()) {
		return "", errors.New("invalid_workspace_directory: Invalid managed workspace directory")
	}
	return path, nil
}

// Only attempt an atomic empty-directory removal, after the row has
// committed. User checkouts, nonempty folders and symlinks are retained.
func removeManagedDirectory(home, id string) error {
	path, err := managedPath(home, id)
	if err != nil {
		return err
	}
	return os.Remove(path)
}
func (d *directoryTx) archiveWarnings(w result) ([]result, error) {
	warnings := []result{}
	if w["workspaceKind"] == "worktree" {
		return d.treeWarnings(w)
	}
	if w["projectId"] != nil {
		return warnings, nil
	}
	path, err := managedPath(d.a.home, w["id"].(string))
	if err != nil || path != w["workspaceDirectory"] {
		return warnings, errors.New("workspace_unavailable: Invalid managed directory")
	}
	files, err := os.ReadDir(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return warnings, err
	}
	if len(files) > 0 {
		warnings = append(warnings, result{"code": "directory.not_empty", "params": result{"entries": len(files)}, "message": "The workspace folder is not empty. Its contents will be retained."})
	}
	return warnings, nil
}
func (d *directoryTx) archive(r directoryRequest) (result, error) {
	id := r.WorkspaceID
	switch r.Type {
	case "workspace.archive.list.request":
		return d.archiveList(r)
	case "workspace.archive.inspect.request":
		list := []result{}
		for _, id := range r.WorkspaceIDs {
			row := result{"workspaceId": id, "warnings": []result{}, "error": nil}
			w, err := d.loadWorkspace(id)
			if err == nil {
				row["warnings"], err = d.archiveWarnings(w)
			}
			if err != nil {
				row["error"] = err.Error()
			}
			list = append(list, row)
		}
		return result{"results": list, "error": nil}, nil
	case "archive_workspace_request":
		out := result{"workspaceId": id, "archivedAt": nil, "error": nil, "removedDirectory": false}
		w, err := d.loadWorkspace(id)
		if err != nil {
			out["error"] = err.Error()
			return out, nil
		}
		warnings, err := d.archiveWarnings(w)
		if err != nil {
			return nil, err
		}
		if len(warnings) > 0 && !r.Force {
			out["warnings"], out["error"] = warnings, "Archive requires confirmation"
			return out, nil
		}
		if w["projectId"] == nil {
			var others int
			if err = d.QueryRow("SELECT count(*) FROM workspaces WHERE cwd=? AND archived IS NULL AND id<>?", w["workspaceDirectory"], id).Scan(&others); err != nil {
				return nil, err
			}
			if others == 0 {
				d.disposeID = id
			}
		}
		if w["workspaceKind"] == "worktree" {
			if err = d.prepareTreeRemoval(w, r.Force); err != nil {
				return nil, err
			}
		}
		if r.autoMergedURL != "" {
			w["autoArchivedChangeRequestUrl"] = r.autoMergedURL
		}
		out["archivedAt"] = nowISO()
		if err = d.storeWorkspace(w, out["archivedAt"]); err != nil {
			return nil, err
		}
		if w["projectId"] != nil {
			var p []byte
			err = d.QueryRow("SELECT descriptor FROM projects WHERE id=? AND NOT EXISTS(SELECT 1 FROM workspaces WHERE project=projects.id AND archived IS NULL)", w["projectId"]).Scan(&p)
			if err == nil {
				d.changes[len(d.changes)-1]["emptyProject"] = json.RawMessage(p)
			} else if !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
		}
		return out, nil
	}
	var data []byte
	err := d.QueryRow("SELECT descriptor FROM workspaces WHERE id=? AND archived IS NOT NULL", id).Scan(&data)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	var w result
	if err == nil {
		if err = json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
	}
	state := result{"kind": "unavailable", "workspaceId": id, "reason": "not_archived", "message": "Workspace is not archived"}
	action := "unarchive"
	if w != nil {
		path := w["workspaceDirectory"].(string)
		if w["projectId"] == nil {
			candidate, e := managedPath(d.a.home, id)
			if e != nil || candidate != path {
				action = ""
			} else if !isDir(path) {
				action = "recreate_directory"
			}
		} else if w["workspaceKind"] == "worktree" {
			action, err = d.recoverTree(w, false)
			if err != nil {
				action = ""
			}
		} else if !isDir(path) {
			action = ""
		}
		if action != "" {
			state = result{"kind": "recoverable", "workspaceId": id, "workspaceName": w["name"], "action": action, "branch": w["branch"]}
		} else {
			state["reason"], state["message"] = "directory_missing", "Workspace directory is unavailable"
		}
	}
	if r.Type == "workspace.recovery.inspect.request" {
		return result{"state": state}, nil
	}
	out := result{"workspaceId": id, "accepted": false, "error": nil}
	if w == nil && r.Type == "workspace.archive.undo.request" {
		if _, e := d.loadWorkspace(id); e == nil {
			out["accepted"] = true
			return out, nil
		}
	}
	if state["kind"] != "recoverable" {
		out["error"] = state["message"]
		return out, nil
	}
	if action == "restore" {
		if _, err = d.recoverTree(w, true); err != nil {
			return nil, err
		}
	}
	if action == "recreate_directory" {
		path := w["workspaceDirectory"].(string)
		if err = os.Mkdir(path, 0700); err != nil {
			out["error"] = err.Error()
			return out, nil
		}
		d.createdDir = path
	}
	if w["projectId"] != nil {
		project, err := d.project(str(w["projectRootPath"]))
		if err != nil {
			return nil, err
		}
		for _, key := range []string{"projectId", "projectDisplayName", "projectCustomName", "projectCustomIconRevision"} {
			w[key] = project[key]
		}
	}
	out["accepted"] = true
	return out, d.storeWorkspace(w, nil)
}

func (d *directoryTx) archiveList(r directoryRequest) (result, error) {
	if r.Limit < 1 || r.Limit > 200 {
		return nil, errors.New("invalid_limit: Invalid archive limit")
	}
	query := "SELECT descriptor,archived FROM workspaces WHERE archived IS NOT NULL"
	args := []any{}
	if r.WorkspaceID != "" {
		query += " AND id=?"
		args = append(args, r.WorkspaceID)
	}
	if r.Before != nil {
		query += " AND (archived,id)<(?,?)"
		args = append(args, r.Before.ArchivedAt, r.Before.WorkspaceID)
	}
	rows, err := d.Query(query+" ORDER BY archived DESC,id DESC", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []result{}
	for rows.Next() {
		var data []byte
		var at string
		var w result
		if err = rows.Scan(&data, &at); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(data, &w); err != nil {
			return nil, err
		}
		if !strings.Contains(strings.ToLower(fmt.Sprint(w["name"], " ", w["projectDisplayName"], " ", w["branch"])), strings.ToLower(r.Query)) {
			continue
		}
		if len(items) == r.Limit {
			return result{"workspaces": items, "hasMore": true}, nil
		}
		items = append(items, result{"workspaceId": w["id"], "name": w["name"], "projectId": w["projectId"], "projectName": w["projectDisplayName"], "branch": w["branch"], "archivedAt": at, "agents": []result{}})
	}
	return result{"workspaces": items, "hasMore": false}, rows.Err()
}
