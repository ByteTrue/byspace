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
	if explicitCredential(object(a.sessions.instances[id])) {
		return errors.New("This provider uses a credential configured on the host desktop")
	}
	if a.codexInstance(id) {
		return a.loginCodex(ctx, id, out, stderr)
	}
	tool, cfg, ok := a.resolveTool(id)
	argv := providerLogin[tool.id]
	if !ok || cfg["enabled"] == false || cfg["command"] != nil || len(object(cfg["env"])) != 0 || len(argv) == 0 || !supportedToolSettings(tool.id, cfg) {
		return errors.New("No supported interactive login for this provider")
	}
	dir := profileHome(home, id, cfg)
	if e = prepareProviderHome(tool.id, cfg, dir); e != nil {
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
		err := prepareProviderHome(tool.id, cfg, dir)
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

// Only provider configuration selectors belong here. The interactive terminal
// can launch any installed CLI, while each agent gets just its own selectors.
var providerLocations = map[string][]string{
	"codex":        {"CODEX_HOME"},
	"pi":           {"PI_CODING_AGENT_DIR", "PI_CODING_AGENT_SESSION_DIR"},
	"omp":          {"PI_CODING_AGENT_DIR", "PI_CODING_AGENT_SESSION_DIR", "OMP_PROFILE", "PI_PROFILE", "PI_CONFIG_DIR"},
	"claude":       {"CLAUDE_CONFIG_DIR", "CLAUDE_SECURESTORAGE_CONFIG_DIR"},
	"opencode":     {"OPENCODE_CONFIG_DIR", "OPENCODE_CONFIG", "OPENCODE_DISABLE_PROJECT_CONFIG", "OPENCODE_DISABLE_DEFAULT_PLUGINS"},
	"copilot":      {"COPILOT_HOME"},
	"goose":        {"GOOSE_PATH_ROOT"},
	"hermes":       {"HERMES_HOME"},
	"mistral-vibe": {"VIBE_HOME"},
}

var xdgLocations = []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR"}

func hostToolEnv(id string) []string {
	return baseToolEnv(providerLocations[id]...)
}

// An explicit account replaces only the provider's own directory selectors.
// Keep the OS profile intact without forwarding ambient account overrides.
func baseToolEnv(selectors ...string) []string {
	keys := []string{"PATH", "SYSTEMROOT", "WINDIR", "TEMP", "TMP", "TMPDIR", "HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA"}
	keys = append(keys, xdgLocations...)
	return locationEnv(append(keys, selectors...))
}

func locationEnv(keys []string) []string {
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
			if value != "cli_login" && (hasProviderOverride(cfg) || value != "api_key" && !(id == "claude" && value == "oauth_token")) {
				return false
			}
		case "baseUrl":
			if !validEndpoint(value) {
				return false
			}
		case "shareStaticConfig":
			if _, ok := value.(bool); !ok {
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

// Account selection is independent of the approved launch prefix.
func isolatedTool(cfg result) bool {
	return object(cfg["instanceSettings"])["configDir"] != nil
}

func configuredToolEnv(id string, cfg result, home string) []string {
	env := profileToolEnv(id, cfg, home)
	if endpoint := profileEndpoint(cfg); id == "claude" && endpoint != "" {
		env = append(env, "ANTHROPIC_BASE_URL="+endpoint)
	}
	return env
}

func profileToolEnv(id string, cfg result, home string) []string {
	if path := customDirectory(cfg); id == "claude" && path != "" {
		return append(baseToolEnv(), "CLAUDE_CONFIG_DIR="+path, "CLAUDE_SECURESTORAGE_CONFIG_DIR="+path, "DISABLE_AUTOUPDATER=1")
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
	env := baseToolEnv()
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
