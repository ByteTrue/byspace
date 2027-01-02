package daemon

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/netip"
)

const hostSchema = `
CREATE TABLE IF NOT EXISTS host_children(agent TEXT PRIMARY KEY REFERENCES agents(id) ON DELETE CASCADE,origin TEXT,public TEXT,parent TEXT,account TEXT);
CREATE TABLE IF NOT EXISTS host_grants(origin TEXT PRIMARY KEY,public TEXT UNIQUE,workspace TEXT,account TEXT);
CREATE TABLE IF NOT EXISTS hosts(id TEXT PRIMARY KEY,server TEXT UNIQUE NOT NULL,pin TEXT,seed BLOB,transport TEXT,addr TEXT,enabled BOOLEAN,status TEXT,last TEXT);
 CREATE TABLE IF NOT EXISTS host_receipts(host TEXT REFERENCES hosts(id) ON DELETE CASCADE,parent TEXT,agent TEXT,message TEXT,action TEXT,created TEXT,outcome TEXT,PRIMARY KEY(host,agent,message));
 CREATE TABLE IF NOT EXISTS host_watches(host TEXT REFERENCES hosts(id) ON DELETE CASCADE,parent TEXT REFERENCES agents(id) ON DELETE CASCADE,child TEXT,created TEXT,notice TEXT DEFAULT '',checked INTEGER DEFAULT 0,PRIMARY KEY(host,parent,child));
 CREATE TABLE IF NOT EXISTS host_pending(host TEXT,parent TEXT,child TEXT,PRIMARY KEY(host,parent,child),
 FOREIGN KEY(host,parent,child) REFERENCES host_watches(host,parent,child) ON DELETE CASCADE);
 CREATE TRIGGER IF NOT EXISTS replace_host AFTER UPDATE OF seed ON hosts WHEN NEW.seed<>OLD.seed BEGIN DELETE FROM host_watches WHERE host=OLD.id; DELETE FROM host_receipts WHERE host=OLD.id; END;
`

type host struct {
	id, server, pin, transport, addr, status string
	seed                                     []byte
	enabled                                  bool
	last                                     *string
}

func (h host) summary() result {
	return result{"registrationId": h.id, "serverId": h.server, "source": result{"id": "local", "key": h.id}, "label": nil, "metadata": result{}, "targetDescription": h.transport + " " + h.addr, "enabled": h.enabled, "status": h.status, "lastOnlineAt": h.last, "nextRetryAt": nil, "error": nil}
}
func (h host) linkPublicKey() string {
	return base64.StdEncoding.EncodeToString(h.signer().Public().(ed25519.PublicKey))
}
func (h host) signer() ed25519.PrivateKey { return ed25519.NewKeyFromSeed(h.seed) }
func (h *host) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&h.id, &h.server, &h.pin, &h.seed, &h.transport, &h.addr, &h.enabled, &h.status, &h.last)
}
func (a *access) hostDirectory() (result, error) {
	rows, e := a.db.Query("SELECT * FROM hosts ORDER BY id")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	list := []result{}
	for rows.Next() {
		var h host
		if e = h.scan(rows); e != nil {
			return nil, e
		}
		list = append(list, h.summary())
	}
	return result{"self": result{"serverId": a.serverID, "label": "BySpace"}, "hosts": list}, rows.Err()
}
func (a *access) hostsChanged() {
	for p := range a.peers {
		for id, topic := range p.subscriptions {
			if topic == "hosts" && a.caller(p).can("daemon.read") {
				if d, e := a.hostDirectory(); e == nil {
					p.emit("hosts.changed", result{"subscriptionId": id, "directory": d})
				}
			}
		}
	}
}

// Only a verified local owner may explicitly install a destination. Neither
// browser profiles nor agent-provided URLs participate in peer discovery.
func (a *access) hostCommand(args []string) (result, error) {
	if len(args) == 0 {
		return nil, invalid
	}
	op, v := args[0], args[1:]
	if len(v) == 0 {
		switch op {
		case "identity":
			return result{"serverId": a.serverID, "publicKey": a.publicKey}, nil
		case "ls":
			return a.hostDirectory()
		}
	}
	if op == "allow" && len(v) == 4 {
		if v[0] == a.serverID || !relayID.MatchString(v[0]) || canonical(v[1], 32) == nil || a.data.account(v[3]) == nil || !a.activeWorkspace(result{"workspaceId": v[2]}) {
			return nil, invalid
		}
		if _, err := a.db.Exec("INSERT INTO host_grants VALUES(?,?,?,?)", v[0], v[1], v[2], v[3]); err != nil {
			return nil, errors.New("grant_conflict: revoke the previous link first")
		}
		return result{"origin": v[0], "workspaceId": v[2], "accountId": v[3]}, nil
	}
	if op == "revoke" && len(v) == 1 {
		res, err := a.db.Exec("DELETE FROM host_grants WHERE origin=?", v[0])
		if err != nil {
			return nil, err
		}
		n, _ := res.RowsAffected()
		return result{"revoked": n == 1}, nil
	}
	var h host
	if op != "add" {
		if len(v) == 0 || h.scan(a.db.QueryRow("SELECT * FROM hosts WHERE id=?", v[0])) != nil {
			return nil, invalid
		}
		v = v[1:]
	}
	defer a.hostsChanged()
	if op == "rm" || op == "replace" {
		parents, err := a.pendingHosts(h.id)
		if err != nil {
			return nil, err
		}
		for parent := range parents {
			defer a.settleWatches(parent)
		}
	}
	switch op {
	case "receipts":
		if len(v) != 0 {
			return nil, invalid
		}
		rows, err := a.db.Query("SELECT parent,agent,message,action,created,outcome FROM host_receipts WHERE host=? ORDER BY rowid DESC LIMIT 100", h.id)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		list := []result{}
		for rows.Next() {
			var parent, agent, message, action, created, outcome string
			if err = rows.Scan(&parent, &agent, &message, &action, &created, &outcome); err != nil {
				return nil, err
			}
			list = append(list, result{"serverId": h.server, "parentAgentId": parent, "agentId": agent, "messageId": nullable(message), "action": action, "createdAt": created, "outcome": outcome})
		}
		return result{"receipts": list}, rows.Err()
	case "enable", "disable", "rm":
		if len(v) != 0 {
			return nil, invalid
		}
		if op == "rm" {
			_, e := a.db.Exec("DELETE FROM hosts WHERE id=?", h.id)
			return result{"removed": h.id}, e
		}
		h.enabled = op == "enable"
		h.status = "disabled"
		if h.enabled {
			h.status = "offline"
		}
		_, e := a.db.Exec("UPDATE hosts SET enabled=?,status=? WHERE id=?", h.enabled, h.status, h.id)
		return h.summary(), e
	case "add", "update", "replace":
		if len(v) != 4 || (v[0] != "direct" && v[0] != "relay") || !relayID.MatchString(v[2]) || canonical(v[3], 32) == nil {
			return nil, invalid
		}
		addr, e := netip.ParseAddrPort(v[1])
		if e != nil || addr.Port() == 0 || addr.Addr().Zone() != "" || !(addr.Addr().IsLoopback() || addr.Addr().IsPrivate()) {
			return nil, invalid
		}
		if v[2] == a.serverID || v[3] == a.publicKey && op == "add" {
			return nil, errors.New("self_host: cannot register local daemon")
		}
		if op == "update" && (h.server != v[2] || h.pin != v[3]) {
			return nil, errors.New("server_id_mismatch: explicit replacement required")
		}
		if v[3] == a.publicKey {
			return nil, invalid
		}
		var count int
		if a.db.QueryRow("SELECT count(*) FROM hosts WHERE id<>? AND (server=? OR pin=?)", h.id, v[2], v[3]).Scan(&count) != nil || count != 0 {
			return nil, errors.New("duplicate_host: identity already registered")
		}
		if op == "add" {
			if a.db.QueryRow("SELECT count(*) FROM hosts").Scan(&count) != nil || count >= 128 {
				return nil, invalid
			}
			h.id = "hst_" + newAgentID()
			h.enabled = true
		}
		if op != "update" {
			h.seed = make([]byte, 32)
			rand.Read(h.seed)
			h.last = nil
		}
		h.transport, h.addr, h.server, h.pin = v[0], v[1], v[2], v[3]
		h.status = "offline"
		if !h.enabled {
			h.status = "disabled"
		}
		_, e = a.db.Exec(`INSERT INTO hosts VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET server=excluded.server,pin=excluded.pin,seed=excluded.seed,transport=excluded.transport,addr=excluded.addr,status=excluded.status,last=excluded.last`, h.id, h.server, h.pin, h.seed, h.transport, h.addr, h.enabled, h.status, h.last)
		data := h.summary()
		data["linkPublicKey"] = h.linkPublicKey()
		data["origin"] = a.serverID
		return data, e
	}
	return nil, invalid
}
