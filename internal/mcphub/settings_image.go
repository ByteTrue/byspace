package mcphub

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/ByteTrue/byspace/internal/mcphub/config"
)

// The Image capability's part of the settings page: image vendors with the default vendor, model
// and resolution, the video vendor, and their output directories. Keys and header values are
// secrets: the page sees only whether each one is set. Header values count as secrets because
// vendors that authenticate with a custom header carry the key there.

// ImageSettings is the image section as the settings page sees it.
type ImageSettings struct {
	Default   ImageDefaultSettings           `json:"default"`
	OutputDir string                         `json:"outputDir"`
	Vendors   map[string]ImageVendorSettings `json:"vendors"`
}

// ImageDefaultSettings is the default image route. Resolution is always one of 1K, 2K, 4K or
// auto; an unset resolution reads as auto.
type ImageDefaultSettings struct {
	Vendor     string `json:"vendor"`
	Model      string `json:"model"`
	Resolution string `json:"resolution"`
}

// ImageVendorSettings is one named image vendor without its secrets.
type ImageVendorSettings struct {
	API     string                 `json:"api"`
	BaseURL string                 `json:"baseUrl"`
	APIKey  SecretState            `json:"apiKey"`
	Headers map[string]SecretState `json:"headers"`
}

// VideoSettings is the video vendor without its secrets. An empty API means no video vendor.
type VideoSettings struct {
	API       string                 `json:"api"`
	BaseURL   string                 `json:"baseUrl"`
	APIKey    SecretState            `json:"apiKey"`
	Model     string                 `json:"model"`
	OutputDir string                 `json:"outputDir"`
	Headers   map[string]SecretState `json:"headers"`
}

func imageSettingsOf(image config.ImageConfig) ImageSettings {
	vendors := make(map[string]ImageVendorSettings, len(image.Vendors))
	for name, vendor := range image.Vendors {
		vendors[name] = ImageVendorSettings{
			API:     vendor.API,
			BaseURL: vendor.BaseURL,
			APIKey:  SecretState{Set: vendor.APIKey != ""},
			Headers: headersStateOf(vendor.Headers),
		}
	}
	return ImageSettings{
		Default: ImageDefaultSettings{
			Vendor:     image.Default.Vendor,
			Model:      image.Default.Model,
			Resolution: canonicalResolution(image.Default.Resolution),
		},
		OutputDir: image.OutputDir,
		Vendors:   vendors,
	}
}

func videoSettingsOf(video config.VideoConfig) VideoSettings {
	return VideoSettings{
		API:       video.API,
		BaseURL:   video.BaseURL,
		APIKey:    SecretState{Set: video.APIKey != ""},
		Model:     video.Model,
		OutputDir: video.OutputDir,
		Headers:   headersStateOf(video.Headers),
	}
}

// headersStateOf reduces custom headers to whether each one has a value.
func headersStateOf(headers map[string]string) map[string]SecretState {
	states := make(map[string]SecretState, len(headers))
	for name, value := range headers {
		states[name] = SecretState{Set: value != ""}
	}
	return states
}

// canonicalResolution spells a stored resolution the way the settings page offers it; the
// config accepts the tiers in any case.
func canonicalResolution(resolution string) string {
	for _, tier := range []string{"1K", "2K", "4K"} {
		if strings.EqualFold(resolution, tier) {
			return tier
		}
	}
	return "auto"
}

// ImageSettingsUpdate replaces the image section. Vendors is the whole set of image vendors: a
// vendor left out is removed with its key. The default must name one of them.
type ImageSettingsUpdate struct {
	Default   ImageDefaultSettings         `json:"default"`
	OutputDir string                       `json:"outputDir"`
	Vendors   map[string]ImageVendorUpdate `json:"vendors"`
}

// ImageVendorUpdate is one image vendor in a save. Headers is the whole set of custom headers;
// a header left out is removed, and "keep" keeps a stored header's value.
type ImageVendorUpdate struct {
	API     string                  `json:"api"`
	BaseURL string                  `json:"baseUrl"`
	APIKey  SecretIntent            `json:"apiKey"`
	Headers map[string]SecretIntent `json:"headers"`
}

// VideoSettingsUpdate replaces the video section; secrets follow their intents, and Headers is
// the whole set of custom headers, as for an image vendor.
type VideoSettingsUpdate struct {
	API       string                  `json:"api"`
	BaseURL   string                  `json:"baseUrl"`
	APIKey    SecretIntent            `json:"apiKey"`
	Model     string                  `json:"model"`
	OutputDir string                  `json:"outputDir"`
	Headers   map[string]SecretIntent `json:"headers"`
}

func (update ImageSettingsUpdate) apply(image *config.ImageConfig) error {
	selection := update.Default
	if _, ok := update.Vendors[selection.Vendor]; selection.Vendor != "" && !ok {
		return fmt.Errorf("the default image vendor %q is not one of the image vendors", selection.Vendor)
	}
	if selection.Vendor == "" && len(update.Vendors) > 0 {
		return fmt.Errorf("choose the default image vendor")
	}
	vendors := make(map[string]config.ImageVendor, len(update.Vendors))
	for _, name := range sortedKeys(update.Vendors) {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("an image vendor needs a name")
		}
		vendorUpdate := update.Vendors[name]
		current := image.Vendors[name]
		apiKey, err := applySecret(current.APIKey, vendorUpdate.APIKey, "image vendor "+name+" apiKey")
		if err != nil {
			return err
		}
		headers, err := applyHeaderIntents(current.Headers, vendorUpdate.Headers, "image vendor "+name)
		if err != nil {
			return err
		}
		vendors[name] = config.ImageVendor{API: vendorUpdate.API, BaseURL: vendorUpdate.BaseURL, APIKey: apiKey, Headers: headers}
	}
	resolution := selection.Resolution
	if resolution == "auto" {
		resolution = ""
	}
	*image = config.ImageConfig{
		Default:   config.ImageDefault{Vendor: selection.Vendor, Model: selection.Model, Resolution: resolution},
		OutputDir: update.OutputDir,
		Vendors:   vendors,
	}
	return nil
}

func (update VideoSettingsUpdate) apply(video *config.VideoConfig) error {
	apiKey, err := applySecret(video.APIKey, update.APIKey, "video apiKey")
	if err != nil {
		return err
	}
	headers, err := applyHeaderIntents(video.Headers, update.Headers, "video")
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

// headerName is an HTTP header field name (RFC 9110's token).
var headerName = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

// applyHeaderIntents builds the custom headers a save asks for from the stored ones: the intents
// name every header to keep, and a header they leave out is removed.
func applyHeaderIntents(current map[string]string, intents map[string]SecretIntent, owner string) (map[string]string, error) {
	if len(intents) == 0 {
		return nil, nil
	}
	headers := make(map[string]string, len(intents))
	for _, name := range sortedKeys(intents) {
		if !headerName.MatchString(name) {
			return nil, fmt.Errorf("%s: %q is not a valid header name", owner, name)
		}
		value, err := applySecret(current[name], intents[name], owner+" header "+name)
		if err != nil {
			return nil, err
		}
		if value != "" {
			headers[name] = value
		}
	}
	if len(headers) == 0 {
		return nil, nil
	}
	return headers, nil
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
