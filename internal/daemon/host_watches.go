package daemon

import (
	"database/sql"
	"time"
)

type hostWatch struct{ id, parent, child, notice, created string }

func (a *access) pendingHosts(host string) (map[string]int, error) {
	rows, err := a.db.Query("SELECT parent,count(*) FROM host_pending WHERE ?='' OR host=? GROUP BY parent", host, host)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var parent string
		var count int
		if err := rows.Scan(&parent, &count); err != nil {
			return nil, err
		}
		counts[parent] = count
	}
	return counts, rows.Err()
}

func (a *access) trackHost(host, parent, child, status string) {
	var change sql.Result
	var err error
	if status == "running" || status == "permission" {
		change, err = a.db.Exec("INSERT INTO host_pending SELECT host,parent,child FROM host_watches WHERE host=? AND parent=? AND child=? ON CONFLICT DO NOTHING", host, parent, child)
	} else {
		change, err = a.db.Exec("DELETE FROM host_pending WHERE host=? AND parent=? AND child=?", host, parent, child)
	}
	if err == nil {
		if n, _ := change.RowsAffected(); n > 0 {
			a.settleWatches(parent)
		}
	}
}

// Only explicitly subscribed children are polled. Never resume a mutation.
// A watch is dropped on denial, retained on interruption and disabled
// together with its registration. A new identity cannot inherit a watch.
func (a *access) startHostWatches() {
	a.sessions.group.Add(1)
	go func() {
		defer a.sessions.group.Done()
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		busy := map[hostWatch]bool{}
		for {
			select {
			case <-a.sessions.ctx.Done():
				return
			case <-tick.C:
				a.mu.Lock()
				if len(busy) < 4 {
					a.pollHosts(busy)
				}
				a.mu.Unlock()
			}
		}
	}()
}
func (a *access) pollHosts(busy map[hostWatch]bool) {
	rows, e := a.db.Query("SELECT host,parent,child,notice,created FROM host_watches JOIN hosts ON id=host WHERE enabled ORDER BY checked LIMIT 8")
	if e != nil {
		return
	}
	var watches []hostWatch
	for rows.Next() {
		var w hostWatch
		if rows.Scan(&w.id, &w.parent, &w.child, &w.notice, &w.created) == nil && !busy[w] {
			watches = append(watches, w)
		}
	}
	rows.Close()
	for _, w := range watches {
		if len(busy) >= 4 {
			return
		}
		var h host
		if h.scan(a.db.QueryRow("SELECT * FROM hosts WHERE id=?", w.id)) != nil {
			continue
		}
		active := func() bool {
			var live bool
			s, e := a.loadAgent(w.parent)
			owner := a.data.account("owner")
			return e == nil && owner != nil && (&agentRun{a: a, agent: s, owner: *owner}).permitsTool("subscribe_agent") && a.db.QueryRow("SELECT EXISTS(SELECT 1 FROM host_watches WHERE host=? AND parent=? AND child=? AND created=?)", w.id, w.parent, w.child, w.created).Scan(&live) == nil && live
		}
		remove := func() {
			a.db.Exec("DELETE FROM host_watches WHERE host=? AND parent=? AND child=? AND created=?", w.id, w.parent, w.child, w.created)
			a.settleWatches(w.parent)
		}
		if !active() {
			remove()
			continue
		}
		busy[w] = true
		a.db.Exec("UPDATE host_watches SET checked=? WHERE host=? AND parent=? AND child=?", time.Now().UnixMilli(), w.id, w.parent, w.child)
		a.requestHost(h, hostRequest{Action: "subscribe_agent", Parent: w.parent, Agent: w.child, Permissions: hostPermissions}, active, func(out hostReply) {
			delete(busy, w)
			if out.Error == "authorization_changed" {
				return
			}
			if out.Error == "permission_denied" || out.Error == "request_declined" {
				remove()
				return
			}
			if out.Error == "" {
				a.trackHost(w.id, w.parent, w.child, out.Status)
			}
			if out.Error != "" || out.Status == "running" || w.notice == out.Status+out.Stamp {
				return
			}
			s, e := a.loadAgent(w.parent)
			if e != nil {
				return
			}
			w.notice = out.Status + out.Stamp
			msg := "Agent " + w.child + " on " + h.server + ": " + out.Status + "."
			a.commitAgent(s, result{"type": "notification", "level": "info", "message": msg, "remoteDelivery": w}, false)
		})
	}
}
