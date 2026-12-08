package mcphub

import (
	"fmt"

	"github.com/ByteTrue/byspace/internal/mcphub/config"
)

// Settings is the Hub configuration as BySpace's MCP Hub settings page sees it. It mirrors the
// config file's shape, except that every secret is reduced to whether it is set: the page can
// replace or clear a key but never read it back.
type Settings struct {
	Capabilities config.Capabilities `json:"capabilities"`
	Web          WebSettings         `json:"web"`
	Vision       VisionSettings      `json:"vision"`
	Image        ImageSettings       `json:"image"`
	Video        VideoSettings       `json:"video"`
}

// WebSettings is Web search's vendor chain, per-vendor keys and base URLs, and the web fetch
// proxy. The proxy counts as a secret because its URL may carry credentials.
type WebSettings struct {
	Vendors  []string               `json:"vendors"`
	APIKeys  map[string]SecretState `json:"apiKeys"`
	BaseURLs map[string]string      `json:"baseUrls"`
	Proxy    SecretState            `json:"proxy"`
}

// SecretState says whether a secret has a value, without the value.
type SecretState struct {
	Set bool `json:"set"`
}

// SettingsOf projects a configuration onto what the settings page may see.
func SettingsOf(cfg *config.Config) Settings {
	apiKeys := make(map[string]SecretState, len(cfg.Web.APIKeys))
	for vendor, key := range cfg.Web.APIKeys {
		apiKeys[vendor] = SecretState{Set: key != ""}
	}
	baseURLs := make(map[string]string, len(cfg.Web.BaseURLs))
	for vendor, baseURL := range cfg.Web.BaseURLs {
		baseURLs[vendor] = baseURL
	}
	vendors := append([]string{}, cfg.Web.Vendors...)
	return Settings{
		Capabilities: cfg.Capabilities,
		Web: WebSettings{
			Vendors:  vendors,
			APIKeys:  apiKeys,
			BaseURLs: baseURLs,
			Proxy:    SecretState{Set: cfg.Web.Proxy != ""},
		},
		Vision: visionSettingsOf(cfg.Vision),
		Image:  imageSettingsOf(cfg.Image),
		Video:  videoSettingsOf(cfg.Video),
	}
}

// SettingsUpdate is a save from the settings page. A section left out stays as it is, secrets
// included, so a page that edits only some sections can't drop the others.
type SettingsUpdate struct {
	Capabilities *CapabilitiesUpdate   `json:"capabilities,omitempty"`
	Web          *WebSettingsUpdate    `json:"web,omitempty"`
	Vision       *VisionSettingsUpdate `json:"vision,omitempty"`
	Image        *ImageSettingsUpdate  `json:"image,omitempty"`
	Video        *VideoSettingsUpdate  `json:"video,omitempty"`
}

// CapabilitiesUpdate switches capabilities; a switch left out keeps its value.
type CapabilitiesUpdate struct {
	Vision    *bool `json:"vision,omitempty"`
	Image     *bool `json:"image,omitempty"`
	WebSearch *bool `json:"webSearch,omitempty"`
}

// WebSettingsUpdate replaces the vendor chain and base URLs, and says per secret what to do with
// it. A vendor without an apiKeys entry keeps its key, even when it left the chain.
type WebSettingsUpdate struct {
	Vendors  []string                `json:"vendors"`
	APIKeys  map[string]SecretIntent `json:"apiKeys"`
	BaseURLs map[string]string       `json:"baseUrls"`
	Proxy    SecretIntent            `json:"proxy"`
}

// SecretAction is what a save does to one secret.
type SecretAction string

const (
	// SecretKeep keeps the stored value.
	SecretKeep SecretAction = "keep"
	// SecretReplace replaces the stored value with the intent's Value.
	SecretReplace SecretAction = "replace"
	// SecretClear removes the stored value.
	SecretClear SecretAction = "clear"
)

// SecretIntent is what a save does to one secret: keep its value, replace it with Value, or clear
// it.
type SecretIntent struct {
	Action SecretAction `json:"action"`
	Value  string       `json:"value,omitempty"`
}

// Apply writes the update into cfg.
func (update SettingsUpdate) Apply(cfg *config.Config) error {
	if caps := update.Capabilities; caps != nil {
		applySwitch(&cfg.Capabilities.Vision, caps.Vision)
		applySwitch(&cfg.Capabilities.Image, caps.Image)
		applySwitch(&cfg.Capabilities.WebSearch, caps.WebSearch)
	}
	if web := update.Web; web != nil {
		cfg.Web.Vendors = append([]string{}, web.Vendors...)
		cfg.Web.BaseURLs = make(map[string]string, len(web.BaseURLs))
		for vendor, baseURL := range web.BaseURLs {
			if baseURL != "" {
				cfg.Web.BaseURLs[vendor] = baseURL
			}
		}
		if cfg.Web.APIKeys == nil {
			cfg.Web.APIKeys = make(map[string]string)
		}
		for vendor, intent := range web.APIKeys {
			key, err := applySecret(cfg.Web.APIKeys[vendor], intent, "web search vendor "+vendor+" apiKey")
			if err != nil {
				return err
			}
			if key == "" {
				delete(cfg.Web.APIKeys, vendor)
			} else {
				cfg.Web.APIKeys[vendor] = key
			}
		}
		proxy, err := applySecret(cfg.Web.Proxy, web.Proxy, "web proxy")
		if err != nil {
			return err
		}
		cfg.Web.Proxy = proxy
	}
	if vision := update.Vision; vision != nil {
		if err := vision.apply(&cfg.Vision); err != nil {
			return err
		}
	}
	if update.Image != nil {
		if err := update.Image.apply(&cfg.Image); err != nil {
			return err
		}
	}
	if update.Video != nil {
		if err := update.Video.apply(&cfg.Video); err != nil {
			return err
		}
	}
	return nil
}

func applySwitch(target *bool, value *bool) {
	if value != nil {
		*target = *value
	}
}

func applySecret(current string, intent SecretIntent, label string) (string, error) {
	switch intent.Action {
	case SecretKeep:
		return current, nil
	case SecretClear:
		return "", nil
	case SecretReplace:
		if intent.Value == "" {
			return "", fmt.Errorf("%s: replace needs a value; clear it instead", label)
		}
		return intent.Value, nil
	default:
		return "", fmt.Errorf("%s: unknown secret action %q", label, intent.Action)
	}
}
