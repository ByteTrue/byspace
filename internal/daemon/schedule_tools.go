package daemon

import (
	"errors"
	"strings"
	"time"
)

var scheduleOps = map[string]string{
	"create_schedule": "create", "create_heartbeat": "create", "delete_heartbeat": "delete",
	"list_schedules": "list", "inspect_schedule": "inspect", "pause_schedule": "pause", "resume_schedule": "resume",
	"delete_schedule": "delete", "update_schedule": "update", "schedule_logs": "logs", "run_schedule_once": "run-once",
}

func (s scheduleRecord) inToolScope(r *agentRun, heartbeat bool) bool {
	if s.Owner != r.owner.ID {
		return false
	}
	if heartbeat {
		return s.agent() == r.agent["id"]
	}
	return s.agent() == "" && s.config()["cwd"] == r.agent["cwd"] && s.config()["provider"] == r.agent["provider"]
}

// Called only after a human accepted the displayed arguments. Derive
// identity from the approving peer and scope from the requesting thread.
func (r *agentRun) scheduleTool(p *peer, m codexMessage, name string, args result) bool {
	a := r.a
	op := scheduleOps[name]
	heartbeat := strings.HasSuffix(name, "heartbeat")
	fail := func(reason string) bool { return r.toolReply(m, nil, reason) }
	caller := a.caller(p)
	if !caller.can("automation.manage") || !heartbeat && !caller.can("workspace.manage") {
		return fail("Schedule permission required")
	}
	id := str(args["id"])
	list, e := a.schedules(id)
	if e != nil {
		return fail("Schedules unavailable")
	}
	if op == "list" {
		items := []result{}
		for _, s := range list {
			if s.inToolScope(r, false) {
				items = append(items, s.Summary)
			}
		}
		return r.toolReply(m, result{"schedules": items}, "")
	}
	if op != "create" && (id == "" || len(list) != 1 || !list[0].inToolScope(r, heartbeat)) {
		return fail("Target outside session scope")
	}
	if op == "run-once" {
		e = a.dispatchSchedule(list[0], time.Now(), func(s scheduleRecord, e error) {
			if r.disposed {
				return
			}
			if e != nil || !r.permitsTool(name) {
				fail("Run unavailable")
				return
			}
			r.toolReply(m, s.full(), "")
		})
		if e != nil {
			return fail(e.Error())
		}
		return true
	}
	req := result{"type": "schedule/" + op, "scheduleId": id}
	if op == "create" || op == "update" {
		if e = r.scheduleArgs(req, args, heartbeat); e != nil {
			return fail(e.Error())
		}
	}
	out, e := a.scheduleRPC(p, req, str(r.agent["id"]))
	if e != nil {
		return fail(e.Error())
	}
	if op == "delete" {
		return r.toolReply(m, result{"success": true}, "")
	}
	if out["schedule"] != nil {
		out = object(out["schedule"])
	}
	return r.toolReply(m, out, "")
}
func (r *agentRun) scheduleArgs(req, args result, hb bool) error {
	for _, k := range []string{"prompt", "name", "maxRuns"} {
		if v, ok := args[k]; ok {
			req[k] = v
		}
	}
	if cron := str(args["cron"]); cron != "" {
		c := result{"type": "cron", "expression": cron}
		if args["timezone"] != nil {
			c["timezone"] = args["timezone"]
		}
		req["cadence"] = c
	} else if args["timezone"] != nil {
		return errors.New("Timezone requires cron")
	}
	if ttl := str(args["expiresIn"]); ttl != "" {
		d, e := time.ParseDuration(ttl)
		if e != nil || d <= 0 || args["clearExpires"] == true {
			return errors.New("Invalid expiration")
		}
		req["expiresAt"] = slot(time.Now().Add(d))
	} else if args["clearExpires"] == true {
		req["expiresAt"] = nil
	}
	if hb {
		req["target"] = result{"type": "agent", "agentId": r.agent["id"]}
		return nil
	}
	cfg := result{}
	if cwd := str(args["cwd"]); cwd != "" && cwd != r.agent["cwd"] {
		return denied
	}
	if provider, model, ok := strings.Cut(str(args["provider"]), "/"); provider != "" && provider != r.agent["provider"] {
		return denied
	} else if ok {
		cfg["model"] = model
	}
	for _, k := range []string{"archiveOnFinish", "isolation", "model"} {
		if v, ok := args[k]; ok {
			cfg[k] = v
		}
	}
	if args["mode"] != nil {
		cfg["modeId"] = args["mode"]
	}
	if req["type"] == "schedule/create" {
		cfg["cwd"], cfg["provider"], cfg["modeId"] = r.agent["cwd"], r.agent["provider"], "read-only"
		req["target"] = result{"type": "new-agent", "config": cfg}
	} else if len(cfg) > 0 {
		req["newAgentConfig"] = cfg
	}
	return nil
}
