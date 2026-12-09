package mcphub

import (
	"fmt"
	"sort"
	"strings"

	"github.com/ByteTrue/byspace/internal/mcphub/config"
)

// The Image capability's part of the settings page: image vendors with the default vendor, model
// and resolution, and the image output directory. The video vendor is in settings_video.go. Keys
// and header values are secrets: the page sees only whether each one is set (see
// settings_headers.go).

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
	API string `json:"api"`
	VendorConnection
}

func imageSettingsOf(image config.ImageConfig) ImageSettings {
	vendors := make(map[string]ImageVendorSettings, len(image.Vendors))
	for name, vendor := range image.Vendors {
		vendors[name] = ImageVendorSettings{
			API:              vendor.API,
			VendorConnection: vendorConnectionOf(vendor.BaseURL, vendor.APIKey, vendor.Headers),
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
	API string `json:"api"`
	VendorConnectionUpdate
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
		apiKey, headers, err := vendorUpdate.secrets(current.APIKey, current.Headers, "image vendor "+name)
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

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
