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
	d, e := config.Read(home)
	if e != nil {
		return e
	}
	providers, _ := d.Get("agents.providers")
	a := access{home: home}
	a.sessions.instances = object(providers)
	if a.codexInstance(id) {
		return a.loginCodex(ctx, id, out, stderr)
	}
	tool, cfg, ok := a.resolveTool(id)
	argv := providerLogin[tool.id]
	if !ok || cfg["enabled"] == false || cfg["command"] != nil || len(object(cfg["env"])) != 0 || len(argv) == 0 || !supportedToolSettings(tool.id, cfg) {
		return errors.New("No supported interactive login for this provider")
	}
	dir := profileHome(home, id, cfg)
	if e = prepareToolHome(dir); e != nil {
		return e
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = dir, configuredToolEnv(tool.id, cfg, dir)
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
			cmd.Dir, cmd.Env = dir, configuredToolEnv(tool.id, cfg, dir)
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

// Keep the installed CLI's settings locations without forwarding arbitrary
// daemon variables, credentials, or startup hooks to child processes.
func hostToolEnv(id string) []string {
	keys := []string{"PATH", "SYSTEMROOT", "WINDIR", "TEMP", "TMP", "TMPDIR", "HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR"}
	switch id {
	case "codex":
		keys = append(keys, "CODEX_HOME")
	case "pi", "omp":
		keys = append(keys, "PI_CODING_AGENT_DIR", "PI_CODING_AGENT_SESSION_DIR")
		if id == "omp" {
			keys = append(keys, "OMP_PROFILE", "PI_PROFILE", "PI_CONFIG_DIR")
		}
	case "claude":
		keys = append(keys, "CLAUDE_CONFIG_DIR", "CLAUDE_SECURESTORAGE_CONFIG_DIR")
	case "opencode":
		keys = append(keys, "OPENCODE_CONFIG_DIR", "OPENCODE_CONFIG")
	case "copilot":
		keys = append(keys, "COPILOT_HOME")
	case "goose":
		keys = append(keys, "GOOSE_PATH_ROOT")
	case "hermes":
		keys = append(keys, "HERMES_HOME")
	case "mistral-vibe":
		keys = append(keys, "VIBE_HOME")
	}
	env := []string{}
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func supportedToolSettings(id string, cfg result) bool {
	settings := object(cfg["instanceSettings"])
	if settings == nil {
		return cfg["instanceSettings"] == nil
	}
	// Never fall back to the host login when another credential source,
	// endpoint or directory has been requested.
	for key, value := range settings {
		if id != "claude" && id != "codex" {
			return false
		}
		switch key {
		case "credentialSource":
			if value != "cli_login" {
				return false
			}
		case "baseUrl":
			if value != "" {
				return false
			}
		case "shareStaticConfig":
			if value != false {
				return false
			}
		case "configDir", "codexHome":
			dir := object(value)
			if id != "codex" && (cfg["command"] != nil || len(object(cfg["env"])) > 0) || (key == "configDir") != (id == "claude") {
				return false
			}
			if dir["mode"] != "managed" && (dir["mode"] != "custom" || !validProfilePath(str(dir["path"]))) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// A display name or model override does not select a separate CLI account.
// Custom executables and environment overrides stay in their private home.
func isolatedTool(cfg result) bool {
	return cfg["command"] != nil || len(object(cfg["env"])) != 0 || object(cfg["instanceSettings"])["configDir"] != nil
}

func configuredToolEnv(id string, cfg result, home string) []string {
	if path := customDirectory(cfg); id == "claude" && path != "" {
		return append(toolEnv(home), "CLAUDE_CONFIG_DIR="+path, "CLAUDE_SECURESTORAGE_CONFIG_DIR="+path, "DISABLE_AUTOUPDATER=1")
	}
	return providerEnv(id, isolatedTool(cfg), home)
}

func providerEnv(id string, isolated bool, home string) []string {
	if !isolated {
		env := hostToolEnv(id)
		switch id {
		case "claude":
			env = append(env, "DISABLE_AUTOUPDATER=1")
		case "antigravity":
			env = append(env, "AGY_CLI_DISABLE_AUTO_UPDATE=true")
		}
		return env
	}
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
