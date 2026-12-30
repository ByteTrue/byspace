package daemon

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
)

func (d *directoryTx) renameProject(r directoryRequest) (result, error) {
	var name *string
	if json.Unmarshal(r.CustomName, &name) != nil {
		return nil, errors.New("invalid_request: Invalid project name")
	}
	out := result{"projectId": r.ProjectID, "accepted": false, "customName": nil, "error": nil}
	var raw []byte
	err := d.QueryRow("SELECT descriptor FROM projects WHERE id=?", r.ProjectID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		out["error"] = "Project not found"
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	var project result
	if err = json.Unmarshal(raw, &project); err != nil {
		return nil, err
	}
	display := filepath.Base(str(project["projectRootPath"]))
	if name != nil && strings.TrimSpace(*name) != "" {
		display = strings.TrimSpace(*name)
		out["customName"] = display
	}
	project["projectDisplayName"], project["projectCustomName"] = display, out["customName"]
	if err = d.updateProject(project); err != nil {
		return nil, err
	}
	out["accepted"] = true
	return out, nil
}

// Commit the project and its active workspace projections together.
func (d *directoryTx) updateProject(project result) error {
	id := project["projectId"]
	d.projectHead++
	project["syncSeq"] = d.projectHead
	desc, err := json.Marshal(project)
	if err != nil {
		return err
	}
	if _, err = d.Exec("UPDATE projects SET seq=?,descriptor=? WHERE id=?", d.projectHead, string(desc), id); err != nil {
		return err
	}
	if _, err = d.Exec("UPDATE directory_state SET project_head=?", d.projectHead); err != nil {
		return err
	}
	d.events = append(d.events, result{"kind": "upsert", "project": project, "generation": d.generation, "seq": d.projectHead})
	rows, err := d.Query("SELECT descriptor FROM workspaces WHERE project=? AND archived IS NULL", id)
	if err != nil {
		return err
	}
	defer rows.Close()
	var list []result
	for rows.Next() {
		var b []byte
		var w result
		if err = rows.Scan(&b); err != nil {
			return err
		}
		if err = json.Unmarshal(b, &w); err != nil {
			return err
		}
		for _, key := range []string{"projectDisplayName", "projectCustomName", "projectCustomIconRevision"} {
			if v, ok := project[key]; ok {
				w[key] = v
			}
		}
		list = append(list, w)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, w := range list {
		if err = d.storeWorkspace(w, nil); err != nil {
			return err
		}
	}
	return nil
}

// Removal archives linked workspaces without deleting checkout contents.
// Worktrees need the individual cleanup workflow and its own confirmation.
func (d *directoryTx) removeProject(r directoryRequest) (result, error) {
	out := result{"projectId": r.ProjectID, "accepted": false, "error": nil, "removedWorkspaceIds": []string{}}
	var exists bool
	if err := d.QueryRow("SELECT EXISTS(SELECT 1 FROM projects WHERE id=?)", r.ProjectID).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		out["error"] = "Project not found"
		return out, nil
	}
	rows, err := d.Query("SELECT descriptor FROM workspaces WHERE project=? AND archived IS NULL ORDER BY seq", r.ProjectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var active []result
	for rows.Next() {
		var b []byte
		var w result
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(b, &w); err != nil {
			return nil, err
		}
		active = append(active, w)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	var blocked []result
	for _, w := range active {
		if w["workspaceKind"] != "worktree" {
			continue
		}
		warnings, err := d.archiveWarnings(w)
		if err != nil {
			out["error"] = "Unable to inspect workspace. Archive it separately before removing this project."
			return out, nil
		}
		if len(warnings) > 0 && !r.Force {
			blocked = append(blocked, result{"workspaceId": w["id"], "warnings": warnings})
		}
		out["error"] = "Archive linked worktrees separately before removing this project."
	}
	if len(blocked) > 0 {
		out["blocked"] = blocked
	}
	if out["error"] != nil {
		return out, nil
	}
	ids := make([]string, 0, len(active))
	for _, w := range active {
		if err = d.storeWorkspace(w, nowISO()); err != nil {
			return nil, err
		}
		d.changes[len(d.changes)-1]["removedProjectId"] = r.ProjectID
		ids = append(ids, str(w["id"]))
	}
	// The archived descriptor keeps its original project root for recovery.
	if _, err = d.Exec("UPDATE workspaces SET project=NULL WHERE project=?", r.ProjectID); err != nil {
		return nil, err
	}
	if _, err = d.Exec("DELETE FROM projects WHERE id=?", r.ProjectID); err != nil {
		return nil, err
	}
	d.projectHead++
	if _, err = d.Exec("UPDATE directory_state SET project_head=?", d.projectHead); err != nil {
		return nil, err
	}
	if _, err = d.Exec("INSERT INTO project_removals VALUES(?,?)", r.ProjectID, d.projectHead); err != nil {
		return nil, err
	}
	d.events = append(d.events, result{"kind": "remove", "projectId": r.ProjectID, "generation": d.generation, "seq": d.projectHead})
	out["accepted"], out["removedWorkspaceIds"] = true, ids
	return out, nil
}
