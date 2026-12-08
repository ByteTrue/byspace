package mcphub

import "github.com/ByteTrue/byspace/internal/mcphub/config"

// VisionSettings is Vision's vendor as the settings page sees it: the key and the header values
// are reduced to whether they are set.
type VisionSettings struct {
	API     string                 `json:"api"`
	BaseURL string                 `json:"baseUrl"`
	Model   string                 `json:"model"`
	APIKey  SecretState            `json:"apiKey"`
	Headers map[string]SecretState `json:"headers"`
}

func visionSettingsOf(vision config.VisionConfig) VisionSettings {
	return VisionSettings{
		API:     vision.API,
		BaseURL: vision.BaseURL,
		Model:   vision.Model,
		APIKey:  SecretState{Set: vision.APIKey != ""},
		Headers: HeaderStates(vision.Headers),
	}
}

// VisionSettingsUpdate replaces Vision's protocol, base URL and model, and says what to do with
// the key and with each header. Headers is the whole header set; see applyHeaders.
type VisionSettingsUpdate struct {
	API     string                  `json:"api"`
	BaseURL string                  `json:"baseUrl"`
	Model   string                  `json:"model"`
	APIKey  SecretIntent            `json:"apiKey"`
	Headers map[string]SecretIntent `json:"headers"`
}

func (update VisionSettingsUpdate) apply(vision *config.VisionConfig) error {
	apiKey, err := applySecret(vision.APIKey, update.APIKey, "vision apiKey")
	if err != nil {
		return err
	}
	headers, err := applyHeaders(vision.Headers, update.Headers, "vision")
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
