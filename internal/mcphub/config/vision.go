package config

import "fmt"

// VisionAPI is the protocol a vision vendor speaks.
type VisionAPI string

const (
	VisionOpenAICompletions  VisionAPI = "openai-completions"
	VisionOpenAIResponses    VisionAPI = "openai-responses"
	VisionAnthropicMessages  VisionAPI = "anthropic-messages"
	VisionGoogleGenerativeAI VisionAPI = "google-generative-ai"
)

// VisionConfig is the vision model analyze_image asks. BaseURL, APIKey and header values may be
// $NAME environment references.
type VisionConfig struct {
	API     VisionAPI         `json:"api"`
	BaseURL string            `json:"baseUrl,omitempty"`
	APIKey  string            `json:"apiKey,omitempty"`
	Model   string            `json:"model"`
	Headers map[string]string `json:"headers,omitempty"`
}

// ResolveVision returns the vision settings with environment references resolved, or a setup
// error when no vision model is configured.
func ResolveVision(cfg *Config) (VisionConfig, error) {
	vision := cfg.Vision
	if vision.Model == "" || vision.API == "" {
		return VisionConfig{}, setupError("vision is not configured")
	}
	if !supportedVisionAPI(vision.API) {
		return VisionConfig{}, fmt.Errorf("unsupported vision api %q", vision.API)
	}
	var err error
	if vision.BaseURL, err = resolveEnv(vision.BaseURL); err != nil {
		return VisionConfig{}, fmt.Errorf("resolve vision baseUrl: %w", err)
	}
	if vision.APIKey, err = resolveEnv(vision.APIKey); err != nil {
		return VisionConfig{}, fmt.Errorf("resolve vision apiKey: %w", err)
	}
	headers := make(map[string]string, len(vision.Headers))
	for name, value := range vision.Headers {
		if headers[name], err = resolveEnv(value); err != nil {
			return VisionConfig{}, fmt.Errorf("resolve vision header %q: %w", name, err)
		}
	}
	vision.Headers = headers
	return vision, nil
}

func validateVision(vision VisionConfig) error {
	if vision.API != "" && !supportedVisionAPI(vision.API) {
		return fmt.Errorf("unsupported vision api %q", vision.API)
	}
	if vision.BaseURL != "" && !envReference.MatchString(vision.BaseURL) {
		return validateHTTPURL(vision.BaseURL, "vision baseUrl", false)
	}
	return nil
}

func supportedVisionAPI(api VisionAPI) bool {
	switch api {
	case VisionOpenAICompletions, VisionOpenAIResponses, VisionAnthropicMessages, VisionGoogleGenerativeAI:
		return true
	default:
		return false
	}
}
