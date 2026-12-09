package config

import (
	"errors"
	"fmt"
	"path/filepath"
)

// Adapted from Satchel's internal/config/config.go video section.

// VideoConfig is the Image capability's video vendor: the protocol it speaks (openai-videos or
// ark), its model, and the directory generated videos land in when the agent gives no path.
// BaseURL, APIKey and header values may be $NAME environment references.
type VideoConfig struct {
	API       string            `json:"api"`
	BaseURL   string            `json:"baseUrl,omitempty"`
	APIKey    string            `json:"apiKey,omitempty"`
	Model     string            `json:"model"`
	OutputDir string            `json:"outputDir,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
}

// Configured reports whether a video vendor and model are chosen.
func (video VideoConfig) Configured() bool {
	return video.API != "" && video.Model != ""
}

// ResolveVideo returns the video settings with environment references resolved, or the setup
// error when no video vendor and model are configured.
func ResolveVideo(cfg *Config) (VideoConfig, error) {
	if cfg == nil || !cfg.Video.Configured() {
		return VideoConfig{}, setupError("video is not configured")
	}
	video := cfg.Video
	if err := validateVideo(video); err != nil {
		return VideoConfig{}, err
	}
	var err error
	if video.BaseURL, err = resolveEnv(video.BaseURL); err != nil {
		return VideoConfig{}, fmt.Errorf("resolve video baseUrl: %w", err)
	}
	if video.APIKey, err = resolveEnv(video.APIKey); err != nil {
		return VideoConfig{}, fmt.Errorf("resolve video apiKey: %w", err)
	}
	headers := make(map[string]string, len(video.Headers))
	for name, value := range video.Headers {
		if headers[name], err = resolveEnv(value); err != nil {
			return VideoConfig{}, fmt.Errorf("resolve video header %q: %w", name, err)
		}
	}
	video.Headers = headers
	return video, nil
}

func validateVideo(video VideoConfig) error {
	if video.OutputDir != "" && !filepath.IsAbs(video.OutputDir) {
		return errors.New("video outputDir must be an absolute path")
	}
	if video.API != "" && !supportedVideoAPI(video.API) {
		return fmt.Errorf("unsupported video api %q", video.API)
	}
	if video.BaseURL != "" && !envReference.MatchString(video.BaseURL) {
		return validateHTTPURL(video.BaseURL, "video baseUrl", false)
	}
	return nil
}

func supportedVideoAPI(api string) bool {
	return api == "openai-videos" || api == "ark"
}
