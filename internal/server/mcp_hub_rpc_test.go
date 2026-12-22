package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/mcphub/config"
)

// mcpHubConfigPayload is the payload of mcp_hub.config.get.response and
// mcp_hub.config.set.response.
type mcpHubConfigPayload struct {
	RequestID string `json:"requestId"`
	Status    string `json:"status"`
	Config    *struct {
		Capabilities struct {
			Vision    bool `json:"vision"`
			Image     bool `json:"image"`
			WebSearch bool `json:"webSearch"`
		} `json:"capabilities"`
		Web struct {
			Vendors  []string                      `json:"vendors"`
			APIKeys  map[string]struct{ Set bool } `json:"apiKeys"`
			BaseURLs map[string]string             `json:"baseUrls"`
			Proxy    struct {
				Set bool `json:"set"`
			} `json:"proxy"`
		} `json:"web"`
	} `json:"config"`
	ConnectEntry *string `json:"connectEntry"`
	SetupPrompts *struct {
		En   string `json:"en"`
		ZhCN string `json:"zh-CN"`
	} `json:"setupPrompts"`
	Error *string `json:"error"`
}

// mcpHubRPC sends one MCP Hub request through the session dispatcher and returns the decoded
// response and the raw frame it arrived in.
func mcpHubRPC(t *testing.T, srv *Server, message map[string]any) (mcpHubConfigPayload, string) {
	t.Helper()
	raw, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	srv.handleSessionMessage(context.Background(), sink, raw)
	responseType := strings.TrimSuffix(message["type"].(string), ".request") + ".response"
	payload := lastSessionPayload[mcpHubConfigPayload](t, sink, responseType)
	sink.mu.Lock()
	frames := strings.Join(sink.texts, "\n")
	sink.mu.Unlock()
	return payload, frames
}

func writeMCPHubFile(t *testing.T, homeDir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(homeDir, "mcp-hub.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

const mcpHubFileWithSecrets = `{
  "version": 1,
  "capabilities": {"vision": true, "image": true, "webSearch": true},
  "web": {
    "vendors": ["tavily", "exa-free"],
    "apiKeys": {"tavily": "tvly-web-secret"},
    "baseUrls": {"tavily": "https://tavily.example.test"},
    "proxy": "http://user:proxy-secret@proxy.example.test:8080"
  },
  "vision": {"api": "openai-responses", "model": "gpt-vision", "apiKey": "sk-vision-secret"},
  "image": {
    "default": {"vendor": "main", "model": "gpt-image"},
    "vendors": {"main": {"api": "openai", "apiKey": "sk-image-secret", "headers": {"X-Trace": "1"}}}
  },
  "video": {"api": "ark", "model": "seedance", "apiKey": "ark-video-secret"}
}`

var mcpHubSecretValues = []string{"tvly-web-secret", "proxy-secret", "sk-vision-secret", "sk-image-secret", "ark-video-secret"}

func TestMCPHubConfigGetReportsSecretsOnlyAsSetMarkers(t *testing.T) {
	homeDir := t.TempDir()
	srv := newIsolatedTestServer(t, homeDir)
	writeMCPHubFile(t, homeDir, mcpHubFileWithSecrets)

	response, frames := mcpHubRPC(t, srv, map[string]any{"type": "mcp_hub.config.get.request", "requestId": "get-1"})

	if response.RequestID != "get-1" || response.Error != nil || response.Config == nil {
		t.Fatalf("unexpected response: %s", frames)
	}
	for _, secret := range mcpHubSecretValues {
		if strings.Contains(frames, secret) {
			t.Fatalf("get response leaked secret %q: %s", secret, frames)
		}
	}
	web := response.Config.Web
	if strings.Join(web.Vendors, ",") != "tavily,exa-free" {
		t.Fatalf("vendors = %v", web.Vendors)
	}
	if !web.APIKeys["tavily"].Set || web.APIKeys["exa-free"].Set {
		t.Fatalf("apiKeys markers = %+v, want tavily set and exa-free unset", web.APIKeys)
	}
	if web.BaseURLs["tavily"] != "https://tavily.example.test" {
		t.Fatalf("baseUrls = %v", web.BaseURLs)
	}
	if !web.Proxy.Set {
		t.Fatal("proxy should be reported as set")
	}
	if !response.Config.Capabilities.Vision || !response.Config.Capabilities.Image || !response.Config.Capabilities.WebSearch {
		t.Fatalf("capabilities = %+v", response.Config.Capabilities)
	}
}

func readMCPHubFile(t *testing.T, homeDir string) *config.Config {
	t.Helper()
	cfg, err := config.Load(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestMCPHubConfigSetReplacesASecretInAnOwnerOnlyFile(t *testing.T) {
	homeDir := t.TempDir()
	srv := newIsolatedTestServer(t, homeDir)
	// Let startup's background catalog cache write finish so its temp file cannot
	// race this scan for leftovers from the Hub config write.
	srv.providerCatalogBuildWg.Wait()

	response, frames := mcpHubRPC(t, srv, map[string]any{
		"type": "mcp_hub.config.set.request", "requestId": "set-1",
		"web": map[string]any{
			"vendors":  []string{"tavily", "exa-free"},
			"apiKeys":  map[string]any{"tavily": map[string]any{"action": "replace", "value": "tvly-new-secret"}},
			"baseUrls": map[string]string{"tavily": "https://tavily.example.test"},
			"proxy":    map[string]any{"action": "keep"},
		},
	})

	if response.RequestID != "set-1" || response.Error != nil || response.Config == nil {
		t.Fatalf("unexpected response: %s", frames)
	}
	if strings.Contains(frames, "tvly-new-secret") {
		t.Fatalf("set response echoed the secret: %s", frames)
	}
	if !response.Config.Web.APIKeys["tavily"].Set || strings.Join(response.Config.Web.Vendors, ",") != "tavily,exa-free" {
		t.Fatalf("set response config = %+v", response.Config.Web)
	}
	saved := readMCPHubFile(t, homeDir)
	if saved.Web.APIKeys["tavily"] != "tvly-new-secret" || saved.Web.BaseURLs["tavily"] != "https://tavily.example.test" {
		t.Fatalf("saved web config = %+v", saved.Web)
	}
	if !saved.Capabilities.WebSearch {
		t.Fatal("a set without capabilities must keep Web search's default switch")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(homeDir, "mcp-hub.json"))
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("mcp-hub.json mode = %o, want 600", perm)
		}
	}
	entries, err := os.ReadDir(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() == "mcp-hub.json" {
			continue
		}
		if strings.HasPrefix(entry.Name(), ".tmp") {
			t.Fatalf("the atomic write left %s behind", entry.Name())
		}
		data, err := os.ReadFile(filepath.Join(homeDir, entry.Name()))
		if err == nil && strings.Contains(string(data), "tvly-new-secret") {
			t.Fatalf("the Hub secret leaked into %s", entry.Name())
		}
	}
}

func TestMCPHubConfigSetKeepsAndClearsSecrets(t *testing.T) {
	homeDir := t.TempDir()
	srv := newIsolatedTestServer(t, homeDir)
	writeMCPHubFile(t, homeDir, mcpHubFileWithSecrets)

	response, frames := mcpHubRPC(t, srv, map[string]any{
		"type": "mcp_hub.config.set.request", "requestId": "set-2",
		"capabilities": map[string]any{"webSearch": false},
		"web": map[string]any{
			"vendors":  []string{"exa-free", "tavily"},
			"apiKeys":  map[string]any{"tavily": map[string]any{"action": "keep"}},
			"baseUrls": map[string]string{},
			"proxy":    map[string]any{"action": "clear"},
		},
	})

	if response.Error != nil || response.Config == nil {
		t.Fatalf("unexpected response: %s", frames)
	}
	saved := readMCPHubFile(t, homeDir)
	if saved.Web.APIKeys["tavily"] != "tvly-web-secret" {
		t.Fatalf("keep lost the tavily key: %+v", saved.Web.APIKeys)
	}
	if saved.Web.Proxy != "" || response.Config.Web.Proxy.Set {
		t.Fatalf("clear left the proxy: %q", saved.Web.Proxy)
	}
	if strings.Join(saved.Web.Vendors, ",") != "exa-free,tavily" || len(saved.Web.BaseURLs) != 0 {
		t.Fatalf("saved web config = %+v", saved.Web)
	}
	if saved.Capabilities.WebSearch || !saved.Capabilities.Vision || !saved.Capabilities.Image {
		t.Fatalf("capabilities = %+v, want only Web search switched off", saved.Capabilities)
	}

	response, frames = mcpHubRPC(t, srv, map[string]any{
		"type": "mcp_hub.config.set.request", "requestId": "set-3",
		"web": map[string]any{
			"vendors":  []string{"exa-free"},
			"apiKeys":  map[string]any{"tavily": map[string]any{"action": "clear"}},
			"baseUrls": map[string]string{},
			"proxy":    map[string]any{"action": "keep"},
		},
	})
	if response.Error != nil || response.Config.Web.APIKeys["tavily"].Set {
		t.Fatalf("clear did not unset the tavily key: %s", frames)
	}
	if _, ok := readMCPHubFile(t, homeDir).Web.APIKeys["tavily"]; ok {
		t.Fatal("a cleared key must leave the file")
	}
}

// Sections the settings page doesn't send stay as they are, secrets included.
func TestMCPHubConfigSetPreservesSectionsItDoesNotEdit(t *testing.T) {
	homeDir := t.TempDir()
	srv := newIsolatedTestServer(t, homeDir)
	writeMCPHubFile(t, homeDir, mcpHubFileWithSecrets)

	response, frames := mcpHubRPC(t, srv, map[string]any{
		"type": "mcp_hub.config.set.request", "requestId": "set-4",
		"web": map[string]any{
			"vendors":  []string{"exa-free"},
			"apiKeys":  map[string]any{},
			"baseUrls": map[string]string{},
			"proxy":    map[string]any{"action": "keep"},
		},
	})
	if response.Error != nil {
		t.Fatalf("unexpected response: %s", frames)
	}
	saved := readMCPHubFile(t, homeDir)
	if saved.Vision.APIKey != "sk-vision-secret" || saved.Vision.Model != "gpt-vision" {
		t.Fatalf("vision = %+v", saved.Vision)
	}
	if saved.Image.Vendors["main"].APIKey != "sk-image-secret" || saved.Image.Vendors["main"].Headers["X-Trace"] != "1" || saved.Image.Default.Model != "gpt-image" {
		t.Fatalf("image = %+v", saved.Image)
	}
	if saved.Video.APIKey != "ark-video-secret" || saved.Video.Model != "seedance" {
		t.Fatalf("video = %+v", saved.Video)
	}
	if saved.Web.APIKeys["tavily"] != "tvly-web-secret" {
		t.Fatalf("a key for a vendor that left the chain must stay: %+v", saved.Web.APIKeys)
	}
}

func TestMCPHubConfigRefusesToOverwriteAMalformedFile(t *testing.T) {
	homeDir := t.TempDir()
	srv := newIsolatedTestServer(t, homeDir)
	const malformed = `{"version": 1, "web": {"vendors": ["exa-free"]`
	writeMCPHubFile(t, homeDir, malformed)

	set, frames := mcpHubRPC(t, srv, map[string]any{
		"type": "mcp_hub.config.set.request", "requestId": "set-bad",
		"capabilities": map[string]any{"webSearch": false},
	})
	if set.Status != "error" || set.Error == nil || *set.Error != "config_unreadable" || set.Config != nil {
		t.Fatalf("set on a malformed file = %s", frames)
	}
	if strings.Contains(frames, "mcp-hub.json") {
		t.Fatalf("the error detail reached the client: %s", frames)
	}
	data, err := os.ReadFile(filepath.Join(homeDir, "mcp-hub.json"))
	if err != nil || string(data) != malformed {
		t.Fatalf("the malformed file was rewritten: %q (%v)", data, err)
	}
	get, frames := mcpHubRPC(t, srv, map[string]any{"type": "mcp_hub.config.get.request", "requestId": "get-bad"})
	if get.Status != "error" || get.Error == nil || *get.Error != "config_unreadable" || get.Config != nil {
		t.Fatalf("get on a malformed file = %s", frames)
	}
}

func TestMCPHubConfigSetAnswersAnUndecodableRequestWithItsRequestID(t *testing.T) {
	homeDir := t.TempDir()
	srv := newIsolatedTestServer(t, homeDir)

	response, frames := mcpHubRPC(t, srv, map[string]any{
		"type": "mcp_hub.config.set.request", "requestId": "set-undecodable",
		"capabilities": map[string]any{"webSearch": "yes"},
	})
	if response.RequestID != "set-undecodable" || response.Status != "error" || response.Error == nil || *response.Error != "request_invalid" {
		t.Fatalf("undecodable set = %s", frames)
	}
	if _, err := os.Stat(filepath.Join(homeDir, "mcp-hub.json")); !os.IsNotExist(err) {
		t.Fatalf("an undecodable request was written: %v", err)
	}
}

func TestMCPHubConfigSetRejectsAnInvalidChangeWithoutWriting(t *testing.T) {
	homeDir := t.TempDir()
	srv := newIsolatedTestServer(t, homeDir)

	response, frames := mcpHubRPC(t, srv, map[string]any{
		"type": "mcp_hub.config.set.request", "requestId": "set-invalid",
		"web": map[string]any{
			"vendors":  []string{"exa-free"},
			"apiKeys":  map[string]any{},
			"baseUrls": map[string]string{"exa-free": "ftp://not-http.example.test"},
			"proxy":    map[string]any{"action": "keep"},
		},
	})
	if response.Status != "error" || response.Error == nil || *response.Error != "settings_rejected" {
		t.Fatalf("invalid base URL = %s", frames)
	}
	if _, err := os.Stat(filepath.Join(homeDir, "mcp-hub.json")); !os.IsNotExist(err) {
		t.Fatalf("an invalid change was written: %v", err)
	}
}

func mcpHubEntry(t *testing.T, response mcpHubConfigPayload) mcphubServerEntry {
	t.Helper()
	if response.ConnectEntry == nil {
		t.Fatalf("no connect entry: %+v", response)
	}
	var entry struct {
		MCPServers map[string]mcphubServerEntry `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(*response.ConnectEntry), &entry); err != nil {
		t.Fatalf("connect entry is not JSON: %v\n%s", err, *response.ConnectEntry)
	}
	server, ok := entry.MCPServers["byspace-mcp-hub"]
	if !ok || len(entry.MCPServers) != 1 {
		t.Fatalf("connect entry servers = %v", entry.MCPServers)
	}
	return server
}

type mcphubServerEntry struct {
	Command     string            `json:"command"`
	Args        []string          `json:"args"`
	Description string            `json:"description"`
	Env         map[string]string `json:"env"`
}

func TestMCPHubConnectEntryFollowsTheHomeAndTheEnabledCapabilities(t *testing.T) {
	binDir := t.TempDir()
	t.Setenv("BYSPACE_BIN_DIR", binDir)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		t.Fatal(err)
	}
	homeDir := t.TempDir()
	srv := newIsolatedTestServer(t, homeDir)

	get, _ := mcpHubRPC(t, srv, map[string]any{"type": "mcp_hub.config.get.request", "requestId": "entry-1"})
	entry := mcpHubEntry(t, get)
	if entry.Command != executable || strings.Join(entry.Args, " ") != "mcp-hub serve" {
		t.Fatalf("entry without a CLI link = %+v, want the running binary %s", entry, executable)
	}
	if entry.Env["BYSPACE_HOME"] != homeDir {
		t.Fatalf("entry env = %v, want BYSPACE_HOME for a non-default home", entry.Env)
	}
	if !strings.Contains(entry.Description, "Web search") || !strings.Contains(entry.Description, "news") ||
		strings.Contains(entry.Description, "Vision") {
		t.Fatalf("default description = %q", entry.Description)
	}

	if runtime.GOOS != "windows" {
		link := filepath.Join(binDir, "byspace")
		if err := os.Symlink(executable, link); err != nil {
			t.Fatal(err)
		}
	}
	set, frames := mcpHubRPC(t, srv, map[string]any{
		"type": "mcp_hub.config.set.request", "requestId": "entry-2",
		"capabilities": map[string]any{"vision": true, "webSearch": false},
	})
	if set.Error != nil {
		t.Fatalf("set = %s", frames)
	}
	entry = mcpHubEntry(t, set)
	if runtime.GOOS != "windows" && entry.Command != filepath.Join(binDir, "byspace") {
		t.Fatalf("entry command = %q, want the CLI link that leads to the running binary", entry.Command)
	}
	if !strings.Contains(entry.Description, "Vision") || strings.Contains(entry.Description, "Web search") {
		t.Fatalf("description after switching = %q, want Vision only", entry.Description)
	}
}

func TestMCPHubConnectEntryOmitsTheDefaultHome(t *testing.T) {
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	homeDir := filepath.Join(userHome, ".byspace")
	if err := os.MkdirAll(homeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	srv := newIsolatedTestServer(t, homeDir)

	get, frames := mcpHubRPC(t, srv, map[string]any{"type": "mcp_hub.config.get.request", "requestId": "entry-3"})
	if get.Error != nil {
		t.Fatalf("get = %s", frames)
	}
	if entry := mcpHubEntry(t, get); entry.Env != nil {
		t.Fatalf("entry env = %v, want none for the default home", entry.Env)
	}
}

func TestMCPHubSetupPromptsCarryTheEntryInBothLocales(t *testing.T) {
	homeDir := t.TempDir()
	srv := newIsolatedTestServer(t, homeDir)

	get, frames := mcpHubRPC(t, srv, map[string]any{"type": "mcp_hub.config.get.request", "requestId": "prompt-1"})
	if get.SetupPrompts == nil || get.ConnectEntry == nil {
		t.Fatalf("no setup prompts: %s", frames)
	}
	for locale, prompt := range map[string]string{"en": get.SetupPrompts.En, "zh-CN": get.SetupPrompts.ZhCN} {
		if !strings.Contains(prompt, *get.ConnectEntry) {
			t.Fatalf("%s prompt lacks the connect entry:\n%s", locale, prompt)
		}
		for _, word := range []string{"byspace-mcp-hub", "description", "AGENTS.md", "CLAUDE.md"} {
			if !strings.Contains(prompt, word) {
				t.Fatalf("%s prompt lacks %q:\n%s", locale, word, prompt)
			}
		}
	}
	en := get.SetupPrompts.En
	for _, instruction := range []string{
		"in the format your harness uses",
		"Keep the description field if your harness supports",
		"drop it if your harness would reject it",
		"verify that the byspace-mcp-hub tools are listed",
		"Do not edit any instruction files",
	} {
		if !strings.Contains(en, instruction) {
			t.Fatalf("en prompt lacks %q:\n%s", instruction, en)
		}
	}
	for _, instruction := range []string{"保留 description", "删掉 description", "工具已经列出", "不要编辑任何指令文件"} {
		if !strings.Contains(get.SetupPrompts.ZhCN, instruction) {
			t.Fatalf("zh-CN prompt lacks %q:\n%s", instruction, get.SetupPrompts.ZhCN)
		}
	}
}
