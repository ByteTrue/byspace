package daemon

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

func normalizeLabel(value string) string { return strings.Join(strings.Fields(value), " ") }
func validColor(value string) bool {
	return slices.Contains([]string{"violet", "sky", "emerald", "orange", "pink", "indigo", "teal", "red", "amber", "blue"}, value)
}

func (d *directoryTx) labels(r directoryRequest) (result, error) {
	if r.Type == "workspace.label.list.request" {
		rows, err := d.Query("SELECT name,color FROM workspace_labels ORDER BY rowid")
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		labels := []result{}
		for rows.Next() {
			var name, color string
			if err = rows.Scan(&name, &color); err != nil {
				return nil, err
			}
			labels = append(labels, result{"name": name, "color": color})
		}
		return result{"labels": labels, "sync": result{"mode": "snapshot", "generation": d.generation, "headSeq": d.labelHead, "removals": []result{}}}, rows.Err()
	}
	assign := r.Type == "workspace.label.assignment.set.request"
	name := normalizeLabel(r.Name)
	if assign {
		name = normalizeLabel(r.Label.Name)
	}
	if name == "" {
		return nil, errors.New("label_name_empty: Label name cannot be empty")
	}
	key := strings.ToLower(name)
	var stored, color string
	err := d.QueryRow("SELECT name,color FROM workspace_labels WHERE key=?", key).Scan(&stored, &color)
	found := err == nil
	if !found && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if found {
		name = stored
	}
	if assign {
		w, e := d.loadWorkspace(r.WorkspaceID)
		if e != nil {
			return nil, e
		}
		if !found {
			color = r.Label.Color
			if !validColor(color) {
				return nil, errors.New("invalid_color: Invalid label color")
			}
			if r.Assigned {
				if _, err = d.Exec("INSERT INTO workspace_labels VALUES(?,?,?)", key, name, color); err != nil {
					return nil, err
				}
				d.labelEvent = result{"kind": "upsert", "label": result{"name": name, "color": color}}
			}
		}
		labels, _ := w["labels"].([]any)
		i := slices.Index(labels, any(name))
		if i < 0 && r.Assigned {
			labels = append(labels, name)
		} else if i >= 0 && !r.Assigned {
			labels = slices.Delete(labels, i, i+1)
		}
		w["labels"] = labels
		if (i >= 0) != r.Assigned {
			err = d.storeWorkspace(w, nil)
			if err != nil {
				return nil, err
			}
		}
		return result{"label": result{"name": name, "color": color}, "workspaceLabels": labels}, d.publishLabel()
	}
	out := result{"affectedWorkspaceCount": 0}
	if !found {
		if r.Type == "workspace.label.update.request" {
			return nil, errors.New("label_not_found: Label not found")
		}
		return out, nil
	}
	replacement := ""
	inspect := r.Type == "workspace.label.delete.inspect.request"
	if r.Type == "workspace.label.update.request" {
		replacement = name
		if r.NewName != nil {
			replacement = normalizeLabel(*r.NewName)
		}
		if replacement == "" {
			return nil, errors.New("label_name_empty: Label name cannot be empty")
		}
		if r.Color != "" {
			if !validColor(r.Color) {
				return nil, errors.New("invalid_color: Invalid label color")
			}
			color = r.Color
		}
		newKey := strings.ToLower(replacement)
		if newKey != key {
			var taken bool
			if err = d.QueryRow("SELECT EXISTS(SELECT 1 FROM workspace_labels WHERE key=?)", newKey).Scan(&taken); err != nil {
				return nil, err
			}
			if taken {
				return nil, errors.New("label_name_taken: A label with that name already exists")
			}
		}
		if _, err = d.Exec("UPDATE workspace_labels SET key=?,name=?,color=? WHERE key=?", newKey, replacement, color, key); err != nil {
			return nil, err
		}
		out["label"] = result{"name": replacement, "color": color}
		d.labelEvent = result{"kind": "upsert", "label": out["label"], "previousName": name}
	} else if !inspect {
		if _, err = d.Exec("DELETE FROM workspace_labels WHERE key=?", key); err != nil {
			return nil, err
		}
		d.labelEvent = result{"kind": "remove", "name": name}
	}
	if replacement != name {
		n, e := d.rewriteLabels(name, replacement, inspect)
		if e != nil {
			return nil, e
		}
		out["affectedWorkspaceCount"] = n
	}
	return out, d.publishLabel()
}

func (d *directoryTx) publishLabel() error {
	if d.labelEvent == nil {
		return nil
	}
	d.labelHead++
	d.labelEvent["generation"], d.labelEvent["seq"] = d.generation, d.labelHead
	_, err := d.Exec("UPDATE directory_state SET label_head=?", d.labelHead)
	return err
}

// Only matching rows enter memory. Archived assignments change atomically
// with the catalog, without being reintroduced into the active directory.
func (d *directoryTx) rewriteLabels(name, replacement string, inspect bool) (int, error) {
	rows, err := d.Query(`SELECT descriptor,archived FROM workspaces WHERE EXISTS(SELECT 1 FROM json_each(descriptor,'$.labels') WHERE value=?)`, name)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		count++
		if inspect {
			continue
		}
		var b []byte
		var archived sql.NullString
		if err = rows.Scan(&b, &archived); err != nil {
			return 0, err
		}
		var w result
		if err = json.Unmarshal(b, &w); err != nil {
			return 0, err
		}
		labels := w["labels"].([]any)
		i := slices.Index(labels, any(name))
		if replacement == "" {
			labels = slices.Delete(labels, i, i+1)
		} else {
			labels[i] = replacement
		}
		w["labels"] = labels
		if archived.Valid {
			raw, e := json.Marshal(w)
			if e != nil {
				return 0, e
			}
			if _, err = d.Exec("UPDATE workspaces SET descriptor=? WHERE id=?", string(raw), w["id"]); err != nil {
				return 0, err
			}
		} else if err = d.storeWorkspace(w, nil); err != nil {
			return 0, err
		}
	}
	return count, rows.Err()
}
