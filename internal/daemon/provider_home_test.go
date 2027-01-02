package daemon

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ByteTrue/byspace/internal/local"
)

// Go's TempDir may inherit a permissive umask. Managed profiles require
// an owner-only directory even when the parent is a test fixture.
func privateProfileDir(t *testing.T) string {
	t.Helper()
	base := filepath.Join(t.TempDir(), "private")
	if err := local.MkdirPrivate(base); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "profile")
	if err := local.MkdirPrivate(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestCustomProfileDirectory(t *testing.T) {
	a := access{home: t.TempDir()}
	dir := t.TempDir()
	selected := result{"mode": "custom", "path": dir}
	claude := result{"instanceSettings": result{"configDir": selected}}
	a.sessions.instances = result{
		"codex":       result{"instanceSettings": result{"codexHome": selected}},
		"claude":      claude,
		"claude-copy": result{"extends": "claude"},
		"codex-copy":  result{"extends": "codex"},
	}
	a.clientSettings = result{"providers": a.providerSettings()}
	for _, p := range []*peer{{account: "owner"}, {private: true, account: "other"}, {private: true, account: "owner"}} {
		rows := object(a.profileSettingsFor(p)["providers"])
		for _, id := range []string{"codex", "claude"} {
			want := ""
			if p.private && p.account == "owner" {
				want = dir
			}
			if customDirectory(object(rows[id])) != want {
				t.Fatal("profile disclosure mismatch", id)
			}
		}
	}
	if got, err := a.codexDir("codex"); err != nil || got != dir {
		t.Fatal("custom Codex directory", err)
	}
	if got, err := a.codexDir("codex-copy"); err != nil || got != "" {
		t.Fatal("copy inherited Codex directory", err)
	}
	_, cfg, ok := a.resolveTool("claude-copy")
	if !ok || isolatedTool(cfg) {
		t.Fatal("copy inherited Claude directory")
	}
	env := configuredToolEnv("claude", claude, a.home)
	for _, key := range []string{"CLAUDE_CONFIG_DIR", "CLAUDE_SECURESTORAGE_CONFIG_DIR"} {
		if !slices.Contains(env, key+"="+dir) {
			t.Fatal(key)
		}
	}
	if got, err := configuredTranscriptRoot("claude", claude, a.home); err != nil || got != filepath.Join(dir, "projects") {
		t.Fatal("custom history path", err)
	}
}

func TestExplicitProfilePreservesUserHome(t *testing.T) {
	user, profile, ambient := t.TempDir(), privateProfileDir(t), t.TempDir()
	keys := []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME"}
	for _, key := range keys {
		t.Setenv(key, user)
	}
	for _, key := range []string{"CODEX_HOME", "CLAUDE_CONFIG_DIR", "CLAUDE_SECURESTORAGE_CONFIG_DIR"} {
		t.Setenv(key, ambient)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := (codexSpec{path: exe, dir: profile}).command(t.Context(), user, "app-server")
	if err != nil {
		t.Fatal(err)
	}
	check := func(env []string, path string, providerKeys ...string) {
		t.Helper()
		for _, key := range keys {
			if !slices.Contains(env, key+"="+user) {
				t.Errorf("%s replaced by account directory", key)
			}
		}
		for _, key := range providerKeys {
			if !slices.Contains(env, key+"="+path) || slices.Contains(env, key+"="+ambient) {
				t.Errorf("ambiguous account selection for %s", key)
			}
		}
	}
	check(cmd.Env, profile, "CODEX_HOME")
	for _, mode := range []string{"custom", "managed"} {
		cfg := result{"instanceSettings": result{"configDir": result{"mode": mode, "path": profile}}}
		want := profile
		if mode == "managed" {
			want = filepath.Join(profile, ".claude")
		}
		check(configuredToolEnv("claude", cfg, profile), want, "CLAUDE_CONFIG_DIR", "CLAUDE_SECURESTORAGE_CONFIG_DIR")
	}
}

func TestProfileEndpoint(t *testing.T) {
	const endpoint = "https://example.invalid/v1"
	for id, key := range map[string]string{"claude": "ANTHROPIC_BASE_URL", "codex": "OPENAI_BASE_URL"} {
		settings := result{"baseUrl": " " + endpoint + " "}
		cfg := result{"instanceSettings": settings}
		a := access{home: t.TempDir()}
		a.sessions.instances = result{id: cfg}
		if !supportedToolSettings(id, cfg) {
			t.Fatal("endpoint rejected", id)
		}
		var env []string
		if id == "codex" {
			spec, err := a.codexLaunch(id)
			if err != nil {
				t.Fatal(err)
			}
			env = spec.env
		} else {
			env = configuredToolEnv(id, cfg, a.home)
		}
		if !slices.Contains(env, key+"="+endpoint) {
			t.Fatal("missing endpoint", id)
		}
		for _, private := range []bool{true, false} {
			row := result{"provider": id}
			a.describeProfileDirectories([]result{row}, private)
			form := object(row["instanceSettings"])
			if private && object(form["values"])["baseUrl"] != endpoint || !private && form != nil {
				t.Fatal("endpoint visibility", id, private)
			}
		}
		for _, v := range []string{"unqualified", "https://account@example.invalid", "file:///tmp", "https://example.invalid/?key=test"} {
			settings["baseUrl"] = v
			if supportedToolSettings(id, cfg) {
				t.Fatal("invalid endpoint accepted", id)
			}
		}
	}
}

func TestProfileSelection(t *testing.T) {
	for provider, key := range map[string]string{"codex": "codexHome", "claude": "configDir"} {
		settings := result{"credentialSource": "cli_login", "baseUrl": "", "shareStaticConfig": false}
		cfg := result{"instanceSettings": settings}
		if !supportedToolSettings(provider, cfg) || isolatedTool(cfg) {
			t.Fatal("default settings changed account", provider)
		}
		settings[key] = result{"mode": "managed"}
		if !supportedToolSettings(provider, cfg) || provider == "claude" && !isolatedTool(cfg) {
			t.Fatal("managed profile ignored", provider)
		}
		settings[key] = result{"mode": "custom"}
		if supportedToolSettings(provider, cfg) {
			t.Fatal("missing custom directory", provider)
		}
		delete(settings, key)
		settings["credentialSource"] = "api_key"
		a := access{}
		if _, err := a.profileAuth(provider, provider, cfg); err == nil {
			t.Fatal("unexpected CLI login fallback", provider)
		}
	}
}

func TestProfileHistoryLocations(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	t.Setenv("PI_CODING_AGENT_DIR", "~/personal")
	t.Setenv("PI_CONFIG_DIR", "")
	t.Setenv("OMP_PROFILE", "default")
	for _, id := range []string{"pi", "omp"} {
		if got, err := piProfileDir(id, home); err != nil || got != filepath.Join(home, "personal") {
			t.Errorf("%s model and history directories disagree: %s %v", id, got, err)
		}
	}
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdg)
	t.Setenv("OMP_PROFILE", "com0.extra")
	if _, err := piProfileDir("omp", home); err == nil {
		t.Fatal("reserved profile accepted")
	}
	t.Setenv("OMP_PROFILE", "work")
	root := filepath.Join(xdg, "omp", "profiles", "work")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	for _, platform := range []string{"windows", "darwin", "linux"} {
		agent := filepath.Join(home, ".omp", "profiles", "work", "agent")
		want := root
		if platform == "windows" {
			want = agent
		}
		if got := ompSessionBase(platform, agent); got != want {
			t.Errorf("%s history: %s", platform, got)
		}
	}
}

func TestInstalledProviderProfiles(t *testing.T) {
	home, managed := t.TempDir(), privateProfileDir(t)
	for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "XDG_STATE_HOME"} {
		t.Setenv(key, home)
	}
	t.Setenv("UNRELATED_BYSPACE_TEST", "private")
	t.Setenv("OMP_PROFILE", "default")
	for _, tool := range providerTools {
		env := providerEnv(tool.id, isolatedTool(result{"extends": tool.id, "label": "Copy"}), managed)
		for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "XDG_STATE_HOME"} {
			if !slices.Contains(env, key+"="+home) {
				t.Errorf("%s lost %s", tool.id, key)
			}
		}
		if slices.Contains(env, "UNRELATED_BYSPACE_TEST=private") {
			t.Fatalf("%s inherited unrelated environment", tool.id)
		}
		if !slices.Contains(providerEnv(tool.id, isolatedTool(result{"command": []any{"custom"}}), managed), "HOME="+home) {
			t.Fatal(tool.id)
		}
	}
	for id, key := range map[string]string{"codex": "CODEX_HOME", "claude": "CLAUDE_CONFIG_DIR", "pi": "PI_CODING_AGENT_DIR", "omp": "PI_CODING_AGENT_DIR", "opencode": "OPENCODE_CONFIG_DIR"} {
		override := t.TempDir()
		t.Setenv(key, override)
		if !slices.Contains(hostToolEnv(id), key+"="+override) {
			t.Fatal(key)
		}
		if id == "pi" || id == "omp" || id == "claude" {
			t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
			leaf := "sessions"
			if id == "claude" {
				leaf = "projects"
			}
			if dir, err := transcriptRoot(id, false, managed); err != nil || dir != filepath.Join(override, leaf) {
				t.Fatal(id, err)
			}
		}
	}
	a := &access{home: managed}
	t.Setenv("OMP_PROFILE", "work")
	t.Setenv("PI_CONFIG_DIR", ".custom")
	agent := filepath.Join(home, ".custom", "profiles", "work", "agent")
	if dir, err := transcriptRoot("omp", false, managed); err != nil || dir != filepath.Join(agent, "sessions") {
		t.Fatal("OMP profile ignored", err)
	}
	if err := os.MkdirAll(agent, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"sessionDir":"~/history"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if dir, err := transcriptRoot("omp", false, managed); err != nil || dir != filepath.Join(home, "history") {
		t.Fatal("session directory ignored", err)
	}
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", managed)
	if dir, err := transcriptRoot("omp", false, managed); err != nil || dir != managed {
		t.Fatal("explicit session override ignored", err)
	}
	if args, err := nativeArgs("claude", managed, nil); err != nil || !slices.Contains(args, "--setting-sources=user") {
		t.Fatal("Claude discovery ignores user settings")
	}
	if dir, err := a.codexDir("codex"); err != nil || dir != "" {
		t.Fatal("default must leave directory selection to Codex")
	}
	a.sessions.instances = result{"codex": result{"instanceSettings": result{"codexHome": result{"mode": "managed"}}}}
	if dir, err := a.codexDir("codex"); err != nil || dir != filepath.Join(managed, "codex") {
		t.Fatal("managed directory ignored")
	}
}
