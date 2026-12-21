package providers

import "testing"

func TestMapMuseCatalogRetainsNativeModelMetadata(t *testing.T) {
	var response museCatalogResponse
	response.Models = []struct {
		ModelID                string   `json:"modelId"`
		ProviderID             string   `json:"providerId"`
		DisplayLabel           string   `json:"displayLabel"`
		IsDefault              bool     `json:"isDefault"`
		ContextLimit           int      `json:"contextLimit"`
		Variants               []string `json:"variants"`
		DefaultReasoningEffort string   `json:"defaultReasoningEffort"`
	}{{ModelID: "muse-fast", ProviderID: "meta", DisplayLabel: "Muse Fast", IsDefault: true, ContextLimit: 120000, Variants: []string{"low", "high"}, DefaultReasoningEffort: "high"}}
	catalog := mapMuseCatalog(MuseProviderSpec(), response)
	if len(catalog.Models) != 1 {
		t.Fatalf("catalog=%+v", catalog)
	}
	m := catalog.Models[0]
	if m.ID != "muse-fast" || m.ContextWindowMaxTokens != 120000 || m.DefaultThinkingOptionID != "high" || len(m.ThinkingOptions) != 2 || m.Metadata["providerId"] != "meta" {
		t.Fatalf("model=%+v", m)
	}
}
