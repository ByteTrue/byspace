package mcphub

import "github.com/ByteTrue/byspace/internal/mcphub/config"

// The video vendor's part of the settings page. It belongs to the Image capability; its key and
// header values are secrets, as for an image vendor.

// VideoSettings is the video vendor without its secrets. An empty API means no video vendor.
type VideoSettings struct {
	API string `json:"api"`
	VendorConnection
	Model     string `json:"model"`
	OutputDir string `json:"outputDir"`
}

func videoSettingsOf(video config.VideoConfig) VideoSettings {
	return VideoSettings{
		API:              video.API,
		VendorConnection: vendorConnectionOf(video.BaseURL, video.APIKey, video.Headers),
		Model:            video.Model,
		OutputDir:        video.OutputDir,
	}
}

// VideoSettingsUpdate replaces the video section; the connection follows its intents, as for an
// image vendor.
type VideoSettingsUpdate struct {
	API string `json:"api"`
	VendorConnectionUpdate
	Model     string `json:"model"`
	OutputDir string `json:"outputDir"`
}

func (update VideoSettingsUpdate) apply(video *config.VideoConfig) error {
	apiKey, headers, err := update.secrets(video.APIKey, video.Headers, "video")
	if err != nil {
		return err
	}
	*video = config.VideoConfig{
		API:       update.API,
		BaseURL:   update.BaseURL,
		APIKey:    apiKey,
		Model:     update.Model,
		OutputDir: update.OutputDir,
		Headers:   headers,
	}
	return nil
}
