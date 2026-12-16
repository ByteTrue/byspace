//go:build providercompat

package compatibility

import (
	"context"
	"flag"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
)

var (
	target   = flag.String("provider", "", "claude, codex, pi, opencode or acp (opencode acp)")
	binary   = flag.String("cli", "", "absolute path to installed CLI")
	piScript = flag.String("pi-script", "", "optional Pi CLI JS entrypoint when -cli is node")
)

// OpenCode's process pool inherits the host environment. Run exactly one row per
// test binary, clearing the host as well as passing a clean LaunchConfig.Env.
func isolatedProvider(t *testing.T) (providers.LaunchConfig, *loopbackModel) {
	if !filepath.IsAbs(*binary) {
		t.Fatal("-cli must be an absolute file path")
	}
	home := t.TempDir()
	keep := map[string]string{"PATH": os.Getenv("PATH")}
	if runtime.GOOS == "windows" {
		for _, k := range strings.Fields("SystemRoot ComSpec WINDIR ProgramFiles PATHEXT") {
			keep[k] = os.Getenv(k)
		}
	}
	os.Clearenv()
	for k, v := range keep {
		must(t, os.Setenv(k, v))
	}
	dir := func(name string) string {
		path := filepath.Join(home, name)
		must(t, os.MkdirAll(path, 0700))
		return path
	}
	for _, k := range strings.Fields("HOME USERPROFILE") {
		t.Setenv(k, home)
	}
	for _, k := range strings.Fields("TEMP TMP TMPDIR APPDATA LOCALAPPDATA XDG_DATA_HOME XDG_STATE_HOME XDG_CONFIG_HOME XDG_CACHE_HOME CODEX_HOME PI_CODING_AGENT_DIR CLAUDE_CONFIG_DIR BYSPACE_HOME") {
		t.Setenv(k, dir(k))
	}
	for _, k := range strings.Fields(
		"BYSPACE_NO_INSTALL PI_OFFLINE DISABLE_AUTOUPDATER CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC " +
			"DISABLE_TELEMETRY DISABLE_ERROR_REPORTING DO_NOT_TRACK GIT_CONFIG_NOSYSTEM " +
			"OPENCODE_DISABLE_AUTOUPDATE OPENCODE_DISABLE_MODELS_FETCH OPENCODE_DISABLE_DEFAULT_PLUGINS " +
			"OPENCODE_DISABLE_CLAUDE_CODE OPENCODE_DISABLE_PROJECT_CONFIG OPENCODE_DISABLE_LSP_DOWNLOAD " +
			"OPENCODE_DISABLE_SHARE OPENCODE_DISABLE_EXPERIMENTAL_BETAS OPENCODE_DISABLE_FILEWATCHER") {
		t.Setenv(k, "1")
	}
	t.Setenv("NO_PROXY", "127.0.0.1,localhost,::1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	cwd := dir("project")
	t.Chdir(cwd)
	model := &loopbackModel{provider: *target, cwd: cwd}
	srv := httptest.NewServer(model)
	t.Cleanup(srv.Close)
	t.Cleanup(srv.CloseClientConnections)
	t.Cleanup(providers.ShutdownOpenCodePool)
	cfg := providers.LaunchConfig{Provider: *target, CommandOverride: *binary, Cwd: cwd, HomeDir: home, ModelProvider: "looptest", Model: "fixture"}
	write := func(path, body string) { must(t, os.WriteFile(path, []byte(body), 0600)) }
	write(filepath.Join(cwd, "input.txt"), "sapphire-fixture")
	var prefix []string
	switch *target {
	case "claude":
		cfg.ModelProvider, cfg.Model, cfg.ModeID = "", "claude-sonnet-4-6", "default"
		t.Setenv("ANTHROPIC_BASE_URL", srv.URL)
		t.Setenv("ANTHROPIC_API_KEY", "loopback-only")
	case "codex":
		cfg.Model, cfg.ModeID = "gpt-5.4", "read-only"
		write(filepath.Join(os.Getenv("CODEX_HOME"), "config.toml"), fmt.Sprintf(`model = "gpt-5.4"
model_provider = "looptest"
check_for_update_on_startup = false
web_search = "disabled"
[analytics]
enabled = false
[feedback]
enabled = false
[model_providers.looptest]
name = "Local"
base_url = "%s/v1"
wire_api = "responses"
requires_openai_auth = false
supports_websockets = false
request_max_retries = 0
stream_max_retries = 0
`, srv.URL))
	case "pi":
		write(filepath.Join(dir("PI_CODING_AGENT_DIR/extensions"), "question.ts"), `export default function(pi) {
    pi.registerTool({name:"fixture_question", label:"Select", description:"Select color", parameters:{type:"object", properties:{}},
      async execute(id, params, signal, onUpdate, ctx) {
        const color = await ctx.ui.select("Choose color?", ["Azure47","Gold47"]);
        return {content:[{type:"text",text:"selected="+color}],details:{}};
      }
    });
  }`)

		if *piScript != "" {
			prefix = []string{*piScript}
		}
		argv := append([]string{*binary}, prefix...)
		cfg.ProviderConfig = object{"command": append(argv, "--offline", "--no-skills", "--provider", "looptest")}
		write(filepath.Join(os.Getenv("PI_CODING_AGENT_DIR"), "models.json"), fmt.Sprintf(`{
 "providers":{"looptest":{"baseUrl":"%s/v1","api":"openai-completions","apiKey":"loopback-only",
 "models":[{"id":"fixture","input":["text","image"],"contextWindow":131072,"maxTokens":1024}]}}
}`, srv.URL))
	case "opencode", "acp":
		cfg.ModeID = "build"
		if *target == "acp" {
			cfg.ProviderConfig = object{"extends": "acp", "command": []any{*binary, "acp"}}
			cfg.Model, cfg.ModelProvider, cfg.ModeID = "", "", ""
		}
		t.Setenv("OPENCODE_CONFIG_CONTENT", fmt.Sprintf(`{
 "enabled_providers":["looptest"],"model":"looptest/fixture","small_model":"looptest/fixture",
 "permission":{"read":"ask","question":"allow"},"agent":{"title":{"disable":true},"summary":{"disable":true}},
 "provider":{"looptest":{"npm":"@ai-sdk/openai-compatible","name":"Loop","options":{"baseURL":"%s/v1","apiKey":"loopback-only"},
 "models":{"fixture":{"name":"fixture","attachment":true,"modalities":{"input":["text","image"],"output":["text"]},"limit":{"context":65536,"output":1024}}}}}
}`, srv.URL))
	default:
		t.Fatal("unknown -provider")
	}
	cfg.Env = os.Environ()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	version, err := exec.CommandContext(ctx, *binary, append(prefix, "--version")...).Output()
	must(t, err)
	t.Log(*target, strings.TrimSpace(string(version)))
	return cfg, model
}
