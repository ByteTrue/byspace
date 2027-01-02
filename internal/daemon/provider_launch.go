package daemon

import (
	"context"
	"errors"
	"os"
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
	return a.providerLaunchWithOptions(id, nil)
}

func (a *access) providerLaunchWithOptions(id string, options result) (launchProvider, error) {
	instructions := str(options["developerInstructions"])
	tools, _ := options["dynamicTools"].([]result)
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
		prefix := tool.argv[1:]
		env := object(cfg["env"])
		home := toolHome(a.home, id)
		return func(ctx context.Context, cwd string, s result) (*codexProcess, error) {
			return a.sessions.openCode.acquire(ctx, a.sessions.ctx, path, home, cwd, prefix, env, tools)
		}, nil
	}
	protocol := "ACP"
	if tool.id == "muse" {
		protocol = "MSP"
	}
	home := profileHome(a.home, id, cfg)
	auth, err := a.profileAuth(id, tool.id, cfg)
	if err != nil {
		return nil, err
	}
	return func(parent context.Context, cwd string, session result) (*codexProcess, error) {
		if e := prepareProviderHome(tool.id, cfg, home); e != nil {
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
			if wire == "pi" && session != nil {
				var name string
				extra, name, e = piToolArgs(home, extra, tools)
				if e != nil {
					cancel()
					return nil, e
				}
				stop := cancel
				cancel = func() { stop(); os.Remove(name) }
			}
			args = append(args, extra...)
		}
		// CLI text arguments are observable by other processes and may also be
		// interpreted as a file name. Pass a private file with fixed contents.
		if instructions != "" && (wire == "claude" || wire == "pi" || wire == "omp") {
			file, err := os.CreateTemp(home, "byspace-instructions-*.txt")
			if err != nil {
				cancel()
				return nil, errors.New("Cannot prepare agent instructions")
			}
			name := file.Name()
			_, err = file.WriteString(instructions)
			if file.Close() != nil || err != nil {
				os.Remove(name)
				cancel()
				return nil, errors.New("Cannot write agent instructions")
			}
			flag := "--append-system-prompt"
			if wire == "claude" {
				flag += "-file"
			}
			args = append(args, flag, name)
			stop := cancel
			cancel = func() { stop(); os.Remove(name) }
		}
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Dir = cwd
		cmd.Env = append(configuredToolEnv(tool.id, cfg, home), auth...)
		for key, value := range object(cfg["env"]) {
			cmd.Env = append(cmd.Env, key+"="+str(value))
		}
		c, e := startStdio(ctx, cancel, cmd, wire)
		if e == nil {
			c.adapter, c.home = tool.id, root
			if wire == "claude" {
				for _, tool := range tools {
					c.claudeTools = append(c.claudeTools, result{"name": tool["name"], "description": tool["description"], "inputSchema": tool["inputSchema"]})
				}
			}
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
			return "", errors.New("Local approval required. On the host, run byspace provider review " + id + " before enabling this command.")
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
