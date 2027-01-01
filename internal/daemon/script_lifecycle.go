package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func lifecycleCommands(cfg scriptConfig, phase string) []string {
	tree := object(cfg.raw["worktree"])
	raw := tree[phase]
	if s, ok := raw.(string); ok {
		raw = []any{s}
	}
	list, _ := raw.([]any)
	var commands []string
	for _, v := range list {
		if strings.TrimSpace(str(v)) != "" {
			commands = append(commands, str(v))
		}
	}
	return commands
}

func (a *access) lifecycleSnapshot(id, phase string) result {
	var b []byte
	var out result
	if a.db.QueryRow("SELECT state FROM workspace_lifecycle WHERE workspace=? AND phase=?", id, phase).Scan(&b) == nil {
		json.Unmarshal(b, &out)
	}
	return out
}
func (a *access) saveLifecycle(id, phase string, s result) error {
	b, e := json.Marshal(s)
	if e != nil {
		return e
	}
	if _, e = a.db.Exec("INSERT INTO workspace_lifecycle VALUES(?,?,?) ON CONFLICT(workspace,phase) DO UPDATE SET state=excluded.state", id, phase, string(b)); e != nil {
		return e
	}
	if phase == "setup" {
		if s["status"] == "failed" || s["status"] == "completed" {
			a.publishSetupStatus(id, str(s["status"]))
		}
		for p := range a.peers {
			if !a.caller(p).can("workspace.read") {
				continue
			}
			for sub, topic := range p.subscriptions {
				if topic == "setup/"+id {
					var msg result
					json.Unmarshal(b, &msg)
					msg["subscriptionId"], msg["workspaceId"] = sub, id
					p.emit("workspace_setup_progress", msg)
				}
			}
		}
	}
	return nil
}
func (a *access) setupFrame(p *peer, r scriptRequest) {
	out := result{"requestId": r.RequestID, "workspaceId": r.WorkspaceID}
	_, path, e := a.terminalDirectory(r.WorkspaceID, "")
	if r.Type == "workspace.setup.run.request" {
		out["started"], out["error"] = false, nil
		if e == nil {
			state := a.lifecycleSnapshot(r.WorkspaceID, "setup")
			if state["status"] == "blocked" {
				out["started"], e = a.beginSetup(p, r.WorkspaceID, path)
				if e == nil && out["started"] == false && a.lifecycleSnapshot(r.WorkspaceID, "setup")["status"] == "blocked" {
					e = errors.New("Local approval required for this worktree revision")
				}
			}
		}
		if e != nil {
			out["error"] = e.Error()
		}
	} else {
		if r.Type == "workspace.setup.subscribe.request" && e == nil {
			p.subscribe(out, "setup/"+r.WorkspaceID)
		}
		out["snapshot"] = nil
		if e == nil {
			out["snapshot"] = a.lifecycleSnapshot(r.WorkspaceID, "setup")
		}
	}
	p.emit(strings.TrimSuffix(r.Type, "request")+"response", out)
}

// A local checkout grants its own matching managed tree only. Re-check both
// checkouts before every command, including the later archive operation.
type lifecycle struct {
	id, path, source, branch, phase string
	cfg                             scriptConfig
	port                            int
	peer                            *peer
}

func (a *access) lifecycleAllowed(l lifecycle) bool {
	p := l.peer
	if p == nil || p.account != "owner" || a.data.account(p.account) == nil {
		return false
	}
	// The private CLI closes its socket as soon as creation is acknowledged.
	// Its approved setup belongs to the workspace, including terminal startup.
	// Remote peers and teardown still require a live connection.
	if !a.peers[p] && !(p.private && p.clientType == "cli" && (l.phase == "setup" || l.phase == "terminals")) {
		return false
	}
	caller := a.caller(p)
	if !caller.active() || !caller.can("workspace.write") || !caller.can("workspace.read") || !caller.can("workspace.manage") {
		return false
	}
	if !hasTreeStamp(a.db, l.path) {
		return false
	}
	src, e := readScripts(l.source)
	if e != nil || src.digest != l.cfg.digest || !a.approved(l.source, "@"+l.phase, src) {
		return false
	}
	target, e := readScripts(l.path)
	if e != nil || target.digest != src.digest {
		return false
	}
	head, e := localGit(l.path, "", "rev-parse", "--verify", "HEAD")
	if e != nil {
		return false
	}
	base, e := localGit(l.source, "", "rev-parse", "--verify", "HEAD")
	return e == nil && head == base
}
func (a *access) lifecycleFor(p *peer, id, path, phase string) (l lifecycle, e error) {
	l = lifecycle{id: id, path: path, phase: phase, peer: p}
	if e = a.db.QueryRow("SELECT source,branch FROM managed_trees WHERE path=?", path).Scan(&l.source, &l.branch); e != nil {
		return l, e
	}
	l.cfg, e = readScripts(path)
	return l, e
}
func (a *access) beginSetup(p *peer, id, path string) (bool, error) {
	l, e := a.lifecycleFor(p, id, path, "setup")
	if e != nil {
		return false, e
	}
	check := l
	if len(lifecycleCommands(l.cfg, "setup")) == 0 {
		if len(terminalSpecs(l.cfg)) == 0 {
			return false, nil
		}
		check.phase = "terminals"
	}
	if !a.lifecycleAllowed(check) {
		e = a.saveLifecycle(id, "setup", l.snapshot("blocked", "Local approval required for this worktree revision"))
		return false, e
	}
	l.port, e = freePort(0, 0, nil)
	if e != nil {
		return false, e
	}
	if e = a.saveLifecycle(id, "setup", l.snapshot("running", "")); e != nil {
		return false, e
	}
	ctx, cancel := context.WithCancel(a.sessions.ctx)
	if a.setupCancel == nil {
		a.setupCancel = map[string]context.CancelFunc{}
	}
	a.setupCancel[id] = cancel
	a.sessions.group.Add(1)
	go func() {
		defer a.sessions.group.Done()
		a.mu.Lock()
		defer a.mu.Unlock()
		defer cancel()
		defer delete(a.setupCancel, id)
		a.runLifecycle(ctx, l)
	}()
	return true, nil
}
func (l lifecycle) snapshot(status, msg string) result {
	return result{"status": status, "error": nullable(msg), "detail": result{"type": "worktree_setup", "worktreePath": l.path, "branchName": l.branch, "log": "", "commands": []result{}, "port": l.port}}
}

type commandLog struct {
	strings.Builder
	truncated bool
}

func (w *commandLog) Write(b []byte) (int, error) {
	n := min(len(b), max(0, (128<<10)-w.Len()))
	w.Builder.Write(b[:n])
	if n < len(b) {
		w.truncated = true
	}
	return len(b), nil
}
func (l lifecycle) command(ctx context.Context, line string) (string, int, bool) {
	shell, args := shellCommand(line)
	cmd := exec.CommandContext(ctx, shell, args...)
	cmd.Dir = l.path
	cmd.Env = []string{"BYSPACE_WORKSPACE_ID=" + l.id, "BYSPACE_SOURCE_CHECKOUT_PATH=" + l.source, "BYSPACE_ROOT_PATH=" + l.source, "BYSPACE_WORKTREE_PATH=" + l.path, "BYSPACE_BRANCH_NAME=" + l.branch}
	if l.port > 0 {
		cmd.Env = append(cmd.Env, "BYSPACE_WORKTREE_PORT="+strconv.Itoa(l.port))
	}
	for _, k := range []string{"PATH", "TMP", "TMPDIR", "TEMP", "SYSTEMROOT", "LANG", "HOME", "USERPROFILE"} {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	prepareCommand(cmd)
	cmd.WaitDelay = 500 * time.Millisecond
	var log commandLog
	cmd.Stdout, cmd.Stderr = &log, &log
	err := cmd.Run()
	code := -1
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	if err != nil && log.Len() == 0 {
		log.WriteString(err.Error())
	}
	return log.String(), code, log.truncated
}
func (a *access) runLifecycle(ctx context.Context, l lifecycle) error {
	s := l.snapshot("running", "")
	detail := object(s["detail"])
	fail := func(msg string) error {
		s["status"], s["error"] = "failed", msg
		a.saveLifecycle(l.id, l.phase, s)
		return errors.New(msg)
	}
	for i, line := range lifecycleCommands(l.cfg, l.phase) {
		if ctx.Err() != nil || !a.lifecycleAllowed(l) {
			return fail("Worktree " + l.phase + " cancelled or no longer approved")
		}
		record := result{"index": i + 1, "command": line, "cwd": l.path, "status": "running", "exitCode": nil, "log": ""}
		detail["commands"] = append(detail["commands"].([]result), record)
		if e := a.saveLifecycle(l.id, l.phase, s); e != nil {
			return e
		}
		start := time.Now()
		a.mu.Unlock()
		output, code, truncated := l.command(ctx, line)
		a.mu.Lock()
		record["log"], record["durationMs"], record["exitCode"] = output, time.Since(start).Milliseconds(), code
		detail["log"] = str(detail["log"]) + "$ " + line + "\n" + output + "\n"
		if truncated {
			detail["truncated"] = true
		}
		if code != 0 || ctx.Err() != nil {
			record["status"] = "failed"
			return fail(fmt.Sprintf("Worktree %s command %d failed (exit %d)", l.phase, i+1, code))
		}
		record["status"] = "completed"
	}
	if l.phase == "setup" {
		l2 := l
		l2.phase = "terminals"
		for _, spec := range terminalSpecs(l.cfg) {
			if ctx.Err() != nil || !a.lifecycleAllowed(l2) {
				break
			}
			command, args := shellCommand(str(spec["command"]))
			_, e := a.createTerminal(terminalRequest{WorkspaceID: l.id, Cwd: l.path, Name: str(spec["name"]), Command: command, Args: args})
			if e != nil {
				return fail("Worktree terminal failed to start")
			}
			a.terminalsChanged()
		}
	}
	s["status"] = "completed"
	return a.saveLifecycle(l.id, l.phase, s)
}
func (a *access) teardown(p *peer, id, path string) error {
	if a.setupCancel[id] != nil {
		return errors.New("Setup cancellation in progress")
	}
	l, e := a.lifecycleFor(p, id, path, "teardown")
	if e != nil {
		return e
	}
	if len(lifecycleCommands(l.cfg, "teardown")) == 0 {
		return nil
	}
	if state := a.lifecycleSnapshot(id, "teardown"); state != nil {
		if state["status"] == "completed" {
			return nil
		}
		return errors.New("Previous cleanup incomplete")
	}
	if !a.lifecycleAllowed(l) {
		return errors.New("Worktree teardown is not approved")
	}
	if n, ok := object(a.lifecycleSnapshot(id, "setup")["detail"])["port"].(float64); ok {
		l.port = int(n)
	}
	timeout := 60 * time.Second
	if n, ok := object(l.cfg.raw["worktree"])["teardownTimeoutMs"].(float64); ok && n > 0 && n <= 2147483647 && float64(int(n)) == n {
		timeout = time.Duration(n) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(a.sessions.ctx, timeout)
	defer cancel()
	if e = a.runLifecycle(ctx, l); e != nil {
		return e
	}
	if !a.lifecycleAllowed(l) {
		return errors.New("Worktree changed during teardown")
	}
	return nil
}

func (a *access) publishSetupStatus(id, status string) {
	tx, e := a.db.Begin()
	if e != nil {
		return
	}
	defer tx.Rollback()
	d := directoryTx{Tx: tx, a: a}
	if tx.QueryRow("SELECT generation,head FROM directory_state").Scan(&d.generation, &d.head) != nil {
		return
	}
	w, e := d.loadWorkspace(id)
	if e != nil {
		return
	}
	w["setupStatus"] = status
	if d.storeWorkspace(w, nil) == nil && tx.Commit() == nil {
		a.publishWorkspaces(d.changes)
	}
}

func terminalSpecs(cfg scriptConfig) []result {
	entries, _ := object(cfg.raw["worktree"])["terminals"].([]any)
	var specs []result
	for _, entry := range entries {
		spec := object(entry)
		if strings.TrimSpace(str(spec["command"])) != "" {
			specs = append(specs, spec)
		}
	}
	return specs
}
func (a *access) workspaceEnv(id, path string) []string {
	env := []string{"BYSPACE_WORKSPACE_ID=" + id, "BYSPACE_WORKTREE_PATH=" + path}
	var source, branch string
	if a.db.QueryRow("SELECT source,branch FROM managed_trees WHERE path=?", path).Scan(&source, &branch) == nil {
		env = append(env, "BYSPACE_SOURCE_CHECKOUT_PATH="+source, "BYSPACE_ROOT_PATH="+source, "BYSPACE_BRANCH_NAME="+branch)
		if port, ok := object(a.lifecycleSnapshot(id, "setup")["detail"])["port"].(float64); ok && port > 0 {
			env = append(env, "BYSPACE_WORKTREE_PORT="+strconv.Itoa(int(port)))
		}
	}
	return env
}
