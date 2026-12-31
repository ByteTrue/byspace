package daemon

import (
	"slices"
	"strings"
)

// The journal lives only for this database connection. Eviction and a new
// connection both fall back to the durable snapshot, never a partial delta.
const labelJournal = `CREATE TEMP TABLE IF NOT EXISTS label_changes(
 seq INTEGER PRIMARY KEY, previous TEXT NOT NULL, name TEXT NOT NULL, color TEXT NOT NULL)`

func (d *directoryTx) recordLabelChange() error {
	if _, err := d.Exec(labelJournal); err != nil {
		return err
	}
	prev := str(d.labelEvent["previousName"])
	label, _ := d.labelEvent["label"].(result)
	if d.labelEvent["kind"] == "remove" {
		prev = str(d.labelEvent["name"])
	}
	if _, err := d.Exec("INSERT INTO temp.label_changes VALUES(?,?,?,?)", d.labelHead, prev, str(label["name"]), str(label["color"])); err != nil {
		return err
	}
	_, err := d.Exec("DELETE FROM temp.label_changes WHERE seq<=?", d.labelHead-256)
	return err
}

func (d *directoryTx) labelDelta(r directoryRequest) (result, error) {
	if r.Sync == nil || r.Sync.Generation != d.generation || r.Sync.AfterSeq < 0 || r.Sync.AfterSeq > d.labelHead || d.labelHead-r.Sync.AfterSeq > 256 {
		return nil, nil
	}
	if _, err := d.Exec(labelJournal); err != nil {
		return nil, err
	}
	rows, err := d.Query("SELECT seq,previous,name,color FROM temp.label_changes WHERE seq>? ORDER BY seq", r.Sync.AfterSeq)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	labels, removals := []result{}, []result{}
	existed := map[string]bool{}
	head := r.Sync.AfterSeq
	for rows.Next() {
		var seq int64
		var prev, name, color string
		if err = rows.Scan(&seq, &prev, &name, &color); err != nil {
			return nil, err
		}
		if seq != head+1 {
			return nil, nil
		}
		head = seq
		same := func(key string) func(result) bool {
			return func(v result) bool { return strings.ToLower(str(v["name"])) == key }
		}
		if prev != "" {
			key := strings.ToLower(prev)
			created := slices.ContainsFunc(labels, same(key)) && !existed[key]
			labels = slices.DeleteFunc(labels, same(key))
			if !created {
				existed[key] = true
				removals = slices.DeleteFunc(removals, same(key))
				removals = append(removals, result{"name": prev, "seq": seq})
			}
		}
		if name != "" {
			key := strings.ToLower(name)
			removals = slices.DeleteFunc(removals, same(key))
			labels = append(labels, result{"name": name, "color": color})
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if head != d.labelHead {
		return nil, nil
	}
	return result{"labels": labels, "sync": result{"mode": "changes", "generation": d.generation, "headSeq": head, "removals": removals}}, nil
}
