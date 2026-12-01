package server

import (
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/ByteTrue/byspace/internal/store"
)

// agentEnv is the environment an agent's own subprocesses inherit.
//
// An agent reaches the daemon through `byspace`, and it has no other way to learn which daemon
// that is: the CLI's default is the packaged 6777, which is the wrong one for a repo home on
// 6778. The id is how the CLI records the caller, so an agent that delegates lands under the
// agent that started it instead of at the top of the tree.
//
// The user's per-agent environment goes on top of the daemon's, and the BySpace identity below is
// applied last: an agent that could rewrite BYSPACE_AGENT_ID could act as another agent.
//
// The per-agent credential is private to the daemon and the launched agent. It authenticates
// Chief session calls without placing the credential in public agent records or protocol snapshots.
func (s *Server) agentEnv(rec store.AgentRecord) []string {
	credential := ""
	if rec.ID != "" {
		credential, _ = s.ensureAgentCredential(rec.ID)
	}
	return s.agentEnvWithCredential(rec, credential)
}

func (s *Server) agentEnvForLaunch(rec store.AgentRecord) ([]string, error) {
	credential, err := s.ensureAgentCredential(rec.ID)
	if err != nil {
		return nil, err
	}
	return s.agentEnvWithCredential(rec, credential), nil
}

func (s *Server) agentEnvWithCredential(rec store.AgentRecord, credential string) []string {
	env := os.Environ()
	set := func(key, value string) { env = setEnv(env, key, value) }

	// The provider entry's env is the baseline an ACP agent needs to reach its backend
	// (API keys, base URLs). The per-agent env rides on top of it, and the BySpace identity
	// below is applied last so neither layer can rename the agent.
	if s.store != nil {
		if providerCfg := s.providerConfigFor(rec.Provider); providerCfg != nil {
			if providerEnv, ok := providerCfg["env"].(map[string]any); ok {
				for key, value := range providerEnv {
					text, isString := value.(string)
					if strings.TrimSpace(key) != "" && isString {
						set(key, text)
					}
				}
			}
		}
	}

	if rec.Config != nil {
		for key, value := range rec.Config.Env {
			if strings.TrimSpace(key) != "" {
				set(key, value)
			}
		}
	}

	if s.homeDir != "" {
		set("BYSPACE_HOME", s.homeDir)
	}
	if addr := dialableAddr(s.listenAddr); addr != "" {
		set("BYSPACE_HOST", addr)
	}
	if rec.ID != "" {
		set("BYSPACE_AGENT_ID", rec.ID)
	}
	set(agentCredentialEnv, credential)
	// `byspace` has to resolve in the agent's shell: the bundled skill tells the agent to run it,
	// and a shell that cannot find the binary leaves the agent with no orchestration tools at all.
	// The daemon's own executable is the build that matches this daemon.
	if exe, err := os.Executable(); err == nil {
		set("PATH", prependPathDir(filepath.Dir(exe), envValue(env, "PATH")))
	}
	return env
}

// setEnv replaces key in place, or appends it.
//
// Appending a second copy instead of replacing leaves the child with two values for one key, and
// which one wins is the platform's business, not ours.
func setEnv(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if name, _, ok := strings.Cut(entry, "="); ok && sameEnvKey(name, key) {
			continue
		}
		out = append(out, entry)
	}
	return append(out, key+"="+value)
}

func envValue(env []string, key string) string {
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if ok && sameEnvKey(name, key) {
			return value
		}
	}
	return ""
}

// sameEnvKey compares variable names the way the environment does.
//
// Windows names are case-insensitive and the block keeps the spelling of whoever created it: a
// daemon launched from Explorer carries `Path`, not `PATH`. Matching exactly left that entry in
// place and appended a second `PATH` holding only our directory; the later duplicate wins on
// Windows, so every provider child lost node and Pi reported that Node.js was missing on a
// machine that has it.
func sameEnvKey(name, key string) bool {
	return strings.EqualFold(name, key)
}

func prependPathDir(dir, path string) string {
	if dir == "" {
		return path
	}
	for _, entry := range strings.Split(path, string(os.PathListSeparator)) {
		if entry == dir {
			return path
		}
	}
	if path == "" {
		return dir
	}
	return dir + string(os.PathListSeparator) + path
}

// dialableAddr turns the daemon's listen address into one a client on this machine can dial.
//
// A wildcard listen is reachable on loopback but not at the literal address, and a unix socket
// has no host:port to name, so it is left to the CLI's own resolution.
func dialableAddr(listen string) string {
	listen = strings.TrimSpace(listen)
	if listen == "" || strings.HasPrefix(listen, "unix:") || strings.HasPrefix(listen, "/") {
		return ""
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return ""
	}
	switch host {
	case "", "0.0.0.0", "::":
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}
