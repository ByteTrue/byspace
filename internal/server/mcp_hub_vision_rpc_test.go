package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/mcphub"
	"github.com/ByteTrue/byspace/internal/mcphub/config"
)

// mcpHubVisionPayload is the Vision part of mcp_hub.config.get.response and
// mcp_hub.config.set.response.
type mcpHubVisionPayload struct {
	Config *struct {
		Capabilities struct {
			Vision bool `json:"vision"`
		} `json:"capabilities"`
		Vision struct {
			API     string `json:"api"`
			BaseURL string `json:"baseUrl"`
			Model   string `json:"model"`
			APIKey  struct {
				Set bool `json:"set"`
			} `json:"apiKey"`
			Headers map[string]struct {
				Set bool `json:"set"`
			} `json:"headers"`
		} `json:"vision"`
	} `json:"config"`
	ConnectEntry *string `json:"connectEntry"`
	Error        *string `json:"error"`
}

func mcpHubVisionRPC(t *testing.T, srv *Server, message map[string]any) (mcpHubVisionPayload, string) {
	t.Helper()
	raw, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	srv.handleSessionMessage(context.Background(), sink, raw)
	responseType := strings.TrimSuffix(message["type"].(string), ".request") + ".response"
	payload := lastSessionPayload[mcpHubVisionPayload](t, sink, responseType)
	sink.mu.Lock()
	frames := strings.Join(sink.texts, "\n")
	sink.mu.Unlock()
	return payload, frames
}

const mcpHubFileWithVision = `{
  "version": 1,
  "capabilities": {"vision": true, "image": false, "webSearch": true},
  "web": {"vendors": ["exa-free"]},
  "vision": {
    "api": "anthropic-messages",
    "baseUrl": "https://vision.example.test/v1",
    "apiKey": "sk-vision-secret",
    "model": "claude-vision",
    "headers": {"X-Api-Key": "header-secret", "X-Title": "byspace-title-value"}
  }
}`

func TestMCPHubConfigGetReportsVisionWithSecretsOnlyAsSetMarkers(t *testing.T) {
	homeDir := t.TempDir()
	srv := newIsolatedTestServer(t, homeDir)
	writeMCPHubFile(t, homeDir, mcpHubFileWithVision)

	response, frames := mcpHubVisionRPC(t, srv, map[string]any{"type": "mcp_hub.config.get.request", "requestId": "vision-get"})

	if response.Error != nil || response.Config == nil {
		t.Fatalf("unexpected response: %s", frames)
	}
	for _, secret := range []string{"sk-vision-secret", "header-secret", "byspace-title-value"} {
		if strings.Contains(frames, secret) {
			t.Fatalf("get response leaked %q: %s", secret, frames)
		}
	}
	vision := response.Config.Vision
	if vision.API != "anthropic-messages" || vision.BaseURL != "https://vision.example.test/v1" || vision.Model != "claude-vision" {
		t.Fatalf("vision = %+v", vision)
	}
	if !vision.APIKey.Set {
		t.Fatal("the vision apiKey should be reported as set")
	}
	if len(vision.Headers) != 2 || !vision.Headers["X-Api-Key"].Set || !vision.Headers["X-Title"].Set {
		t.Fatalf("vision headers = %+v, want both names marked set", vision.Headers)
	}
}

func TestMCPHubConfigGetReportsAnEmptyVisionSectionByDefault(t *testing.T) {
	homeDir := t.TempDir()
	srv := newIsolatedTestServer(t, homeDir)

	response, frames := mcpHubVisionRPC(t, srv, map[string]any{"type": "mcp_hub.config.get.request", "requestId": "vision-default"})

	if response.Error != nil || response.Config == nil {
		t.Fatalf("unexpected response: %s", frames)
	}
	vision := response.Config.Vision
	if vision.API != "" || vision.Model != "" || vision.APIKey.Set || vision.Headers == nil || len(vision.Headers) != 0 {
		t.Fatalf("default vision = %+v (frames %s)", vision, frames)
	}
}

func TestMCPHubConfigSetWritesVisionAndSwitchesItOn(t *testing.T) {
	homeDir := t.TempDir()
	srv := newIsolatedTestServer(t, homeDir)

	response, frames := mcpHubVisionRPC(t, srv, map[string]any{
		"type": "mcp_hub.config.set.request", "requestId": "vision-set",
		"capabilities": map[string]any{"vision": true},
		"vision": map[string]any{
			"api":     "google-generative-ai",
			"baseUrl": "https://gemini.example.test",
			"model":   "gemini-vision",
			"apiKey":  map[string]any{"action": "replace", "value": "gm-new-secret"},
			"headers": map[string]any{"X-Goog-Project": map[string]any{"action": "replace", "value": "proj-secret"}},
		},
	})

	if response.Error != nil || response.Config == nil {
		t.Fatalf("unexpected response: %s", frames)
	}
	for _, secret := range []string{"gm-new-secret", "proj-secret"} {
		if strings.Contains(frames, secret) {
			t.Fatalf("set response echoed %q: %s", secret, frames)
		}
	}
	if !response.Config.Capabilities.Vision || !response.Config.Vision.APIKey.Set || !response.Config.Vision.Headers["X-Goog-Project"].Set {
		t.Fatalf("set response = %s", frames)
	}
	if response.ConnectEntry == nil || !strings.Contains(*response.ConnectEntry, "Vision") {
		t.Fatalf("the connect entry's description should name Vision once it is on: %s", frames)
	}
	saved := readMCPHubFile(t, homeDir).Vision
	if saved.API != "google-generative-ai" || saved.BaseURL != "https://gemini.example.test" || saved.Model != "gemini-vision" ||
		saved.APIKey != "gm-new-secret" || len(saved.Headers) != 1 || saved.Headers["X-Goog-Project"] != "proj-secret" {
		t.Fatalf("saved vision = %+v", saved)
	}
}

func TestMCPHubConfigSetKeepsReplacesAndClearsVisionSecrets(t *testing.T) {
	homeDir := t.TempDir()
	srv := newIsolatedTestServer(t, homeDir)
	writeMCPHubFile(t, homeDir, mcpHubFileWithVision)

	response, frames := mcpHubVisionRPC(t, srv, map[string]any{
		"type": "mcp_hub.config.set.request", "requestId": "vision-keep",
		"vision": map[string]any{
			"api":     "openai-completions",
			"baseUrl": "",
			"model":   "gpt-vision",
			"apiKey":  map[string]any{"action": "keep"},
			// X-Title is left out, so it goes; X-Api-Key keeps its value; X-New is added.
			"headers": map[string]any{
				"X-Api-Key": map[string]any{"action": "keep"},
				"X-New":     map[string]any{"action": "replace", "value": "new-header"},
			},
		},
	})
	if response.Error != nil {
		t.Fatalf("unexpected response: %s", frames)
	}
	saved := readMCPHubFile(t, homeDir).Vision
	if saved.APIKey != "sk-vision-secret" || saved.API != "openai-completions" || saved.Model != "gpt-vision" || saved.BaseURL != "" {
		t.Fatalf("saved vision after keep = %+v", saved)
	}
	if len(saved.Headers) != 2 || saved.Headers["X-Api-Key"] != "header-secret" || saved.Headers["X-New"] != "new-header" {
		t.Fatalf("saved headers after keep = %v", saved.Headers)
	}
	if !readMCPHubFile(t, homeDir).Capabilities.Vision {
		t.Fatal("a set without capabilities must keep Vision's switch")
	}

	response, frames = mcpHubVisionRPC(t, srv, map[string]any{
		"type": "mcp_hub.config.set.request", "requestId": "vision-clear",
		"vision": map[string]any{
			"api": "openai-completions", "baseUrl": "", "model": "gpt-vision",
			"apiKey":  map[string]any{"action": "clear"},
			"headers": map[string]any{"X-Api-Key": map[string]any{"action": "clear"}, "X-New": map[string]any{"action": "keep"}},
		},
	})
	if response.Error != nil || response.Config.Vision.APIKey.Set {
		t.Fatalf("clear did not unset the vision apiKey: %s", frames)
	}
	if _, ok := response.Config.Vision.Headers["X-Api-Key"]; ok {
		t.Fatalf("a cleared header must leave the view: %s", frames)
	}
	saved = readMCPHubFile(t, homeDir).Vision
	if saved.APIKey != "" || len(saved.Headers) != 1 || saved.Headers["X-New"] != "new-header" {
		t.Fatalf("saved vision after clear = %+v", saved)
	}
}

func TestMCPHubConfigSetRejectsAnInvalidVisionChangeWithoutWriting(t *testing.T) {
	for name, tc := range map[string]struct {
		vision map[string]any
		want   string
	}{
		"unsupported api": {
			vision: map[string]any{"api": "openai-images", "baseUrl": "", "model": "m", "apiKey": map[string]any{"action": "keep"}, "headers": map[string]any{}},
			want:   "unsupported vision api",
		},
		"base URL with a query": {
			vision: map[string]any{"api": "openai-responses", "baseUrl": "https://vision.example.test/?key=1", "model": "m", "apiKey": map[string]any{"action": "keep"}, "headers": map[string]any{}},
			want:   "vision baseUrl",
		},
		"keep on a header that is not stored": {
			vision: map[string]any{"api": "openai-responses", "baseUrl": "", "model": "m", "apiKey": map[string]any{"action": "keep"}, "headers": map[string]any{"X-Missing": map[string]any{"action": "keep"}}},
			want:   "X-Missing",
		},
		"header name with a colon": {
			vision: map[string]any{"api": "openai-responses", "baseUrl": "", "model": "m", "apiKey": map[string]any{"action": "keep"}, "headers": map[string]any{"X-Bad:": map[string]any{"action": "replace", "value": "v"}}},
			want:   "invalid header name",
		},
		"replace without a value": {
			vision: map[string]any{"api": "openai-responses", "baseUrl": "", "model": "m", "apiKey": map[string]any{"action": "replace"}, "headers": map[string]any{}},
			want:   "vision apiKey",
		},
	} {
		t.Run(name, func(t *testing.T) {
			homeDir := t.TempDir()
			srv := newIsolatedTestServer(t, homeDir)

			response, frames := mcpHubVisionRPC(t, srv, map[string]any{
				"type": "mcp_hub.config.set.request", "requestId": "vision-invalid", "vision": tc.vision,
			})
			if response.Error == nil || *response.Error != "settings_rejected" || strings.Contains(frames, tc.want) {
				t.Fatalf("response = %s, want settings_rejected without the detail", frames)
			}
			if _, err := os.Stat(filepath.Join(homeDir, "mcp-hub.json")); !os.IsNotExist(err) {
				t.Fatalf("an invalid change was written: %v", err)
			}
			// The detail the daemon logs names what was wrong.
			var update mcphub.SettingsUpdate
			if err := json.Unmarshal([]byte(mustJSON(t, map[string]any{"vision": tc.vision})), &update); err != nil {
				t.Fatal(err)
			}
			if _, err := config.Update(homeDir, update.Apply); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("detail = %v, want one naming %q", err, tc.want)
			}
		})
	}
}
