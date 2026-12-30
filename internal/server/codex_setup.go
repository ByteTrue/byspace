package server

import (
	"context"
	"encoding/json"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/execres"
	"github.com/ByteTrue/byspace/internal/store"
)

type codexView struct {
	store.CodexSetup
	ServerID string `json:"serverId"`
	Provider string `json:"provider"`
	Login    string `json:"login,omitempty"`
	Managed  string `json:"managed,omitempty"`
}

func codexLogin(home string) string {
	if home == "" {
		return "codex login"
	}
	if runtime.GOOS == "windows" {
		return "& { $old = $env:CODEX_HOME; try { $env:CODEX_HOME = '" + strings.ReplaceAll(home, "'", "''") + "'; codex login } finally { $env:CODEX_HOME = $old } }"
	}
	return "CODEX_HOME='" + strings.ReplaceAll(home, "'", "'\\''") + "' codex login"
}

func (s *Server) codexViews(ctx context.Context, sink frameSink, entries map[string]any) map[string]codexView {
	allowed := (providerCredential{server: s}).admission(ctx, sink, "daemon.config.get.request")
	views := map[string]codexView{}
	add := func(id string) {
		if !allowed() {
			return
		}
		setup, managed, err := s.store.ReadCodexSetup(id)
		if err != nil || !allowed() {
			return
		}
		v := codexView{CodexSetup: setup, Provider: id, ServerID: s.serverID, Managed: managed}
		if setup.Source == "cli_login" {
			home := setup.Path
			if setup.Mode == "managed" {
				home = managed
			}
			v.Login = codexLogin(home)
		}
		views[id] = v
	}
	add("codex")
	for id, entry := range entries {
		p, _ := entry.(map[string]any)
		if p["extends"] == "codex" && id != "codex" {
			add(id)
		}
	}
	return views
}

var variableName = regexp.MustCompile("^[a-zA-Z_][a-zA-Z_0-9]*$")

func (s *Server) validCodexSetup(v store.CodexSetup) bool {
	if v.Source != "cli_login" && v.Source != "api_key" || v.Mode != "default" && v.Mode != "managed" && v.Mode != "custom" || v.Share && v.Mode != "managed" {
		return false
	}
	if v.Mode == "custom" {
		if !filepath.IsAbs(v.Path) || strings.ContainsAny(v.Path, "\x00\r\n") {
			return false
		}
		resolved, err := filepath.EvalSymlinks(v.Path)
		if err != nil {
			return false
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.IsDir() {
			return false
		}
		// A custom path may not borrow another instance's private state.
		root, err := filepath.EvalSymlinks(s.homeDir)
		if err != nil {
			return false
		}
		rel, err := filepath.Rel(filepath.Join(root, "provider-instances"), resolved)
		if err == nil && (rel == "." || filepath.IsLocal(rel)) {
			return false
		}
	} else if v.Path != "" {
		return false
	}
	if v.BaseURL != "" {
		u, err := url.Parse(v.BaseURL)
		if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "https" && u.Scheme != "http" || strings.ContainsAny(v.BaseURL, "?# \r\n") {
			return false
		}
	}
	seen := map[string]bool{}
	for name, value := range v.Variables {
		n := strings.ToUpper(name)
		if !variableName.MatchString(name) || seen[n] || strings.ContainsAny(value, "\x00\r\n") {
			return false
		}
		seen[n] = true
		if slices.Contains(strings.Fields("HOME USERPROFILE ENV SHELL COMSPEC SYSTEMROOT WINDIR BYSPACE_HOST BYSPACE_AGENT_ID"), n) {
			return false
		}
		for _, reserved := range strings.Fields("SECRET TOKEN PASSWORD AUTH CREDENTIAL KEY PATH HOME NODE_ LD_ DYLD_ PYTHON BASH RUBY PERL GIT_ SSL_ PROXY CERT COMMAND OPENAI_ CODEX_") {
			if strings.Contains(n, reserved) {
				return false
			}
		}
	}
	return v.Variables != nil
}

func (s *Server) changeCodex(ctx context.Context, sink frameSink, body []byte) (string, error) {
	fields, err := exactObject(body, "serverId", "provider", "generation", "revision", "present", "mode", "path", "share", "source", "baseUrl", "variables", "value", "clear")
	var op struct {
		store.CodexSetup
		ServerID, Provider string
		Value              *string
		Clear              bool
	}
	f := providerCredential{server: s}
	allowed := f.admission(ctx, sink, "daemon.config.set.request")
	if err != nil || !allowed() || !f.admission(ctx, sink, "daemon.config.get.request")() || json.Unmarshal(body, &op) != nil || op.ServerID != s.serverID || !s.validCodexSetup(op.CodexSetup) {
		return "", errCredentialDenied
	}
	for _, key := range strings.Fields("generation revision present mode path share source baseUrl variables") {
		if fields[key] == nil {
			return "", errCredentialDenied
		}
	}
	if _, err := exactObject(fields["variables"], slices.Collect(maps.Keys(op.Variables))...); err != nil {
		return "", errCredentialDenied
	}
	// Environment entries from an existing provider configuration belong to
	// that configuration, including ones inherited from its base.
	configured, _ := s.providerConfigFor(op.Provider)["env"].(map[string]any)
	for name := range configured {
		for key := range op.Variables {
			if strings.EqualFold(key, name) {
				return "", errCredentialDenied
			}
		}
	}
	if err := s.store.SaveCodexSetup(op.Provider, op.CodexSetup, op.Value, op.Clear, allowed); err != nil || !allowed() {
		return "", errCredentialDenied
	}
	s.invalidateProviderAvailability([]string{op.Provider})
	s.invalidateProviderObservations(op.Provider)
	return op.Provider, nil
}

func (s *Server) prepareCodexLaunch(launch *providers.LaunchConfig) error {
	id := launch.Provider
	if id != "codex" && launch.ProviderConfig["extends"] != "codex" {
		return nil
	}
	setup, _, err := s.store.ReadCodexSetup(id)
	if err != nil {
		return errCredentialDenied
	}
	if setup.Revision == "empty" {
		return nil
	}
	if !s.validCodexSetup(setup) {
		return errCredentialDenied
	}
	if launch.Env == nil {
		launch.Env = s.providerLaunchConfig(id, launch.ProviderConfig, launch.Cwd).Env
	}
	if setup.Source == "api_key" {
		// A session or provider override must never redirect the key to a wrapper.
		spec, command, args, err := providers.ProviderCommandForLaunch(*launch)
		binary := execres.LookupEnv("codex", os.Environ())
		if err != nil || spec.Protocol != "codex-rpc" || (command != "codex" && command != binary) || len(args) > 1 || !filepath.IsAbs(binary) {
			return errCredentialDenied
		}
		// Pin interpreter lookup too, including /usr/bin/env based Codex shims.
		launch.Env = setEnv(launch.Env, "PATH", os.Getenv("PATH"))
		for _, pair := range launch.Env {
			name, _, _ := strings.Cut(pair, "=")
			switch strings.ToUpper(name) {
			case "NODE_OPTIONS", "NODE_PATH", "LD_PRELOAD", "LD_AUDIT", "LD_LIBRARY_PATH", "DYLD_INSERT_LIBRARIES", "DYLD_LIBRARY_PATH", "BASH_ENV", "ENV":
				if envValue(launch.Env, name) != os.Getenv(name) {
					return errCredentialDenied
				}
			}
		}
		launch.CommandOverride = binary
	}
	return s.store.ApplyCodexSetup(id, setup.CredentialPresence, func(home, key string) error {
		applyCodexEnvironment(launch, setup, home)
		if setup.Share {
			if err := shareCodexFiles(home); err != nil {
				return errCredentialDenied
			}
		}
		if key != "" {
			launch.Env = setEnv(launch.Env, "OPENAI_API_KEY", key)
		}
		launch.CodexSource = setup.Source
		return nil
	})
}

// Catalog and history processes use the same selected home, but never get
// the private API key. Only the final checked session can receive it.
func applyCodexEnvironment(launch *providers.LaunchConfig, setup store.CodexSetup, home string) {
	env := slices.Clone(launch.Env)
	if setup.Mode != "default" || setup.Source == "api_key" || setup.BaseURL != "" {
		env = slices.DeleteFunc(env, func(pair string) bool {
			name, _, _ := strings.Cut(pair, "=")
			switch strings.ToUpper(name) {
			case "OPENAI_API_KEY", "OPENAI_BASE_URL", "CODEX_ACCESS_TOKEN", "CODEX_API_KEY", "OPENAI_ACCESS_TOKEN", "CODEX_AUTH_TOKEN", "CODEX_HOME":
				return true
			}
			return false
		})
		if setup.Mode == "default" {
			home = os.Getenv("CODEX_HOME")
		}
		if home != "" {
			env = setEnv(env, "CODEX_HOME", home)
		}
	}
	if setup.BaseURL != "" {
		env = setEnv(env, "OPENAI_BASE_URL", setup.BaseURL)
	}
	for name, value := range setup.Variables {
		env = setEnv(env, name, value)
	}
	launch.Env = env
}

// Only an explicit Managed opt-in may create links. Never replace a
// destination or link credentials, configuration, or conversation history.
func shareCodexFiles(home string) error {
	source := os.Getenv("CODEX_HOME")
	if source == "" {
		user, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		source = filepath.Join(user, ".codex")
	}
	for _, name := range []string{"AGENTS.md", "skills", "rules"} {
		from, to := filepath.Join(source, name), filepath.Join(home, name)
		if info, err := os.Lstat(from); os.IsNotExist(err) {
			continue
		} else if err != nil || info.Mode()&os.ModeSymlink != 0 || !filepath.IsAbs(from) || from == to {
			return errCredentialDenied
		}
		if target, err := os.Readlink(to); err == nil && target == from {
			continue
		}
		if err := os.Symlink(from, to); err != nil {
			return err
		}
	}
	return nil
}

// Hand-authored legacy environment entries remain on disk. Do not give an
// ordinary settings reader their values or let an ordinary patch replace them.
func codexPublicConfig(view, current map[string]any) (map[string]any, bool) {
	entries, _ := view["providers"].(map[string]any)
	ids := map[string]bool{"codex": true}
	for _, rows := range []map[string]any{entries, current} {
		for id, raw := range rows {
			entry, _ := raw.(map[string]any)
			if entry["extends"] == "codex" {
				ids[id] = true
			}
		}
	}
	found := false
	for id := range ids {
		for _, name := range strings.Fields("OPENAI_API_KEY CODEX_API_KEY CODEX_ACCESS_TOKEN OPENAI_ACCESS_TOKEN CODEX_AUTH_TOKEN") {
			field := providerCredential{id: id, env: name}
			if clean, changed := field.publicConfig(view); changed {
				view = clean
				found = true
			}
		}
	}
	return view, found
}
