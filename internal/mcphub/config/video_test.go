package config

import (
	"path/filepath"
	"strings"
	"testing"
)

// Ported from Satchel's internal/config/video_test.go.

func TestResolveVideo(t *testing.T) {
	t.Setenv("BYSPACE_MCP_HUB_TEST_VIDEO_KEY", "resolved-video-key")
	outputDir := filepath.Join(t.TempDir(), "videos")
	cfg := Default()
	cfg.Video = VideoConfig{
		API: "ark", BaseURL: "https://video.example.test/api/v3", APIKey: "$BYSPACE_MCP_HUB_TEST_VIDEO_KEY",
		Model: "video-model", OutputDir: outputDir, Headers: map[string]string{"X-Key": "header-secret"},
	}
	resolved, err := ResolveVideo(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.API != "ark" || resolved.BaseURL != "https://video.example.test/api/v3" || resolved.APIKey != "resolved-video-key" ||
		resolved.Model != "video-model" || resolved.OutputDir != outputDir || resolved.Headers["X-Key"] != "header-secret" {
		t.Fatalf("resolved video = %+v", resolved)
	}
	if cfg.Video.APIKey != "$BYSPACE_MCP_HUB_TEST_VIDEO_KEY" {
		t.Fatal("ResolveVideo mutated the stored config")
	}
}

func TestResolveVideoWithoutAModelIsASetupError(t *testing.T) {
	for name, video := range map[string]VideoConfig{
		"empty":    {},
		"no model": {API: "openai-videos"},
		"no api":   {Model: "sora-2"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := Default()
			cfg.Video = video
			_, err := ResolveVideo(cfg)
			if err == nil || !strings.Contains(err.Error(), "video is not configured") || !strings.Contains(err.Error(), "MCP Hub settings") {
				t.Fatalf("ResolveVideo error = %v", err)
			}
		})
	}
}

func TestLoadRejectsBadVideoConfig(t *testing.T) {
	for name, data := range map[string]string{
		"null video":         `{"version":1,"video":null}`,
		"api":                `{"version":1,"video":{"api":"unknown","model":"m"}}`,
		"base URL userinfo":  `{"version":1,"video":{"api":"ark","baseUrl":"https://user:secret@example.test","model":"m"}}`,
		"relative outputDir": `{"version":1,"video":{"api":"ark","model":"m","outputDir":"relative"}}`,
		"unknown field":      `{"version":1,"video":{"provider":"ark"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadImageConfig(t, data); err == nil {
				t.Fatal("Load() succeeded with invalid video config")
			}
		})
	}
}

func TestLoadAcceptsBothVideoAPIs(t *testing.T) {
	outputDir := filepath.ToSlash(filepath.Join(t.TempDir(), "videos"))
	for _, api := range []string{"openai-videos", "ark"} {
		t.Run(api, func(t *testing.T) {
			cfg, err := loadImageConfig(t, `{"version":1,"video":{"api":"`+api+`","model":"m","outputDir":"`+outputDir+`","baseUrl":"$VIDEO_BASE"}}`)
			if err != nil {
				t.Fatalf("Load() rejected %s video: %v", api, err)
			}
			if cfg.Video.API != api || cfg.Video.OutputDir != outputDir {
				t.Fatalf("video = %+v", cfg.Video)
			}
		})
	}
}
