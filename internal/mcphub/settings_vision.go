package mcphub

import "github.com/ByteTrue/byspace/internal/mcphub/config"

// VisionSettings is Vision's vendor as the settings page sees it.
type VisionSettings struct {
	API config.VisionAPI `json:"api"`
	VendorConnection
	Model string `json:"model"`
}

func visionSettingsOf(vision config.VisionConfig) VisionSettings {
	return VisionSettings{
		API:              vision.API,
		VendorConnection: vendorConnectionOf(vision.BaseURL, vision.APIKey, vision.Headers),
		Model:            vision.Model,
	}
}

// VisionSettingsUpdate replaces Vision's protocol, connection and model.
type VisionSettingsUpdate struct {
	API config.VisionAPI `json:"api"`
	VendorConnectionUpdate
	Model string `json:"model"`
}

func (update VisionSettingsUpdate) apply(vision *config.VisionConfig) error {
	apiKey, headers, err := update.secrets(vision.APIKey, vision.Headers, "vision")
	if err != nil {
		return err
	}
	*vision = config.VisionConfig{
		API:     update.API,
		BaseURL: update.BaseURL,
		APIKey:  apiKey,
		Model:   update.Model,
		Headers: headers,
	}
	return nil
}
