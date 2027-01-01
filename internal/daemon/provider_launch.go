package daemon

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
)

type launchProvider func(context.Context, string, result) (*codexProcess, error)

func hasProviderOverride(cfg result) bool {
	return cfg["command"] != nil || len(object(cfg["env"])) > 0
}

// Resolve before dropping the session lock. Configuration changes cannot
// replace the tool or its environment midway through a turn.
func (a *access) providerLaunch(id string) (launchProvider, error) {
	if id == "codex" || object(a.sessions.instances[id])["extends"] == "codex" {
		spec, err := a.codexLaunch(id)
		if err != nil {
			return nil, err
		}
		if spec.path == "" {
			if _, err := exec.LookPath("codex"); err != nil {
				return nil, errors.New("Codex CLI not found. Install Codex and run byspace provider login codex.")
			}
		}
		return func(ctx context.Context, cwd string, _ result) (*codexProcess, error) {
			return startCodex(ctx, spec, cwd, true)
		}, nil
	}
	tool, cfg, ok := a.resolveTool(id)
	if !ok || cfg["enabled"] == false {
		return nil, errors.New("Unsupported or disabled provider")
	}
	path, err := a.toolPath(id, tool, cfg)
	if err != nil {
		return nil, err
	}
	if tool.id == "opencode" && strings.HasPrefix(path, "http://") {
		return func(ctx context.Context, cwd string, s result) (*codexProcess, error) {
			return openCodeClient(ctx, path, cwd, "", nil), nil
		}, nil
	}
	if tool.id == "opencode" {
		if cfg["command"] != nil || len(object(cfg["env"])) > 0 {
			return nil, errors.New("OpenCode requires a managed executable or approved local server")
		}
		home := toolHome(a.home, id)
		return func(ctx context.Context, cwd string, s result) (*codexProcess, error) {
			return a.sessions.openCode.acquire(ctx, a.sessions.ctx, path, home, cwd)
		}, nil
	}
	protocol := "ACP"
	if tool.id == "muse" {
		protocol = "MSP"
	}
	home := profileHome(a.home, id, cfg)
	return func(parent context.Context, cwd string, session result) (*codexProcess, error) {
		if e := prepareToolHome(home); e != nil {
			return nil, e
		}
		ctx, cancel := context.WithCancel(parent)
		root := home
		args := tool.argv[1:]
		wire := protocol
		if _, _, native := nativeModes(tool.id); native {
			wire = tool.id
			var e error
			root, e = configuredTranscriptRoot(tool.id, cfg, home)
			if e != nil {
				cancel()
				return nil, e
			}
			extra, e := nativeArgs(tool.id, root, session)
			if e != nil {
				cancel()
				return nil, e
			}
			args = append(args, extra...)
		}
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Dir = cwd
		cmd.Env = configuredToolEnv(tool.id, cfg, home)
		for key, value := range object(cfg["env"]) {
			cmd.Env = append(cmd.Env, key+"="+str(value))
		}
		c, e := startStdio(ctx, cancel, cmd, wire)
		if e == nil {
			c.adapter, c.home = tool.id, root
		}
		return c, e
	}, nil
}

// The local config file is the authority for nonstandard executables. Saving
// a provider through the network API never writes a grant or probes arbitrary
// paths. A change to any argument or environment value invalidates the grant.
func (a *access) toolPath(id string, tool providerTool, cfg result) (string, error) {
	if len(array(cfg["disallowedTools"])) != 0 || !supportedToolSettings(tool.id, cfg) {
		return "", errors.New("Unsupported tool restriction or instance settings")
	}
	if tool.id == "opencode" && id == tool.id && cfg["command"] == nil && len(object(cfg["env"])) == 0 {
		if endpoint, e := a.externalOpenCode(); e != nil || endpoint != "" {
			return endpoint, e
		}
	}
	command := tool.argv[0]
	if cfg["command"] != nil || len(object(cfg["env"])) > 0 {
		if a.relay.live == nil {
			return "", errors.New("Local provider approval unavailable")
		}
		v, _ := a.relay.live.Value("agents.approvedProviderCommands." + id)
		grant := object(v)
		command = str(grant["path"])
		if !filepath.IsAbs(command) || !reflect.DeepEqual(grant["command"], cfg["command"]) || !reflect.DeepEqual(combineProvider(object(grant["env"]), nil), combineProvider(object(cfg["env"]), nil)) {
			return "", errors.New("Local approval required for agents.approvedProviderCommands." + id)
		}
		for k := range object(cfg["env"]) {
			switch strings.ToUpper(k) {
			case "CLAUDE_CONFIG_DIR", "CLAUDE_SECURESTORAGE_CONFIG_DIR", "PI_CODING_AGENT_DIR", "PI_CODING_AGENT_SESSION_DIR", "HOME", "USERPROFILE", "XDG_CONFIG_HOME", "LOCALAPPDATA", "APPDATA", "PATH", "SYSTEMROOT", "TEMP", "TMP", "TMPDIR":
				return "", errors.New("Cannot override isolated environment")
			}
		}
	}
	path, e := exec.LookPath(command)
	if errors.Is(e, exec.ErrNotFound) {
		return "", missingProviderCLI(tool.label)
	}
	if e != nil || !filepath.IsAbs(path) {
		return "", errors.New(tool.label + " CLI not found")
	}
	return path, nil
}
