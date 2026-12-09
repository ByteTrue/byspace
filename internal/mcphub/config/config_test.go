package config

import (
	"slices"
	"testing"

	"github.com/ByteTrue/byspace/internal/mcphub/websearch"
)

// With no configuration file, Web search works without any setup: every default vendor searches
// without a key or an address, and the chain falls through them in order.
func TestDefaultWebSearchChainIsTheKeylessVendors(t *testing.T) {
	cfg, err := Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"exa-free", "you", "bing"}
	if !slices.Equal(cfg.Web.Vendors, want) {
		t.Fatalf("default vendors = %v, want %v", cfg.Web.Vendors, want)
	}
	if !cfg.Capabilities.WebSearch {
		t.Fatal("Web search is off by default")
	}
	vendors, err := ResolveWebVendors(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, vendor := range vendors {
		if vendor.APIKey != "" || vendor.BaseURL != "" {
			t.Errorf("default vendor %+v needs setup", vendor)
		}
	}
}

// websearch keeps its own default chain for a search given no vendors; it must be this one.
func TestWebsearchDefaultChainMatchesTheConfigDefault(t *testing.T) {
	var names []string
	for _, vendor := range websearch.DefaultVendors() {
		names = append(names, vendor.Name)
	}
	if !slices.Equal(names, DefaultWebVendors) {
		t.Fatalf("websearch.DefaultVendors = %v, config.DefaultWebVendors = %v", names, DefaultWebVendors)
	}
}
