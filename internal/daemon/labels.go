package daemon

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

func normalizeLabel(value string) string {
	return strings.Join(strings.FieldsFunc(value, isECMAScriptSpace), " ")
}

// Match workspaceLabelKey's locale-independent JavaScript toLowerCase, including
// contextual final sigma and the two-code-point lowercase of capital dotted I.
func labelKey(name string) string {
	return cases.Lower(language.Und).String(normalizeLabel(name))
}

type labelDefinition struct {
	storedKey, name, color string
	ambiguous              bool
}

type labelIndex struct {
	byName map[string]labelDefinition
	legacy map[string]string // obsolete physical key -> logical name key
}

var errAmbiguousLabel = errors.New("label_name_taken: Existing label names are ambiguous under Unicode lowercase")

// Older catalogs used simple rune lowercase as the primary key. Resolve by
// display name, leaving both the original order and unrelated rows untouched.
func (d *directoryTx) indexLabels() (labelIndex, error) {
	idx := labelIndex{byName: make(map[string]labelDefinition), legacy: make(map[string]string)}
	rows, err := d.Query("SELECT key,name,color FROM workspace_labels")
	if err != nil {
		return idx, err
	}
	defer rows.Close()
	for rows.Next() {
		var def labelDefinition
		if err = rows.Scan(&def.storedKey, &def.name, &def.color); err != nil {
			return idx, err
		}
		key := labelKey(def.name)
		_, def.ambiguous = idx.byName[key]
		idx.byName[key] = def
		if key != def.storedKey {
			idx.legacy[def.storedKey] = key
		}
	}
	return idx, rows.Err()
}

// Only move an obsolete key if a different label actually needs its slot.
// This storage-only change and the requested write share the directory transaction.
func (idx labelIndex) freeKey(d *directoryTx, key string) error {
	target, blocked := idx.legacy[key]
	if !blocked {
		return nil
	}
	if _, chained := idx.legacy[target]; chained || idx.byName[target].ambiguous {
		return errAmbiguousLabel
	}
	_, err := d.Exec("UPDATE workspace_labels SET key=? WHERE key=?", target, key)
	return err
}

func validColor(value string) bool {
	return slices.Contains([]string{"violet", "sky", "emerald", "orange", "pink", "indigo", "teal", "red", "amber", "blue"}, value)
}

func (d *directoryTx) labels(r directoryRequest) (result, error) {
	if r.Type == "workspace.label.list.request" {
		if delta, err := d.labelDelta(r); err != nil || delta != nil {
			return delta, err
		}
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
	key := labelKey(name)
	idx, err := d.indexLabels()
	if err != nil {
		return nil, err
	}
	def, found := idx.byName[key]
	if def.ambiguous {
		return nil, errAmbiguousLabel
	}
	color := def.color
	if found {
		name = def.name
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
				if err = idx.freeKey(d, key); err != nil {
					return nil, err
				}
				if _, err = d.Exec("INSERT INTO workspace_labels VALUES(?,?,?)", key, name, color); err != nil {
					return nil, err
				}
				d.labelEvent = result{"kind": "upsert", "label": result{"name": name, "color": color}}
			}
		}
		labels, _ := w["labels"].([]any)
		if labels == nil {
			labels = []any{}
		}
		i := slices.IndexFunc(labels, func(x any) bool { return labelKey(str(x)) == key })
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
	if !found && r.Type != "workspace.label.delete.inspect.request" {
		if r.Type == "workspace.label.update.request" {
			return nil, errors.New("label_not_found: Label not found")
		}
		return out, nil
	}
	replacement := ""
	inspect := r.Type == "workspace.label.delete.inspect.request"
	if r.Type == "workspace.label.update.request" {
		originalColor := color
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
		if replacement == name && (r.Color == "" || r.Color == originalColor) {
			return result{"label": result{"name": name, "color": color}, "affectedWorkspaceCount": 0}, nil
		}
		newKey := labelKey(replacement)
		if other, taken := idx.byName[newKey]; taken && newKey != key {
			if other.ambiguous {
				return nil, errAmbiguousLabel
			}
			return nil, errors.New("label_name_taken: A label with that name already exists")
		}
		if newKey != def.storedKey {
			if err = idx.freeKey(d, newKey); err != nil {
				return nil, err
			}
		}
		if _, err = d.Exec("UPDATE workspace_labels SET key=?,name=?,color=? WHERE key=?", newKey, replacement, color, def.storedKey); err != nil {
			return nil, err
		}
		out["label"] = result{"name": replacement, "color": color}
		d.labelEvent = result{"kind": "upsert", "label": out["label"], "previousName": name}
	} else if !inspect {
		if _, err = d.Exec("DELETE FROM workspace_labels WHERE key=?", def.storedKey); err != nil {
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
	if err := d.recordLabelChange(); err != nil {
		return err
	}
	_, err := d.Exec("UPDATE directory_state SET label_head=?", d.labelHead)
	return err
}

// Match the protocol's normalized label key even for older mixed-case assignments.
// Close the read cursor before updating rows in the same table.
func (d *directoryTx) rewriteLabels(name, replacement string, inspect bool) (int, error) {
	rows, err := d.Query(`SELECT id,archived,json_extract(descriptor,'$.labels') FROM workspaces WHERE json_array_length(descriptor,'$.labels')>0`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	type edit struct {
		id       string
		archived bool
		labels   []string
	}
	var edits []edit
	key := labelKey(name)
	count := 0
	for rows.Next() {
		var id string
		var archived sql.NullString
		var b []byte
		if err = rows.Scan(&id, &archived, &b); err != nil {
			return 0, err
		}
		var labels []string
		if err = json.Unmarshal(b, &labels); err != nil {
			return 0, err
		}
		next := labels[:0]
		changed := false
		for _, label := range labels {
			if labelKey(label) != key {
				next = append(next, label)
				continue
			}
			changed = true
			if replacement != "" {
				next = append(next, replacement)
			}
		}
		if !changed {
			continue
		}
		count++
		if !inspect {
			edits = append(edits, edit{id, archived.Valid, next})
		}
	}
	if err = rows.Err(); err != nil {
		return 0, err
	}
	for _, item := range edits {
		if item.archived {
			raw, e := json.Marshal(item.labels)
			if e != nil {
				return 0, e
			}
			_, err = d.Exec("UPDATE workspaces SET descriptor=json_set(descriptor,'$.labels',json(?),'$.updatedAt',?) WHERE id=? AND archived IS NOT NULL", string(raw), nowISO(), item.id)
		} else {
			w, e := d.loadWorkspace(item.id)
			if e != nil {
				return 0, e
			}
			w["labels"] = item.labels
			err = d.storeWorkspace(w, nil)
		}
		if err != nil {
			return 0, err
		}
	}
	return count, nil
}
