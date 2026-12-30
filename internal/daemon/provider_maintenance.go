package daemon

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/ByteTrue/byspace/internal/config"
	"github.com/ByteTrue/byspace/internal/local"
)

// Only fixed interactive entry points, never the command from a settings
// patch. Account selection, browser handoff and login stay inside the CLI.
var providerLogin = map[string][]string{
	"claude": {"claude", "auth", "login"}, "opencode": {"opencode", "auth", "login"},
	"copilot": {"copilot"}, "antigravity": {"agy"}, "mistral-vibe": {"vibe", "--setup"}, "muse": {"muse", "login"}, "fx": {"fx", "login"}, "hoplite": {"hoplite", "login"},
}

func LoginProvider(ctx context.Context, home, id string, out, stderr io.Writer) error {
	if id == "codex" {
		return LoginCodex(ctx, home, out, stderr)
	}
	d, e := config.Read(home)
	if e != nil {
		return e
	}
	providers, _ := d.Get("agents.providers")
	a := access{}
	a.sessions.instances = object(providers)
	tool, cfg, ok := a.resolveTool(id)
	argv := providerLogin[tool.id]
	if !ok || cfg["enabled"] == false || cfg["command"] != nil || len(object(cfg["env"])) != 0 || len(argv) == 0 {
		return errors.New("No supported interactive login for this provider")
	}
	dir := toolHome(home, id)
	if e = prepareToolHome(dir); e != nil {
		return e
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = dir, providerEnv(tool.id, dir)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, out, stderr
	return cmd.Run()
}
func toolHome(home, id string) string {
	if registeredProvider(id) {
		return filepath.Join(home, id)
	}
	return filepath.Join(home, "providers", id)
}
func prepareToolHome(dir string) error {
	if err := local.Prepare(filepath.Dir(dir)); err != nil {
		return err
	}
	return local.Prepare(dir)
}
func toolEnv(dir string) []string {
	env := []string{"HOME=" + dir, "USERPROFILE=" + dir, "XDG_CONFIG_HOME=" + filepath.Join(dir, ".config"), "APPDATA=" + dir, "LOCALAPPDATA=" + dir, "AGY_CLI_DISABLE_AUTO_UPDATE=true"}
	for _, key := range []string{"PATH", "SYSTEMROOT", "TEMP", "TMP", "TMPDIR"} {
		if v := os.Getenv(key); v != "" {
			env = append(env, key+"="+v)
		}
	}
	return env
}

var providerUpdates = map[string][]string{
	"copilot": {"update"}, "antigravity": {"update"}, "claude": {"update"}, "opencode": {"upgrade"}, "pi": {"update", "--self"}, "omp": {"update"},
}

func (a *access) canUpdateTool(p *peer, id string) bool {
	t, cfg, ok := a.resolveTool(id)
	if id == "opencode" {
		if url, e := a.externalOpenCode(); url != "" || e != nil {
			return false
		}
	}
	return ok && id == t.id && providerUpdates[id] != nil && cfg["command"] == nil && len(object(cfg["env"])) == 0 && cfg["enabled"] != false && a.caller(p).can("daemon.manage") && p.account == a.data.Accounts[0].ID
}
func (a *access) updateTool(p *peer, id string, out result) {
	out["update"], out["error"] = nil, nil
	if !a.canUpdateTool(p, id) {
		out["error"] = "Update not available"
		return
	}
	tool, cfg, _ := a.resolveTool(id)
	path, e := a.toolPath(id, tool, cfg)
	if e != nil {
		out["error"] = e.Error()
		return
	}
	if a.sessions.updates == nil {
		a.sessions.updates = map[string]result{}
	}
	if old := a.sessions.updates[id]; object(old["operation"])["status"] == "running" {
		out["update"] = old
		return
	}
	started, opID := nowISO(), newAgentID()
	publish := func(status, message string) result {
		op := result{"id": opID, "startedAt": started, "status": status}
		if status != "running" {
			op["finishedAt"], op["message"] = nowISO(), message
		}
		update := result{"operation": op, "output": []result{}}
		a.sessions.updates[id] = update
		for peer := range a.peers {
			if !a.caller(peer).can("daemon.read") {
				continue
			}
			for key, topic := range peer.subscriptions {
				if topic == "provider-update/"+id {
					peer.emit("provider.installation.update.progress", result{"provider": id, "subscriptionId": key, "operation": op, "output": update["output"]})
				}
			}
		}
		return update
	}
	// Acknowledge the operation before progress is sent to existing subscribers.
	initial := result{"operation": result{"id": opID, "startedAt": started, "status": "running"}, "output": []result{}}
	a.sessions.updates[id], out["update"] = initial, initial
	dir := toolHome(a.home, id)
	a.sessions.group.Add(1)
	go func() {
		defer a.sessions.group.Done()
		ctx, cancel := context.WithTimeout(a.sessions.ctx, 2*time.Minute)
		defer cancel()
		a.mu.Lock()
		if !a.peers[p] || !a.canUpdateTool(p, id) {
			publish("failed", "Update authorization revoked")
			a.mu.Unlock()
			return
		}
		publish("running", "")
		a.mu.Unlock()
		err := prepareToolHome(dir)
		if err == nil {
			cmd := exec.CommandContext(ctx, path, providerUpdates[id]...)
			cmd.Dir, cmd.Env = dir, providerEnv(tool.id, dir)
			err = cmd.Run()
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if err != nil {
			publish("failed", "CLI update failed: "+err.Error())
		} else {
			publish("succeeded", "Updated for new agents")
		}
	}()
}

func providerEnv(id, home string) []string {
	env := toolEnv(home)
	switch id {
	case "claude":
		dir := filepath.Join(home, ".claude")
		env = append(env, "CLAUDE_CONFIG_DIR="+dir, "CLAUDE_SECURESTORAGE_CONFIG_DIR="+dir, "DISABLE_AUTOUPDATER=1")
	case "pi", "omp":
		dir := filepath.Join(home, "."+id, "agent")
		env = append(env, "PI_CODING_AGENT_DIR="+dir, "PI_CODING_AGENT_SESSION_DIR="+filepath.Join(dir, "sessions"))
	}
	return env
}
