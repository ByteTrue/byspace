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
	if m.ID != "meta/muse-fast" || m.Provider != "muse" || m.ContextWindowMaxTokens != 120000 || m.DefaultThinkingOptionID != "high" || len(m.ThinkingOptions) != 2 || m.Metadata["providerId"] != "meta" || m.Metadata["modelId"] != "muse-fast" {
		t.Fatalf("model=%+v", m)
	}
}

func TestMapMuseCatalogAddsDefaultEffortWhenVariantsAreAbsent(t *testing.T) {
	var response museCatalogResponse
	response.Models = []struct {
		ModelID                string   `json:"modelId"`
		ProviderID             string   `json:"providerId"`
		DisplayLabel           string   `json:"displayLabel"`
		IsDefault              bool     `json:"isDefault"`
		ContextLimit           int      `json:"contextLimit"`
		Variants               []string `json:"variants"`
		DefaultReasoningEffort string   `json:"defaultReasoningEffort"`
	}{{ModelID: "spark", ProviderID: "meta", IsDefault: true, ContextLimit: 128000, DefaultReasoningEffort: "medium"}}
	catalog := mapMuseCatalog(MuseProviderSpec(), response)
	if len(catalog.Models) != 1 {
		t.Fatalf("catalog=%+v", catalog)
	}
	model := catalog.Models[0]
	if model.ID != "meta/spark" || model.Provider != "muse" || !model.IsDefault || model.ContextWindowMaxTokens != 128000 || model.DefaultThinkingOptionID != "medium" || len(model.ThinkingOptions) != 1 || model.ThinkingOptions[0].ID != "medium" || !model.ThinkingOptions[0].IsDefault {
		t.Fatalf("model=%+v", model)
	}
}
