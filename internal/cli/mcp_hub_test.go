package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ByteTrue/byspace/internal/mcphub"
	"github.com/ByteTrue/byspace/internal/mcphub/config"
)

func TestMCPHubServesWebSearchOverStdio(t *testing.T) {
	upstream := mcp.NewServer(&mcp.Implementation{Name: "fake-exa", Version: "1"}, nil)
	type exaInput struct {
		Query      string `json:"query"`
		NumResults int    `json:"numResults"`
	}
	mcp.AddTool(upstream, &mcp.Tool{Name: "web_search_exa", Description: "fake Exa search"}, func(_ context.Context, _ *mcp.CallToolRequest, input exaInput) (*mcp.CallToolResult, any, error) {
		text := "Title: Stdio hit\nURL: https://example.test/stdio\nHighlights:\nfound over stdio for " + input.Query
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
	})
	exa := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return upstream }, &mcp.StreamableHTTPOptions{JSONResponse: true}))
	defer exa.Close()
	homeDir := t.TempDir()
	hubConfig := fmt.Sprintf(`{"version":1,"web":{"baseUrls":{"exa-free":%q}}}`, exa.URL)
	if err := os.WriteFile(filepath.Join(homeDir, config.FileName), []byte(hubConfig), 0o600); err != nil {
		t.Fatal(err)
	}

	command := exec.Command(builtBySpace(t), "mcp-hub", "serve")
	command.Env = append(os.Environ(), "BYSPACE_HOME="+homeDir)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "mcp-hub-stdio-test", Version: "0"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command}, nil)
	if err != nil {
		t.Fatalf("connect over stdio: %v; stderr=%s", err, stderr.String())
	}
	if title := session.InitializeResult().ServerInfo.Title; title != "BySpace MCP Hub" {
		t.Errorf("server title = %q", title)
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "web_search", Arguments: map[string]any{"query": "byspace"}})
	if err != nil || result.IsError {
		t.Fatalf("web_search = %+v, %v; stderr=%s", result, err, stderr.String())
	}
	if text := result.Content[0].(*mcp.TextContent).Text; !strings.Contains(text, "found over stdio for byspace") {
		t.Errorf("web_search text = %q", text)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	if stderr.Len() != 0 {
		t.Errorf("serve wrote diagnostics on a clean session: %s", stderr.String())
	}
}

func TestMCPHubServeReportsAMalformedConfigOnStderr(t *testing.T) {
	homeDir := t.TempDir()
	path := filepath.Join(homeDir, config.FileName)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	command := exec.Command(builtBySpace(t), "mcp-hub", "serve")
	command.Env = append(os.Environ(), "BYSPACE_HOME="+homeDir)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err == nil {
		t.Fatal("serve started with a malformed config")
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), path) {
		t.Errorf("stdout = %q, stderr = %q; want the error naming %s on stderr only", stdout.String(), stderr.String(), path)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "{not json" {
		t.Errorf("config after serve = %q, %v; want it untouched", data, err)
	}
}

func TestMCPHubConfigPrintsTheConnectEntry(t *testing.T) {
	binary := builtBySpace(t)
	resolvedBinary, err := filepath.EvalSymlinks(binary)
	if err != nil {
		t.Fatal(err)
	}
	linkedBinDir := t.TempDir()
	if runtime.GOOS == "windows" {
		// A directory junction exercises the same linked executable contract without
		// requiring Developer Mode or permission to create a file symlink.
		linkedBinDir = filepath.Join(linkedBinDir, "bin")
		if out, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", linkedBinDir, filepath.Dir(binary)).CombinedOutput(); err != nil {
			t.Fatalf("create CLI junction: %v: %s", err, out)
		}
	} else if err := os.Symlink(binary, filepath.Join(linkedBinDir, byspaceFileName)); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name        string
		binDir      string
		hubConfig   string
		wantCommand string
		wantCaps    config.Capabilities
	}{
		{name: "running binary", binDir: t.TempDir(), wantCommand: resolvedBinary, wantCaps: config.Capabilities{WebSearch: true}},
		{
			name: "linked CLI", binDir: linkedBinDir, wantCommand: filepath.Join(linkedBinDir, byspaceFileName),
			hubConfig: `{"version":1,"capabilities":{"vision":true,"webSearch":false}}`, wantCaps: config.Capabilities{Vision: true},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			homeDir := t.TempDir()
			if test.hubConfig != "" {
				if err := os.WriteFile(filepath.Join(homeDir, config.FileName), []byte(test.hubConfig), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			command := exec.Command(binary, "mcp-hub", "config")
			command.Env = append(os.Environ(), "BYSPACE_HOME="+homeDir, "BYSPACE_BIN_DIR="+test.binDir)
			output, err := command.Output()
			if err != nil {
				t.Fatalf("mcp-hub config: %v", err)
			}
			var entry map[string]map[string]map[string]any
			if err := json.Unmarshal(output, &entry); err != nil {
				t.Fatalf("output %q is not one JSON object: %v", output, err)
			}
			want := map[string]map[string]map[string]any{"mcpServers": {"byspace-mcp-hub": {
				"command":     test.wantCommand,
				"args":        []any{"mcp-hub", "serve"},
				"description": mcphub.Description(&config.Config{Capabilities: test.wantCaps}),
				"env":         map[string]any{"BYSPACE_HOME": homeDir},
			}}}
			if got, wantJSON := mustJSON(t, entry), mustJSON(t, want); got != wantJSON {
				t.Errorf("entry = %s, want %s", got, wantJSON)
			}
		})
	}
}

func TestMCPHubConnectEntryOmitsTheDefaultHome(t *testing.T) {
	userHome := t.TempDir()
	command := exec.Command(builtBySpace(t), "mcp-hub", "config")
	command.Env = append(withoutEnv(os.Environ(), "BYSPACE_HOME"), "HOME="+userHome, "USERPROFILE="+userHome)
	output, err := command.Output()
	if err != nil {
		t.Fatalf("mcp-hub config: %v", err)
	}
	var entry mcphub.ConnectEntry
	if err := json.Unmarshal(output, &entry); err != nil {
		t.Fatal(err)
	}
	if env := entry.MCPServers["byspace-mcp-hub"].Env; env != nil {
		t.Errorf("env = %v, want none for the default home", env)
	}
}

func withoutEnv(environ []string, name string) []string {
	out := make([]string, 0, len(environ))
	for _, entry := range environ {
		if !strings.HasPrefix(entry, name+"=") {
			out = append(out, entry)
		}
	}
	return out
}

// builtBySpaceDir holds the binary built for this test run; TestMain removes it.
var builtBySpaceDir string

var buildBySpace = sync.OnceValues(func() (string, error) {
	dir, err := os.MkdirTemp("", "byspace-mcp-hub-test-")
	if err != nil {
		return "", err
	}
	builtBySpaceDir = dir
	binary := filepath.Join(dir, byspaceFileName)
	build := exec.Command("go", "build", "-o", binary, ".")
	build.Dir = filepath.Join("..", "..")
	if output, err := build.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build byspace: %v\n%s", err, output)
	}
	return binary, nil
})

// builtBySpace builds the byspace binary once per test run.
func builtBySpace(t *testing.T) string {
	t.Helper()
	binary, err := buildBySpace()
	if err != nil {
		t.Fatal(err)
	}
	return binary
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
