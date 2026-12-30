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
