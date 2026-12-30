package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/schedule"
)

const scheduleSchema = `CREATE TABLE IF NOT EXISTS schedules(
 id TEXT PRIMARY KEY, record TEXT NOT NULL CHECK(json_valid(record)));`

type scheduleRecord struct {
	Owner, Device, Source, PasswordRevision string
	Private, Manual                         bool
	Summary                                 result
	Runs                                    []result
}

func (s scheduleRecord) target() result { return object(s.Summary["target"]) }
func (s scheduleRecord) config() result { return object(s.target()["config"]) }
func (s scheduleRecord) agent() string  { return str(s.target()["agentId"]) }
func (s scheduleRecord) id() string     { return str(s.Summary["id"]) }
func (s scheduleRecord) full() result   { out := maps.Clone(s.Summary); out["runs"] = s.Runs; return out }
func (s scheduleRecord) next(now time.Time) (string, error) {
	var c schedule.Cadence
	raw, _ := json.Marshal(s.Summary["cadence"])
	if json.Unmarshal(raw, &c) != nil {
		return "", errors.New("Invalid schedule cadence")
	}
	t, e := c.Next(now)
	return slot(t), e
}
func slot(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }
func (a *access) schedules(id string) ([]scheduleRecord, error) {
	query := "SELECT record FROM schedules"
	var args []any
	if id != "" {
		query += " WHERE id=?"
		args = append(args, id)
	}
	rows, e := a.db.Query(query+" ORDER BY rowid DESC", args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []scheduleRecord
	for rows.Next() {
		var raw []byte
		var s scheduleRecord
		if e = rows.Scan(&raw); e != nil {
			return nil, e
		}
		if e = json.Unmarshal(raw, &s); e != nil {
			return nil, e
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
func (a *access) saveSchedule(s scheduleRecord, remove bool) error {
	var e error
	if remove {
		_, e = a.db.Exec("DELETE FROM schedules WHERE id=?", s.id())
	} else {
		b, err := json.Marshal(s)
		if err != nil {
			return err
		}
		_, e = a.db.Exec("INSERT INTO schedules VALUES(?,?) ON CONFLICT(id) DO UPDATE SET record=excluded.record", s.id(), string(b))
	}
	if e == nil {
		if s.agent() != "" {
			a.publishHeartbeat(s, remove)
		}
		if remove {
			delete(a.scheduleDue, s.id())
		} else {
			a.trackSchedule(s)
		}
	}
	return e
}
func (s scheduleRecord) allowed(c account) bool {
	return c.can("automation.manage") && c.can("workspace.read") && c.can("workspace.write") && (s.agent() != "" || c.can("workspace.manage"))
}
func (a *access) scheduleFrame(p *peer, raw []byte) bool {
	var r struct{ Type, RequestID string }
	if json.Unmarshal(raw, &r) != nil || !strings.HasPrefix(r.Type, "schedule/") && r.Type != "heartbeat.live.sync.request" {
		return false
	}
	var req result
	json.Unmarshal(raw, &req)
	var out result
	var e error
	if r.Type == "heartbeat.live.sync.request" {
		out, e = a.liveHeartbeats(p, req)
		if e == nil {
			out["requestId"], out["error"] = r.RequestID, nil
			p.emit("heartbeat.live.sync.response", out)
			return true
		}
	} else {
		out, e = a.scheduleRPC(p, req, "")
	}
	if e != nil {
		code := "schedule_request_failed"
		if e == denied {
			code = "permission_denied"
		}
		p.emit("rpc_error", result{"requestId": r.RequestID, "requestType": r.Type, "error": e.Error(), "code": code})
	} else if out != nil {
		out["error"], out["requestId"] = nil, r.RequestID
		p.emit(r.Type+"/response", out)
	}
	return true
}
func (a *access) scheduleRPC(p *peer, r result, source string) (result, error) {
	caller := a.caller(p)
	if !caller.can("automation.manage") || !caller.can("workspace.read") {
		return nil, denied
	}
	op := strings.TrimPrefix(str(r["type"]), "schedule/")
	id := str(r["scheduleId"])
	now := time.Now()
	var s scheduleRecord
	if op == "create" {
		target := object(r["target"])
		if target["type"] == "self" {
			target["type"] = "agent"
		}
		s = scheduleRecord{Owner: caller.ID, Source: source, Device: p.credential, Private: p.private, PasswordRevision: digest(a.password), Runs: []result{}, Summary: result{"id": newAgentID(), "status": "active", "target": target, "createdAt": slot(now), "lastRunAt": nil, "pausedAt": nil, "expiresAt": nil, "name": nil, "maxRuns": nil}}
		if source != "" && strings.TrimSpace(str(r["name"])) != "" {
			list, e := a.schedules("")
			if e != nil {
				return nil, e
			}
			for _, prior := range list {
				if prior.Source != source || prior.Owner != s.Owner || prior.Summary["name"] != strings.TrimSpace(str(r["name"])) || prior.Summary["status"] == "completed" || prior.agent() != s.agent() || prior.config()["cwd"] != s.config()["cwd"] || prior.config()["provider"] != s.config()["provider"] {
					continue
				}
				if prior.running() != nil {
					return nil, errors.New("Schedule already running")
				}
				s.Summary["id"], s.Summary["createdAt"], s.Summary["cadence"], s.Runs = prior.id(), prior.Summary["createdAt"], prior.Summary["cadence"], prior.Runs
				if s.config() != nil && s.config()["archiveOnFinish"] == nil && prior.config()["archiveOnFinish"] != nil {
					s.config()["archiveOnFinish"] = prior.config()["archiveOnFinish"]
				}
				break
			}
		}
	} else {
		if op != "list" && id == "" {
			return nil, errors.New("Schedule ID required")
		}
		records, e := a.schedules(id)
		if e != nil {
			return nil, e
		}
		if op == "list" {
			items := []result{}
			for _, rec := range records {
				items = append(items, rec.Summary)
			}
			return result{"schedules": items}, nil
		}
		if len(records) == 0 {
			return nil, fmt.Errorf("Schedule %s not found", id)
		}
		s = records[0]
	}
	m := s.Summary
	if op != "inspect" && op != "logs" && s.Owner != caller.ID && caller.ID != "owner" {
		return nil, denied
	}
	switch op {
	case "run-once":
		if !s.allowed(caller) {
			return nil, denied
		}
		return nil, a.dispatchSchedule(s, now, func(final scheduleRecord, e error) {
			if !a.peers[p] || !final.allowed(a.caller(p)) {
				return
			}
			if e != nil {
				p.emit("rpc_error", result{"requestId": r["requestId"], "requestType": r["type"], "error": e.Error(), "code": "schedule_request_failed"})
				return
			}
			p.emit("schedule/run-once/response", result{"requestId": r["requestId"], "schedule": final.full(), "error": nil})
		})
	case "inspect":
		return result{"schedule": s.full()}, nil
	case "logs":
		return result{"runs": s.Runs}, nil
	case "delete":
		return result{"scheduleId": id}, a.saveSchedule(s, true)
	case "pause", "resume":
		if m["status"] == "completed" {
			return nil, errors.New("Schedule is already completed")
		}
		if op == "pause" && m["status"] == "active" {
			m["status"], m["pausedAt"], m["nextRunAt"] = "paused", slot(now), nil
		}
		if op == "resume" && m["status"] == "paused" {
			if !s.allowed(caller) {
				return nil, denied
			}
			next, e := s.next(now)
			if e != nil {
				return nil, e
			}
			m["status"], m["pausedAt"], m["nextRunAt"] = "active", nil, next
		}
	case "create", "update":
		if !s.allowed(caller) {
			return nil, denied
		}
		if e := a.editSchedule(s, r, now); e != nil {
			return nil, e
		}
	default:
		return nil, errors.New("Unknown schedule operation")
	}
	m["updatedAt"] = slot(now)
	if e := a.saveSchedule(s, false); e != nil {
		return nil, e
	}
	if op == "update" {
		m = s.full()
	}
	return result{"schedule": m}, nil
}
func (a *access) editSchedule(s scheduleRecord, r result, now time.Time) error {
	m := s.Summary
	if v, ok := r["prompt"]; ok {
		m["prompt"] = strings.TrimSpace(str(v))
	}
	if str(m["prompt"]) == "" {
		return errors.New("Schedule prompt is required")
	}
	if v, ok := r["name"]; ok {
		m["name"] = nullable(strings.TrimSpace(str(v)))
	}
	if v, ok := r["expiresAt"]; ok {
		if _, e := time.Parse(time.RFC3339, str(v)); v != nil && e != nil {
			return errors.New("Invalid expiration")
		}
		m["expiresAt"] = v
	}
	if v, ok := r["maxRuns"]; ok {
		if n, _ := v.(float64); v != nil && (n < 1 || n != float64(int(n))) {
			return errors.New("maxRuns must be a positive integer")
		}
		m["maxRuns"] = v
	}
	if v, ok := r["cadence"]; ok {
		cadence := object(v)
		if cadence["type"] != "cron" {
			return errors.New("New schedules require a five-field cron expression")
		}
		if zone, present := cadence["timezone"]; present && str(zone) == "" {
			return errors.New("Invalid cron time zone")
		}
		if cadence["type"] == "cron" && cadence["timezone"] == nil {
			if old := object(m["cadence"])["timezone"]; old != nil {
				cadence["timezone"] = old
			}
		}
		m["cadence"] = cadence
		next, e := s.next(now)
		if e != nil {
			return e
		}
		if m["status"] == "active" {
			m["nextRunAt"] = next
		}
		if r["type"] == "schedule/create" && r["runOnCreate"] == true {
			m["nextRunAt"] = slot(now)
		}
	}
	if m["cadence"] == nil {
		return errors.New("Schedule cadence required")
	}
	switch s.target()["type"] {
	case "agent":
		if len(s.target()) != 2 || r["newAgentConfig"] != nil || !agentUUID.MatchString(s.agent()) {
			return errors.New("Invalid heartbeat target or options")
		}
		ag, e := a.loadAgent(s.agent())
		if e != nil || ag["archivedAt"] != nil || !a.activeWorkspace(ag) {
			return errors.New("Agent unavailable")
		}
	case "new-agent":
		cfg := s.config()
		if cfg == nil || len(s.target()) != 2 {
			return errors.New("Invalid schedule target")
		}
		for k, v := range object(r["newAgentConfig"]) {
			switch k {
			case "provider", "cwd", "isolation", "archiveOnFinish", "modeId", "model", "thinkingOptionId":
				if v == nil && (k == "modeId" || k == "model" || k == "thinkingOptionId") {
					delete(cfg, k)
				} else {
					cfg[k] = v
				}
			default:
				return errors.New("Invalid schedule option")
			}
		}
		if _, ok := cfg["archiveOnFinish"].(bool); !ok && cfg["archiveOnFinish"] != nil {
			return errors.New("Invalid archive policy")
		}
		if iso := cfg["isolation"]; iso != nil && iso != "local" && iso != "worktree" {
			return errors.New("Invalid isolation")
		}
		cwd := str(cfg["cwd"])
		if strings.HasPrefix(filepath.ToSlash(cwd), "//") || !filepath.IsAbs(cwd) || !isDir(cwd) || str(cfg["provider"]) == "" {
			return errors.New("Local directory and provider required")
		}
		resolved, e := filepath.EvalSymlinks(cwd)
		if e != nil {
			return e
		}
		cfg["cwd"] = resolved
		if _, e = s.input(); e != nil {
			return e
		}
	default:
		return errors.New("Invalid schedule target")
	}
	return nil
}
func (s scheduleRecord) input() (*agentInput, error) {
	in := &agentInput{AgentID: newAgentID(), InitialPrompt: str(s.Summary["prompt"])}
	raw, _ := json.Marshal(s.config())
	if e := json.Unmarshal(raw, &in.Config); e != nil {
		return nil, e
	}
	return in, in.validate()
}
