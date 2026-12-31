package daemon

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
)

const archiveHeadLimit = 100
const archiveHeadTitles = 50

// Partition by workspace for the passive session list. An empty key means
// the workspace archive, never a query over every session.
type archivePage struct {
	items      []result
	older, cut bool
}

func (d *directoryTx) archivePage(workspace string) (archivePage, error) {
	var page archivePage
	if workspace != "" {
		rows, err := d.Query(`SELECT a.id,json_extract(a.snapshot,'$.title'),json_extract(a.snapshot,'$.provider'),json_extract(a.snapshot,'$.archivedAt')
 FROM agents a JOIN workspaces w ON a.workspace=w.id
 WHERE w.id=? AND w.archived IS NULL AND json_extract(a.snapshot,'$.archivedAt') IS NOT NULL
 AND NOT coalesce(json_extract(a.snapshot,'$.internal'),0)
 AND (coalesce(json_extract(w.descriptor,'$.background'),0) OR NOT coalesce(json_extract(a.snapshot,'$.background'),0))
 AND json_extract(a.snapshot,'$.labels."paseo.parent-agent-id"') IS NULL
 ORDER BY 4 DESC,a.id ASC LIMIT ?`, workspace, archiveHeadLimit+1)
		if err != nil {
			return page, err
		}
		defer rows.Close()
		for rows.Next() {
			if len(page.items) == archiveHeadLimit {
				page.older = true
				break
			}
			var id, provider, at string
			var title sql.NullString
			if err = rows.Scan(&id, &title, &provider, &at); err != nil {
				return page, err
			}
			page.items = append(page.items, result{"id": id, "provider": provider, "title": nullable(title.String), "archivedAt": at})
		}
		return page, rows.Err()
	}
	for _, background := range []bool{false, true} {
		rows, err := d.Query(`SELECT w.id,w.archived,json_extract(w.descriptor,'$.name'),json_extract(w.descriptor,'$.projectId'),json_extract(p.descriptor,'$.projectDisplayName'),json_extract(w.descriptor,'$.branch')
 FROM workspaces w LEFT JOIN projects p ON w.project=p.id
 WHERE w.archived IS NOT NULL AND (w.project IS NULL OR p.id IS NOT NULL)
 AND coalesce(json_extract(w.descriptor,'$.background'),0)=?
 ORDER BY w.archived DESC,w.id ASC LIMIT ?`, background, archiveHeadLimit+1)
		if err != nil {
			return page, err
		}
		start := len(page.items)
		for rows.Next() {
			if len(page.items)-start == archiveHeadLimit {
				page.older = true
				break
			}
			var id, at, name string
			var project, display, branch sql.NullString
			if err = rows.Scan(&id, &at, &name, &project, &display, &branch); err != nil {
				rows.Close()
				return page, err
			}
			page.items = append(page.items, result{"workspaceId": id, "archivedAt": at, "name": name, "projectId": nullable(project.String), "projectName": nullable(display.String), "branch": nullable(branch.String), "background": background})
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return page, err
		}
	}
	slices.SortFunc(page.items, func(x, y result) int {
		if n := strings.Compare(str(y["archivedAt"]), str(x["archivedAt"])); n != 0 {
			return n
		}
		return strings.Compare(str(x["workspaceId"]), str(y["workspaceId"]))
	})
	for _, w := range page.items {
		agents, cut, e := d.archiveTitles(str(w["workspaceId"]), w["background"] == true)
		if e != nil {
			return page, e
		}
		w["agents"] = agents
		page.cut = page.cut || cut
	}
	return page, nil
}

// Always include the last used session, then only titles that can match a search.
func (d *directoryTx) archiveTitles(id string, background bool) ([]result, bool, error) {
	rows, e := d.Query(`SELECT id,json_extract(snapshot,'$.title'),json_extract(snapshot,'$.provider')
 FROM agents WHERE workspace=? AND NOT coalesce(json_extract(snapshot,'$.internal'),0)
 AND (? OR NOT coalesce(json_extract(snapshot,'$.background'),0))
 ORDER BY coalesce(json_extract(snapshot,'$.lastUserMessageAt'),json_extract(snapshot,'$.createdAt')) DESC,seq DESC`, id, background)
	if e != nil {
		return nil, false, e
	}
	defer rows.Close()
	items := []result{}
	for rows.Next() {
		var aid, provider string
		var title sql.NullString
		if e = rows.Scan(&aid, &title, &provider); e != nil {
			return nil, false, e
		}
		if len(items) > 0 && title.String == "" {
			continue
		}
		if len(items) == archiveHeadTitles {
			return items, true, nil
		}
		items = append(items, result{"id": aid, "title": nullable(title.String), "provider": provider})
	}
	return items, false, rows.Err()
}

type archiveCursor struct {
	Epoch    string
	AfterSeq int64
}
type archiveView struct {
	workspace, epoch string
	head, floor      int64
	items            []result
	removed          map[string]int64
	meta             result
}

func (v *archiveView) key(w result) string {
	if v.workspace == "" {
		return str(w["workspaceId"])
	}
	return str(w["id"])
}

func (v *archiveView) replace(page archivePage) bool {
	meta := result{"hasOlder": page.older, "complete": !page.older && !page.cut}
	previous := map[string]result{}
	for _, old := range v.items {
		previous[v.key(old["value"].(result))] = old
	}
	next := make([]result, 0, len(page.items))
	changed := !reflect.DeepEqual(meta, v.meta)
	seq := v.head + 1
	if v.epoch == "" {
		v.epoch = rand.Text()
		v.removed = map[string]int64{}
	}
	for _, item := range page.items {
		id := v.key(item)
		old := previous[id]
		delete(previous, id)
		if !reflect.DeepEqual(old["value"], item) {
			changed = true
			old = result{"seq": seq, "value": item}
			delete(v.removed, id)
		}
		next = append(next, old)
	}
	if len(previous) == 0 && !changed {
		return false
	}

	v.items, v.meta, v.head = next, meta, seq
	// Advancing past retained removals requires a snapshot, not a guessed delta.
	if len(v.removed) > 400 {
		clear(v.removed)
		v.floor = seq - 1
	}
	for id := range previous {
		v.removed[id] = seq
	}
	return true
}

func (v *archiveView) delta(after int64) result {
	up, removed := []result{}, []result{}
	for _, entry := range v.items {
		if entry["seq"].(int64) > after {
			up = append(up, entry)
		}
	}
	for id, seq := range v.removed {
		if seq > after {
			removed = append(removed, result{"id": id, "seq": seq})
		}
	}
	return result{"upserts": up, "removals": removed, "meta": v.meta}
}

func (v *archiveView) reply(cursor *archiveCursor) result {
	sync := result{"epoch": v.epoch, "headSeq": v.head}
	reason := "no_cursor"
	if cursor != nil {
		switch {
		case cursor.Epoch != v.epoch:
			reason = "epoch_changed"
		case cursor.AfterSeq < v.floor || cursor.AfterSeq > v.head:
			reason = "cursor_expired"
		default:
			sync["mode"] = "changes"
			return result{"sync": sync, "delta": v.delta(cursor.AfterSeq), "error": nil}
		}
	}
	sync["mode"], sync["reason"] = "snapshot", reason
	return result{"sync": sync, "snapshot": result{"items": v.items, "meta": v.meta}, "error": nil}
}

// A local desktop owner can only subscribe to the same two sets the existing
// lists expose. The permission is rechecked before publishing every delta.
func (a *access) localArchiveReader(p *peer) bool {
	return p.private && p.account == "owner" && a.caller(p).can("workspace.read")
}

func (a *access) archiveRequest(p *peer, kind, requestID string, raw []byte) {
	response := strings.TrimSuffix(kind, "request") + "response"
	fail := func(reason string) { p.emit(response, result{"requestId": requestID, "error": reason}) }
	if !a.localArchiveReader(p) {
		fail("Archive view unavailable")
		return
	}
	var r struct {
		Args      *struct{ WorkspaceID string }
		Sync      *archiveCursor
		Subscribe *struct{}
	}
	if json.Unmarshal(raw, &r) != nil || r.Args == nil || requestID == "" || ((kind == "agent.archive.sync.request") != (r.Args.WorkspaceID != "")) {
		fail("Invalid archive request")
		return
	}
	workspace := r.Args.WorkspaceID
	topic := "archive:" + workspace
	view := p.archiveViews[topic]
	if view == nil {
		if p.archiveViews == nil {
			p.archiveViews = map[string]*archiveView{}
		}
		if len(p.archiveViews) >= 32 {
			for key := range p.archiveViews {
				if !p.holdsArchive(key) {
					delete(p.archiveViews, key)
					break
				}
			}
			if len(p.archiveViews) >= 32 {
				fail("Too many open archive views")
				return
			}
		}
		view = &archiveView{workspace: workspace}
	}
	if err := a.readArchiveView(p, topic, view); err != nil {
		fail("Could not read local archive")
		return
	}
	p.archiveViews[topic] = view
	out := view.reply(r.Sync)
	out["requestId"] = requestID
	if r.Subscribe != nil {
		p.subscribe(out, topic)
	}
	p.emit(response, out)
}

func (p *peer) holdsArchive(topic string) bool {
	for _, key := range p.subscriptions {
		if key == topic {
			return true
		}
	}
	return false
}

func (a *access) readArchiveView(p *peer, topic string, v *archiveView) error {
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	d := directoryTx{Tx: tx}
	page, err := d.archivePage(v.workspace)
	if err != nil {
		return err
	}
	prev := v.head
	if !v.replace(page) || prev == 0 {
		return nil
	}
	kind := "workspace.archive.update"
	if v.workspace != "" {
		kind = "agent.archive.update"
	}
	for id, key := range p.subscriptions {
		if key == topic {
			p.emit(kind, result{"subscriptionId": id, "epoch": v.epoch, "prevSeq": prev, "seq": v.head, "event": v.delta(prev)})
		}
	}
	return nil
}

// Called after metadata mutations, under the existing directory lock.
// No polling, file scans or writes. A released view is idle until resumed.
func (a *access) refreshArchiveViews() {
	for p := range a.peers {
		if len(p.archiveViews) == 0 || !a.localArchiveReader(p) {
			continue
		}
		for topic, v := range p.archiveViews {
			if p.holdsArchive(topic) {
				_ = a.readArchiveView(p, topic, v)
			}
		}
	}
}
