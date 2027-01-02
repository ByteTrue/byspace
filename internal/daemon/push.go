package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const pushSchema = `
CREATE TABLE IF NOT EXISTS phones(
 token TEXT PRIMARY KEY, account TEXT NOT NULL, session TEXT NOT NULL,
 credential TEXT NOT NULL, password_epoch TEXT NOT NULL, expires INTEGER NOT NULL,
 revision TEXT NOT NULL, preferences BLOB NOT NULL
);
-- A removed device and its alerts expire in the same transaction, even
-- when the account is edited while the worker is offline.
CREATE TRIGGER IF NOT EXISTS remove_device_phones AFTER UPDATE ON authorization
BEGIN
 DELETE FROM phones WHERE credential != '' AND credential NOT IN
 (SELECT json_extract(value,'$.id') FROM json_each(CAST(NEW.snapshot AS TEXT),'$.Credentials'));
END;`

var expoToken = regexp.MustCompile(`^Expo(nent)?PushToken\[[a-zA-Z0-9_-]{1,255}\]$`)

type pushPreferences struct {
	Enabled      *bool
	HidePreviews *bool
	Events       map[string]bool
}

const phoneLease = 48 * time.Hour

func (a *access) registerPhone(p *peer, r AccessRequest) {
	token := strings.TrimSpace(r.Token)
	if p.private || !expoToken.MatchString(token) || !a.caller(p).can("workspace.read") {
		return
	}
	epoch := ""
	if p.credential == "" {
		if a.password == "" {
			return
		}
		epoch = digest(a.password)
	}
	// Legacy clients may renew a subscription without preferences, or
	// update event choices without knowing the preview setting.
	if r.Preferences == nil || r.Preferences.HidePreviews == nil {
		var raw []byte
		err := a.db.QueryRow("SELECT preferences FROM phones WHERE token=? AND expires>?", token, time.Now().Unix()).Scan(&raw)
		if err == nil {
			var previous *pushPreferences
			if json.Unmarshal(raw, &previous) != nil {
				return
			}
			if r.Preferences == nil {
				r.Preferences = previous
			} else if previous != nil {
				r.Preferences.HidePreviews = previous.HidePreviews
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return
		}
	}
	prefs, err := json.Marshal(r.Preferences)
	if err != nil || len(prefs) > 2048 {
		return
	}
	now := time.Now()
	a.db.Exec("DELETE FROM phones WHERE expires<=?", now.Unix())
	_, err = a.db.Exec(`INSERT OR REPLACE INTO phones VALUES(?,?,?,?,?,?,?,?)`, token, p.account, p.id, p.credential, epoch, now.Add(phoneLease).Unix(), rand.Text(), prefs)
	if err == nil {
		p.pushToken = token
		p.renewAfter = now.Add(time.Hour)
	}
}

func (a *access) renewPhone(p *peer) {
	now := time.Now()
	if p.pushToken == "" || now.Before(p.renewAfter) || !a.caller(p).can("workspace.read") {
		return
	}
	// A superseded login cannot take a token back by sending a heartbeat.
	if _, err := a.db.Exec("UPDATE phones SET expires=? WHERE token=? AND session=? AND expires>?", now.Add(phoneLease).Unix(), p.pushToken, p.id, now.Unix()); err == nil {
		p.renewAfter = now.Add(time.Hour)
	}
}

func (a *access) unregisterPhone(p *peer, token string) error {
	var owner string
	err := a.db.QueryRow("SELECT account FROM phones WHERE token=? AND expires>?", token, time.Now().Unix()).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if owner != p.account && !a.caller(p).can("access.manage") {
		return denied
	}
	_, err = a.db.Exec("DELETE FROM phones WHERE token=?", token)
	if p.pushToken == token {
		p.pushToken = ""
	}
	return err
}

func (a *access) evictPhones(caller account, r AccessRequest) error {
	if r.AccountID != "" {
		if r.AccountID == "owner" && caller.ID != "owner" {
			return denied
		}
		_, err := a.db.Exec("DELETE FROM phones WHERE account=?", r.AccountID)
		return err
	}
	if caller.ID != "owner" {
		var owner bool
		if err := a.db.QueryRow("SELECT EXISTS(SELECT 1 FROM phones WHERE session=? AND account='owner')", r.SessionID).Scan(&owner); err != nil {
			return err
		}
		if owner {
			return denied
		}
	}
	_, err := a.db.Exec("DELETE FROM phones WHERE session=?", r.SessionID)
	return err
}

type pushBatch struct {
	revisions map[string]string
	event     result
}

func (a *access) startPush(parent context.Context, url string) func() {
	ctx, cancel := context.WithCancel(parent)
	jobs := make(chan pushBatch, 64)
	done := make(chan struct{})
	a.pushes = jobs
	go func() {
		defer close(done)
		client := &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		for {
			select {
			case <-ctx.Done():
				return
			case job := <-jobs:
				messages := a.pushMessages(job)
				if len(messages) > 0 {
					a.sendPush(ctx, client, url, job, messages)
				}
			}
		}
	}()
	return func() {
		a.mu.Lock()
		a.pushes = nil
		a.mu.Unlock()
		cancel()
		<-done
	}
}

// Keep revision IDs, never stale grants. No network calls under access.mu.
func (a *access) queuePush(event result, present map[string]*peer) {
	if a.pushes == nil {
		return
	}
	rows, err := a.db.Query("SELECT token,revision,account FROM phones WHERE expires>?", time.Now().Unix())
	if err != nil {
		return
	}
	defer rows.Close()
	revisions := make(map[string]string)
	submit := func() {
		select {
		case a.pushes <- pushBatch{revisions, event}:
		default:
		}
	}
	for rows.Next() {
		var token, revision, account string
		if rows.Scan(&token, &revision, &account) != nil {
			return
		}
		if _, here := present[account]; here {
			continue
		}
		revisions[token] = revision
		if len(revisions) == 100 {
			submit()
			revisions = make(map[string]string)
		}
	}
	if len(revisions) > 0 {
		submit()
	}
}

func (a *access) pushMessages(job pushBatch) []result {
	a.mu.Lock()
	defer a.mu.Unlock()
	var messages []result
	for token, revision := range job.revisions {
		var account, cred, epoch string
		var prefs []byte
		if a.db.QueryRow(`SELECT account,credential,password_epoch,preferences FROM phones WHERE token=? AND revision=? AND expires>?`, token, revision, time.Now().Unix()).Scan(&account, &cred, &epoch, &prefs) != nil {
			continue
		}
		current := a.data.account(account)
		if current == nil || !current.can("workspace.read") {
			continue
		}
		allowed := cred == "" && account == "owner" && a.password != "" && digest(a.password) == epoch
		for _, c := range a.data.Credentials {
			if c.AccountID == account && c.ID == cred && c.RevokedAt == nil {
				allowed = true
				break
			}
		}
		var p *pushPreferences
		if !allowed || json.Unmarshal(prefs, &p) != nil {
			continue
		}
		if msg := p.message(token, job.event); msg != nil {
			messages = append(messages, msg)
		}
	}
	return messages
}

func (p *pushPreferences) message(token string, event result) result {
	reason := str(event["reason"])
	notice := object(event["notification"])
	var key string
	var data, hidden result
	if notice != nil {
		key = map[string]string{"finished": "agentFinished", "permission": "agentPermission", "error": "agentError"}[reason]
		data = object(notice["data"])
		hidden = result{"serverId": data["serverId"], "agentId": data["agentId"]}
	} else {
		key = map[string]string{"finished": "terminalFinished", "needs_input": "terminalNeedsInput"}[reason]
		notice = event
		hidden = result{"serverId": event["serverId"], "terminalId": event["terminalId"], "workspaceId": event["workspaceId"]}
		data = result{"serverId": event["serverId"], "terminalId": event["terminalId"], "workspaceId": event["workspaceId"], "cwd": event["cwd"]}
	}
	if key == "" {
		return nil
	}
	body := notice["body"]
	if p == nil {
		// Clients without explicit preferences expect finishes but not errors.
		if reason == "error" {
			return nil
		}
	} else {
		enabled, ok := p.Events[key]
		if !ok {
			enabled = reason != "finished"
		}
		if !enabled || p.Enabled != nil && !*p.Enabled {
			return nil
		}
		if p.HidePreviews != nil && *p.HidePreviews {
			data = hidden
			body = "Open BySpace to view."
		}
	}
	return result{"to": token, "title": notice["title"], "body": body, "data": data, "sound": "default", "priority": "high"}
}

func (a *access) sendPush(ctx context.Context, client *http.Client, url string, job pushBatch, messages []result) {
	b, err := json.Marshal(messages)
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	var tickets struct {
		Data []struct {
			Status  string
			Details struct{ Error string }
		}
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&tickets) != nil || len(tickets.Data) != len(messages) {
		return
	}
	for i, t := range tickets.Data {
		if t.Status == "error" && (t.Details.Error == "DeviceNotRegistered" || t.Details.Error == "InvalidCredentials") {
			token := str(messages[i]["to"])
			a.db.Exec("DELETE FROM phones WHERE token=? AND revision=?", token, job.revisions[token])
		}
	}
}
