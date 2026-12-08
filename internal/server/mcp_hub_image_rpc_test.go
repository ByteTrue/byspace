package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Image capability's sections of mcp_hub.config.get/set: image vendors and the video vendor,
// with keys and header values write-only.

type mcpHubSecretMarker struct {
	Set bool `json:"set"`
}

type mcpHubImagePayload struct {
	RequestID string `json:"requestId"`
	Config    *struct {
		Capabilities struct {
			Image bool `json:"image"`
		} `json:"capabilities"`
		Image struct {
			Default struct {
				Vendor     string `json:"vendor"`
				Model      string `json:"model"`
				Resolution string `json:"resolution"`
			} `json:"default"`
			OutputDir string `json:"outputDir"`
			Vendors   map[string]struct {
				API     string                        `json:"api"`
				BaseURL string                        `json:"baseUrl"`
				APIKey  mcpHubSecretMarker            `json:"apiKey"`
				Headers map[string]mcpHubSecretMarker `json:"headers"`
			} `json:"vendors"`
		} `json:"image"`
		Video struct {
			API       string                        `json:"api"`
			BaseURL   string                        `json:"baseUrl"`
			APIKey    mcpHubSecretMarker            `json:"apiKey"`
			Model     string                        `json:"model"`
			OutputDir string                        `json:"outputDir"`
			Headers   map[string]mcpHubSecretMarker `json:"headers"`
		} `json:"video"`
	} `json:"config"`
	ConnectEntry *string `json:"connectEntry"`
	Error        *string `json:"error"`
}

func mcpHubImageRPC(t *testing.T, srv *Server, message map[string]any) (mcpHubImagePayload, string) {
	t.Helper()
	raw, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	srv.handleSessionMessage(context.Background(), sink, raw)
	responseType := strings.TrimSuffix(message["type"].(string), ".request") + ".response"
	payload := lastSessionPayload[mcpHubImagePayload](t, sink, responseType)
	sink.mu.Lock()
	frames := strings.Join(sink.texts, "\n")
	sink.mu.Unlock()
	return payload, frames
}

func mcpHubImageFile(t *testing.T) (string, string) {
	t.Helper()
	imagesDir := filepath.Join(t.TempDir(), "images")
	videosDir := filepath.Join(t.TempDir(), "videos")
	return `{
  "version": 1,
  "capabilities": {"vision": false, "image": true, "webSearch": true},
  "web": {"vendors": ["exa-free"]},
  "image": {
    "default": {"vendor": "main", "model": "gpt-image", "resolution": "2k"},
    "outputDir": ` + jsonString(imagesDir) + `,
    "vendors": {
      "main": {"api": "openai", "baseUrl": "https://images.example.test/v1", "apiKey": "sk-image-secret", "headers": {"X-Key": "image-header-secret"}},
      "spare": {"api": "gemini"}
    }
  },
  "video": {"api": "ark", "model": "seedance", "apiKey": "ark-video-secret", "outputDir": ` + jsonString(videosDir) + `, "headers": {"X-Video": "video-header-secret"}}
}`, imagesDir
}

func jsonString(value string) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func TestMCPHubConfigGetReportsImageAndVideoWithoutSecrets(t *testing.T) {
	homeDir := t.TempDir()
	srv := newIsolatedTestServer(t, homeDir)
	file, imagesDir := mcpHubImageFile(t)
	writeMCPHubFile(t, homeDir, file)

	response, frames := mcpHubImageRPC(t, srv, map[string]any{"type": "mcp_hub.config.get.request", "requestId": "image-get"})

	if response.Error != nil || response.Config == nil {
		t.Fatalf("unexpected response: %s", frames)
	}
	for _, secret := range []string{"sk-image-secret", "image-header-secret", "ark-video-secret", "video-header-secret"} {
		if strings.Contains(frames, secret) {
			t.Fatalf("get response leaked %q: %s", secret, frames)
		}
	}
	image := response.Config.Image
	if image.Default.Vendor != "main" || image.Default.Model != "gpt-image" || image.Default.Resolution != "2K" {
		t.Fatalf("image default = %+v, want main/gpt-image/2K", image.Default)
	}
	if image.OutputDir != imagesDir {
		t.Fatalf("image outputDir = %q", image.OutputDir)
	}
	main, spare := image.Vendors["main"], image.Vendors["spare"]
	if main.API != "openai" || main.BaseURL != "https://images.example.test/v1" || !main.APIKey.Set || !main.Headers["X-Key"].Set {
		t.Fatalf("main vendor = %+v", main)
	}
	if spare.API != "gemini" || spare.APIKey.Set || len(spare.Headers) != 0 || len(image.Vendors) != 2 {
		t.Fatalf("vendors = %+v", image.Vendors)
	}
	video := response.Config.Video
	if video.API != "ark" || video.Model != "seedance" || !video.APIKey.Set || !video.Headers["X-Video"].Set {
		t.Fatalf("video = %+v", video)
	}
}

func TestMCPHubConfigGetReportsAnUnconfiguredImageSection(t *testing.T) {
	homeDir := t.TempDir()
	srv := newIsolatedTestServer(t, homeDir)

	response, frames := mcpHubImageRPC(t, srv, map[string]any{"type": "mcp_hub.config.get.request", "requestId": "image-empty"})

	if response.Error != nil || response.Config == nil {
		t.Fatalf("unexpected response: %s", frames)
	}
	image := response.Config.Image
	if image.Default.Vendor != "" || image.Default.Resolution != "auto" || image.Vendors == nil || len(image.Vendors) != 0 {
		t.Fatalf("default image section = %+v; frames %s", image, frames)
	}
	if response.Config.Video.API != "" || response.Config.Video.APIKey.Set || response.Config.Video.Headers == nil {
		t.Fatalf("default video section = %+v", response.Config.Video)
	}
}

func TestMCPHubConfigSetAddsReplacesAndRemovesImageVendors(t *testing.T) {
	homeDir := t.TempDir()
	srv := newIsolatedTestServer(t, homeDir)
	file, _ := mcpHubImageFile(t)
	writeMCPHubFile(t, homeDir, file)
	newDir := filepath.Join(t.TempDir(), "renders")

	response, frames := mcpHubImageRPC(t, srv, map[string]any{
		"type": "mcp_hub.config.set.request", "requestId": "image-set",
		"image": map[string]any{
			"default":   map[string]any{"vendor": "ark", "model": "seedream", "resolution": "4K"},
			"outputDir": newDir,
			"vendors": map[string]any{
				"main": map[string]any{
					"api": "openai", "baseUrl": "https://images.example.test/v1",
					"apiKey":  map[string]any{"action": "keep"},
					"headers": map[string]any{"X-Key": map[string]any{"action": "keep"}, "X-Org": map[string]any{"action": "replace", "value": "org-header-secret"}},
				},
				"ark": map[string]any{
					"api": "ark", "baseUrl": "",
					"apiKey":  map[string]any{"action": "replace", "value": "ark-image-secret"},
					"headers": map[string]any{},
				},
			},
		},
	})

	if response.Error != nil || response.Config == nil {
		t.Fatalf("unexpected response: %s", frames)
	}
	for _, secret := range []string{"ark-image-secret", "org-header-secret", "sk-image-secret"} {
		if strings.Contains(frames, secret) {
			t.Fatalf("set response leaked %q: %s", secret, frames)
		}
	}
	if _, ok := response.Config.Image.Vendors["spare"]; ok || !response.Config.Image.Vendors["ark"].APIKey.Set {
		t.Fatalf("response vendors = %+v", response.Config.Image.Vendors)
	}
	saved := readMCPHubFile(t, homeDir).Image
	if saved.Default.Vendor != "ark" || saved.Default.Model != "seedream" || saved.Default.Resolution != "4K" || saved.OutputDir != newDir {
		t.Fatalf("saved image = %+v", saved)
	}
	main := saved.Vendors["main"]
	if main.APIKey != "sk-image-secret" || main.Headers["X-Key"] != "image-header-secret" || main.Headers["X-Org"] != "org-header-secret" {
		t.Fatalf("keep/replace on main = %+v", main)
	}
	if saved.Vendors["ark"].APIKey != "ark-image-secret" || saved.Vendors["ark"].API != "ark" {
		t.Fatalf("added vendor = %+v", saved.Vendors["ark"])
	}
	if _, ok := saved.Vendors["spare"]; ok {
		t.Fatal("a vendor left out of the save must be removed")
	}

	response, frames = mcpHubImageRPC(t, srv, map[string]any{
		"type": "mcp_hub.config.set.request", "requestId": "image-clear",
		"image": map[string]any{
			"default":   map[string]any{"vendor": "main", "model": "gpt-image", "resolution": "auto"},
			"outputDir": "",
			"vendors": map[string]any{
				"main": map[string]any{
					"api": "openai", "baseUrl": "",
					"apiKey":  map[string]any{"action": "clear"},
					"headers": map[string]any{"X-Org": map[string]any{"action": "keep"}},
				},
			},
		},
	})
	if response.Error != nil {
		t.Fatalf("unexpected response: %s", frames)
	}
	saved = readMCPHubFile(t, homeDir).Image
	main = saved.Vendors["main"]
	if main.APIKey != "" || main.BaseURL != "" || len(saved.Vendors) != 1 || saved.OutputDir != "" {
		t.Fatalf("image after clearing = %+v", saved)
	}
	if _, ok := main.Headers["X-Key"]; ok || main.Headers["X-Org"] != "org-header-secret" {
		t.Fatalf("headers after the save = %v, want X-Key removed and X-Org kept", main.Headers)
	}
}

func TestMCPHubConfigSetRejectsAnImageDefaultThatNamesNoConfiguredVendor(t *testing.T) {
	for name, image := range map[string]map[string]any{
		"unknown vendor": {
			"default":   map[string]any{"vendor": "missing", "model": "m", "resolution": "auto"},
			"outputDir": "",
			"vendors":   map[string]any{"main": map[string]any{"api": "openai", "baseUrl": "", "apiKey": map[string]any{"action": "keep"}, "headers": map[string]any{}}},
		},
		"no default": {
			"default":   map[string]any{"vendor": "", "model": "", "resolution": "auto"},
			"outputDir": "",
			"vendors":   map[string]any{"main": map[string]any{"api": "openai", "baseUrl": "", "apiKey": map[string]any{"action": "keep"}, "headers": map[string]any{}}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			homeDir := t.TempDir()
			srv := newIsolatedTestServer(t, homeDir)
			response, frames := mcpHubImageRPC(t, srv, map[string]any{
				"type": "mcp_hub.config.set.request", "requestId": "image-bad-default", "image": image,
			})
			if response.Error == nil || !strings.Contains(*response.Error, "default image vendor") {
				t.Fatalf("set = %s", frames)
			}
			if _, err := os.Stat(filepath.Join(homeDir, "mcp-hub.json")); !os.IsNotExist(err) {
				t.Fatalf("a refused save was written: %v", err)
			}
		})
	}
}

func TestMCPHubConfigSetRejectsRelativeOutputDirectories(t *testing.T) {
	for name, section := range map[string]map[string]any{
		"image": {"image": map[string]any{
			"default": map[string]any{"vendor": "", "model": "", "resolution": "auto"}, "outputDir": "renders", "vendors": map[string]any{},
		}},
		"video": {"video": map[string]any{
			"api": "ark", "baseUrl": "", "apiKey": map[string]any{"action": "keep"}, "model": "seedance", "outputDir": "clips", "headers": map[string]any{},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			homeDir := t.TempDir()
			srv := newIsolatedTestServer(t, homeDir)
			message := map[string]any{"type": "mcp_hub.config.set.request", "requestId": "relative"}
			for key, value := range section {
				message[key] = value
			}
			response, frames := mcpHubImageRPC(t, srv, message)
			if response.Error == nil || !strings.Contains(*response.Error, "outputDir must be an absolute path") {
				t.Fatalf("set = %s", frames)
			}
		})
	}
}

func TestMCPHubConfigSetKeepsReplacesAndClearsTheVideoVendor(t *testing.T) {
	homeDir := t.TempDir()
	srv := newIsolatedTestServer(t, homeDir)
	file, _ := mcpHubImageFile(t)
	writeMCPHubFile(t, homeDir, file)
	clipsDir := filepath.Join(t.TempDir(), "clips")

	response, frames := mcpHubImageRPC(t, srv, map[string]any{
		"type": "mcp_hub.config.set.request", "requestId": "video-set",
		"video": map[string]any{
			"api": "openai-videos", "baseUrl": "https://videos.example.test/v1",
			"apiKey": map[string]any{"action": "keep"}, "model": "sora-2", "outputDir": clipsDir,
			"headers": map[string]any{"X-Video": map[string]any{"action": "replace", "value": "new-video-header"}},
		},
	})
	if response.Error != nil || response.Config == nil || strings.Contains(frames, "new-video-header") {
		t.Fatalf("unexpected response: %s", frames)
	}
	saved := readMCPHubFile(t, homeDir)
	if saved.Video.API != "openai-videos" || saved.Video.APIKey != "ark-video-secret" || saved.Video.Model != "sora-2" ||
		saved.Video.OutputDir != clipsDir || saved.Video.BaseURL != "https://videos.example.test/v1" || saved.Video.Headers["X-Video"] != "new-video-header" {
		t.Fatalf("saved video = %+v", saved.Video)
	}
	if saved.Image.Vendors["main"].APIKey != "sk-image-secret" {
		t.Fatal("a save without the image section must keep it")
	}

	response, frames = mcpHubImageRPC(t, srv, map[string]any{
		"type": "mcp_hub.config.set.request", "requestId": "video-clear",
		"video": map[string]any{
			"api": "openai-videos", "baseUrl": "", "apiKey": map[string]any{"action": "clear"}, "model": "sora-2", "outputDir": "", "headers": map[string]any{},
		},
	})
	if response.Error != nil || response.Config.Video.APIKey.Set {
		t.Fatalf("clear = %s", frames)
	}
	saved = readMCPHubFile(t, homeDir)
	if saved.Video.APIKey != "" || len(saved.Video.Headers) != 0 {
		t.Fatalf("video after clearing = %+v", saved.Video)
	}
}

func TestMCPHubConnectEntryDescriptionFollowsTheImageSwitch(t *testing.T) {
	homeDir := t.TempDir()
	srv := newIsolatedTestServer(t, homeDir)

	on, frames := mcpHubImageRPC(t, srv, map[string]any{
		"type": "mcp_hub.config.set.request", "requestId": "image-on", "capabilities": map[string]any{"image": true},
	})
	if on.Error != nil || !on.Config.Capabilities.Image {
		t.Fatalf("switching Image on = %s", frames)
	}
	if description := mcpHubEntry(t, mcpHubConfigPayload{ConnectEntry: on.ConnectEntry}).Description; !strings.Contains(description, "Image: generate images.") {
		t.Fatalf("description with Image on = %q", description)
	}
	withVideo, frames := mcpHubImageRPC(t, srv, map[string]any{
		"type": "mcp_hub.config.set.request", "requestId": "video-vendor",
		"video": map[string]any{
			"api": "ark", "baseUrl": "", "apiKey": map[string]any{"action": "keep"}, "model": "seedance", "outputDir": "", "headers": map[string]any{},
		},
	})
	if withVideo.Error != nil {
		t.Fatalf("choosing a video vendor = %s", frames)
	}
	if description := mcpHubEntry(t, mcpHubConfigPayload{ConnectEntry: withVideo.ConnectEntry}).Description; !strings.Contains(description, "Image: generate images and videos.") {
		t.Fatalf("description with a video vendor = %q", description)
	}
	off, frames := mcpHubImageRPC(t, srv, map[string]any{
		"type": "mcp_hub.config.set.request", "requestId": "image-off", "capabilities": map[string]any{"image": false},
	})
	if off.Error != nil {
		t.Fatalf("switching Image off = %s", frames)
	}
	if description := mcpHubEntry(t, mcpHubConfigPayload{ConnectEntry: off.ConnectEntry}).Description; strings.Contains(description, "Image") {
		t.Fatalf("description with Image off = %q", description)
	}
}
