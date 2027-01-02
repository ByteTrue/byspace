package daemon

import (
	"errors"
	"strings"
)

// Capture all launch inputs under the session lock. Only the local grant
// supplies a nonstandard executable. The client never chooses its path.
type codexSpec struct {
	path, dir string
	args, env []string
}

func (a *access) codexConfig(id string) result {
	cfg := object(a.sessions.instances[id])
	if id == "codex" {
		return cfg
	}
	parent := object(a.sessions.instances["codex"])
	return combineProvider(result{"command": parent["command"], "env": parent["env"]}, cfg)
}

func (a *access) codexSpecFor(id string) (codexSpec, error) {
	if !a.validCodexInstance(id) {
		return codexSpec{}, errors.New("Disabled or unsupported Codex configuration")
	}
	cfg := a.codexConfig(id)
	env := object(cfg["env"])
	if cfg["command"] == nil && len(env) == 0 {
		return codexSpec{}, nil
	}
	tool := providerTool{id: "codex", label: "Codex", argv: []string{"codex"}}
	path, err := a.toolPath(id, tool, cfg)
	if err != nil {
		return codexSpec{}, err
	}
	spec := codexSpec{path: path}
	if cfg["command"] != nil {
		argv := array(cfg["command"])
		if !stringList(argv) || len(argv) == 0 {
			return codexSpec{}, errors.New("Invalid Codex command")
		}
		for _, arg := range argv[1:] {
			spec.args = append(spec.args, str(arg))
		}
	}
	for key, v := range env {
		if strings.EqualFold(key, "CODEX_HOME") {
			if key != "CODEX_HOME" || !validProfilePath(str(v)) {
				return codexSpec{}, errors.New("Invalid CODEX_HOME")
			}
			continue
		}
		spec.env = append(spec.env, key+"="+str(v))
	}
	return spec, nil
}

func (a *access) codexLaunch(id string) (codexSpec, error) {
	spec, err := a.codexSpecFor(id)
	if err == nil {
		cfg := a.codexConfig(id)
		auth, e := a.profileAuth(id, "codex", cfg)
		if e != nil {
			return codexSpec{}, e
		}
		if len(auth) > 0 {
			spec.args = append(spec.args, codexKeyArgs(id, profileEndpoint(cfg))...)
			spec.env = append(spec.env, auth...)
		}
		spec.dir, err = a.prepareCodexDir(id)
		if endpoint := profileEndpoint(object(a.sessions.instances[id])); endpoint != "" {
			spec.env = append([]string{"OPENAI_BASE_URL=" + endpoint}, spec.env...)
		}
	}
	return spec, err
}

// A passive snapshot or a read-only connection must never launch a custom command.
func (a *access) canProbeCodex(p *peer, id string) bool {
	cfg := a.codexConfig(id)
	return !hasProviderOverride(cfg) || p.account == a.data.Accounts[0].ID && a.caller(p).can("workspace.write")
}

func (a *access) codexAvailable(entry result, id string) bool {
	spec, err := a.codexSpecFor(id)
	return err == nil && (entry["status"] == "ready" || spec.path != "")
}
