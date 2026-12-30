package daemon

import (
	"context"
	"errors"

	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
)

type launchProvider func(context.Context, string) (*codexProcess, error)

// Resolve before dropping the session lock. Configuration changes cannot
// replace the tool or its environment midway through a turn.
func (a *access) providerLaunch(id string) (launchProvider, error) {
	if a.codexInstance(id) {
		if _, err := exec.LookPath("codex"); err != nil {
			return nil, errors.New("Codex CLI not found. Install Codex and run byspace provider login codex.")
		}
		dir, err := a.codexDir(id)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, cwd string) (*codexProcess, error) { return startCodex(ctx, dir, cwd, false) }, nil
	}
	tool, cfg, ok := a.resolveTool(id)
	if !ok || cfg["enabled"] == false {
		return nil, errors.New("Unsupported or disabled provider")
	}
	path, err := a.toolPath(id, tool, cfg)
	if err != nil {
		return nil, err
	}
	protocol := "ACP"
	if tool.id == "muse" {
		protocol = "MSP"
	}
	home := toolHome(a.home, id)
	return func(parent context.Context, cwd string) (*codexProcess, error) {
		if e := prepareToolHome(home); e != nil {
			return nil, e
		}
		ctx, cancel := context.WithCancel(parent)
		cmd := exec.CommandContext(ctx, path, tool.argv[1:]...)
		cmd.Dir = cwd
		cmd.Env = toolEnv(home)
		for key, value := range object(cfg["env"]) {
			cmd.Env = append(cmd.Env, key+"="+str(value))
		}
		c, e := startStdio(ctx, cancel, cmd, protocol)
		if e == nil {
			c.adapter = tool.id
		}
		return c, e
	}, nil
}

// The local config file is the authority for nonstandard executables. Saving
// a provider through the network API never writes a grant or probes arbitrary
// paths. A change to any argument or environment value invalidates the grant.
func (a *access) toolPath(id string, tool providerTool, cfg result) (string, error) {
	if len(array(cfg["disallowedTools"])) != 0 || len(object(cfg["instanceSettings"])) != 0 {
		return "", errors.New("Unsupported tool restriction or instance settings")
	}
	command := tool.argv[0]
	if cfg["command"] != nil || len(object(cfg["env"])) > 0 {
		v, _ := a.relay.live.Value("agents.approvedProviderCommands." + id)
		grant := object(v)
		command = str(grant["path"])
		if !filepath.IsAbs(command) || !reflect.DeepEqual(grant["command"], cfg["command"]) || !reflect.DeepEqual(combineProvider(object(grant["env"]), nil), combineProvider(object(cfg["env"]), nil)) {
			return "", errors.New("Local approval required for agents.approvedProviderCommands." + id)
		}
		for k := range object(cfg["env"]) {
			switch strings.ToUpper(k) {
			case "HOME", "USERPROFILE", "XDG_CONFIG_HOME", "LOCALAPPDATA", "APPDATA", "PATH", "SYSTEMROOT", "TEMP", "TMP", "TMPDIR":
				return "", errors.New("Cannot override isolated environment")
			}
		}
	}
	path, e := exec.LookPath(command)
	if e != nil || !filepath.IsAbs(path) {
		return "", errors.New(tool.label + " CLI not found")
	}
	return path, nil
}
