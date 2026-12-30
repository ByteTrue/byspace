package daemon

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"

	"github.com/ByteTrue/byspace/internal/config"
	"github.com/ByteTrue/byspace/internal/terminal"
)

// Only the private local CLI can approve an exact script revision. The
// repository cannot grant itself authority via byspace.json.
func scriptRevision(path, name string, cfg scriptConfig) (string, error) {
	head := ""
	if _, e := repository(path); e == nil {
		var err error
		head, err = localGit(path, "", "rev-parse", "--verify", "HEAD")
		if err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(path+"\x00"+head+"\x00"+name+"\x00"+cfg.digest))), nil
}
func ScriptGrant(home, path, name, action, revision string) (result, error) {
	cfg, e := readScripts(path)
	if e != nil {
		return nil, e
	}
	entry := cfg.scripts[name]
	if name == "@port" && action != "revoke" {
		if entry != nil {
			return nil, errors.New("reserved allocator name")
		}
		policy, e := portPolicy(home, cfg)
		if e != nil {
			return nil, e
		}
		helper, digest, e := allocator(path, str(policy["portScript"]))
		if e != nil {
			return nil, e
		}
		cfg.digest += digest
		entry = result{"allocator": policy["portScript"], "sha256": digest, "size": len(helper)}
	}
	if name == "@terminals" {
		if entry != nil {
			return nil, errors.New("reserved terminal name")
		}
		if terms := terminalSpecs(cfg); len(terms) > 0 {
			entry = result{"terminals": terms}
		}
	}
	if name == "@setup" || name == "@teardown" {
		if entry != nil {
			return nil, errors.New("reserved lifecycle name")
		}
		if lines := lifecycleCommands(cfg, name[1:]); len(lines) > 0 {
			entry = result{"commands": lines}
		}
	}
	if entry == nil && action != "revoke" {
		return nil, errors.New("script_not_found")
	}
	hash, e := scriptRevision(path, name, cfg)
	if e != nil {
		return nil, e
	}
	if action == "review" {
		return result{"revision": hash, "script": entry, "worktree": cfg.raw["worktree"], "cwd": path}, nil
	}
	if action == "approve" && revision != hash {
		return nil, errors.New("script_revision_changed")
	}
	e = config.Edit(home, func(d config.Document) error {
		grants, _ := d["scriptGrants"].(result)
		if grants == nil {
			grants = result{}
			d["scriptGrants"] = grants
		}
		group, _ := grants[path].(result)
		if group == nil {
			group = result{}
			grants[path] = group
		}
		if action == "revoke" {
			delete(group, name)
		} else if action == "approve" {
			group[name] = hash
		} else {
			return invalid
		}
		return nil
	})
	return result{"action": action, "name": name}, e
}
func (a *access) approved(path, name string, cfg scriptConfig) bool {
	doc, e := config.Read(a.home)
	if e != nil {
		return false
	}
	grants, _ := doc["scriptGrants"].(result)
	group, _ := grants[path].(result)
	hash, e := scriptRevision(path, name, cfg)
	return e == nil && hash != "" && hash == group[name]
}
func (a *access) scriptHandle(id, name string) *terminal.Handle {
	for _, h := range a.terminals {
		if h.Info.IsScript && h.Info.WorkspaceID == id && h.Info.Name == name {
			return h
		}
	}
	return nil
}
func (a *access) scriptRows(id string, cfg scriptConfig) []result {
	rows := cfg.rows()
	for _, h := range a.terminals {
		if h.Info.WorkspaceID == id && h.Info.IsScript && h.Info.ExitCode == nil && cfg.scripts[h.Info.Name] == nil {
			kind := "script"
			if h.Info.Port > 0 {
				kind = "service"
			}
			rows = append(rows, result{"scriptName": h.Info.Name, "type": kind, "hostname": h.Info.Name, "port": nil, "health": nil, "exitCode": nil})
		}
	}
	for _, r := range rows {
		h := a.scriptHandle(id, r["scriptName"].(string))
		if h == nil {
			continue
		}
		r["terminalId"] = h.Info.ID
		if h.Info.ExitCode == nil {
			r["lifecycle"] = "running"
			if h.Info.Port > 0 {
				r["port"] = h.Info.Port
				r["health"] = nullable(a.serviceHealth[h.Info.ID])
			}
		} else {
			r["exitCode"] = *h.Info.ExitCode
		}
	}
	return rows
}
func (a *access) scriptsChanged(id string) {
	_, path, e := a.terminalDirectory(id, "")
	if e != nil {
		return
	}
	cfg, e := readScripts(path)
	if e != nil {
		cfg = scriptConfig{}
	}
	rows := a.scriptRows(id, cfg)
	for p := range a.peers {
		if !a.caller(p).can("workspace.read") {
			continue
		}
		for sub, events := range p.events {
			if slices.Contains(events, "script_status_update") {
				views := slices.Clone(rows)
				for i, row := range views {
					views[i] = a.scriptFor(p, row)
				}
				p.emit("script_status_update", result{"workspaceId": id, "scripts": views, "subscriptionId": sub})
			}
		}
	}
}
func shellCommand(cmd string) (string, []string) {
	if runtime.GOOS == "windows" {
		return "cmd.exe", []string{"/d", "/s", "/c", cmd}
	}
	return "/bin/sh", []string{"-c", cmd}
}
func (a *access) runScript(id, path, name string, cfg scriptConfig) error {
	if name == "@terminals" || name == "@port" || name == "@setup" || name == "@teardown" {
		return invalid
	}
	s := cfg.scripts[name]
	if s == nil {
		return errors.New("script_not_found")
	}
	if !a.approved(path, name, cfg) {
		return errors.New("script_approval_required: review and approve this revision with byspace script review and byspace script approve")
	}
	old := a.scriptHandle(id, name)
	if old != nil && old.Info.ExitCode == nil {
		return errors.New("script_already_running")
	}
	command, args := shellCommand(s["command"].(string))
	info := terminal.Info{ID: rand.Text(), Name: name, WorkspaceID: id, Cwd: path, IsScript: true, CreatedAt: nowISO()}
	env := append(a.workspaceEnv(id, path), "BYSPACE_SCRIPTNAME="+name)
	if s["type"] == "service" {
		ports, extra, err := a.serviceEnv(id, path, name, cfg)
		if err != nil {
			return err
		}
		info.PeerPorts = ports
		info.Port = ports[name]
		env = append(env, extra...)
	}
	h, e := terminal.Start(a.home, terminal.Launch{Info: info, Env: env, Command: command, Args: args, Size: terminal.Size{Rows: 24, Cols: 100}})
	if e != nil {
		return e
	}
	if old != nil {
		delete(a.terminals, old.Info.ID)
		old.Forget()
	}
	if h.Info.Port > 0 && h.Info.ExitCode == nil {
		if a.scriptRevision == nil {
			a.scriptRevision = map[string]string{}
		}
		a.scriptRevision[h.Info.ID] = cfg.digest
	}
	a.track(h)
	a.terminalsChanged()
	a.scriptsChanged(id)
	return nil
}
func (a *access) scriptCommand(id, name, action string) (result, error) {
	_, path, e := a.terminalDirectory(id, "")
	if e != nil {
		return nil, e
	}
	cfg, e := readScripts(path)
	if e != nil && action != "stop" {
		return nil, e
	}
	switch action {
	case "ls":
		return result{"scripts": a.scriptRows(id, cfg)}, nil
	case "start":
		if e = a.runScript(id, path, name, cfg); e != nil {
			return nil, e
		}
	case "stop":
		h := a.scriptHandle(id, name)
		if h == nil || h.Info.ExitCode != nil {
			return nil, errors.New("script_not_running")
		}
		a.detachService(h.Info.ID)
		if e = h.Kill(); e != nil {
			return nil, e
		}
		if e = h.WaitForExit(); e != nil {
			return nil, e
		}
		done, e := h.Completed()
		if e != nil {
			return nil, e
		}
		a.terminals[h.Info.ID] = done
		if cfg.scripts[name] == nil {
			kind := "script"
			if h.Info.Port > 0 {
				kind = "service"
			}
			cfg.scripts = map[string]result{name: {"type": kind}}
		}
		a.scriptsChanged(id)
	default:
		return nil, invalid
	}
	for _, r := range a.scriptRows(id, cfg) {
		if r["scriptName"] == name {
			return r, nil
		}
	}
	return nil, errors.New("script_not_found")
}
func (a *access) localScript(r AccessRequest) (result, error) {
	if a.terminals == nil {
		return nil, errors.New("DAEMON_STOPPED: start the daemon first")
	}
	id := r.WorkspaceID
	if id == "" {
		var count int
		if a.db.QueryRow("SELECT count(*),coalesce(max(id),'') FROM workspaces WHERE cwd=? AND archived IS NULL", r.Cwd).Scan(&count, &id) != nil || count != 1 {
			return nil, errors.New("select exactly one workspace using --workspace")
		}
	}
	if r.ScriptAction == "status" {
		if r.ScriptName != "@setup" && r.ScriptName != "@teardown" {
			return nil, invalid
		}
		return result{"snapshot": a.lifecycleSnapshot(id, r.ScriptName[1:])}, nil
	}
	return a.scriptCommand(id, r.ScriptName, r.ScriptAction)
}
func (a *access) scriptReply(p *peer, r scriptRequest) {
	action := map[string]string{"workspace.script.list.request": "ls", "workspace.script.start.request": "start", "workspace.script.stop.request": "stop", "start_workspace_script_request": "start"}[r.Type]
	out := result{"requestId": r.RequestID, "workspaceId": r.WorkspaceID, "error": nil}
	if action != "ls" {
		out["scriptName"] = r.ScriptName
	}
	row, e := a.scriptCommand(r.WorkspaceID, r.ScriptName, action)
	if e != nil {
		out["error"] = e.Error()
	}
	if action == "ls" {
		if rows, ok := row["scripts"].([]result); ok {
			for i, v := range rows {
				rows[i] = a.scriptFor(p, v)
			}
			out["scripts"] = rows
		}
	} else if r.Type == "start_workspace_script_request" {
		out["terminalId"] = row["terminalId"]
	} else {
		out["script"] = row
	}
	p.emit(strings.TrimSuffix(r.Type, "request")+"response", out)
}
