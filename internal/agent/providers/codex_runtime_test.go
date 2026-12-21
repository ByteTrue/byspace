package providers

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestCollectCodexModelPages(t *testing.T) {
	calls := []string{}
	entries, err := collectCodexModelPages(t.Context(), func(_ context.Context, cursor string) (map[string]any, error) {
		calls = append(calls, cursor)
		switch cursor {
		case "":
			return map[string]any{"data": []any{"first"}, "nextCursor": "page-2"}, nil
		case "page-2":
			return map[string]any{"data": []any{"second"}}, nil
		default:
			t.Fatalf("unexpected cursor %q", cursor)
			return nil, nil
		}
	})
	if err != nil || len(entries) != 2 || entries[0] != "first" || entries[1] != "second" {
		t.Fatalf("entries=%v err=%v", entries, err)
	}
	if len(calls) != 2 || calls[0] != "" || calls[1] != "page-2" {
		t.Fatalf("cursors = %v", calls)
	}
}

func TestCollectCodexModelPagesRejectsRepeatedCursor(t *testing.T) {
	_, err := collectCodexModelPages(t.Context(), func(_ context.Context, cursor string) (map[string]any, error) {
		if cursor == "" {
			return map[string]any{"data": []any{"first"}, "nextCursor": "again"}, nil
		}
		return map[string]any{"data": []any{"second"}, "nextCursor": "again"}, nil
	})
	if err == nil || !strings.Contains(err.Error(), "repeated cursor") {
		t.Fatalf("error = %v", err)
	}
}

func TestCollectCodexModelPagesCapsAtOneHundred(t *testing.T) {
	calls := 0
	_, err := collectCodexModelPages(t.Context(), func(_ context.Context, cursor string) (map[string]any, error) {
		calls++
		return map[string]any{"data": []any{cursor}, "nextCursor": fmt.Sprintf("cursor-%d", calls)}, nil
	})
	if err == nil || !strings.Contains(err.Error(), "exceeded 100 pages") || calls != 100 {
		t.Fatalf("calls=%d error=%v", calls, err)
	}
}

func TestMapCodexCatalogModelsDeduplicatesAndAddsFlex(t *testing.T) {
	entries := []any{
		map[string]any{
			"id": "gpt-5.4", "displayName": "Old Name", "isDefault": false,
			"serviceTiers":              []any{map[string]any{"id": "priority", "name": "Priority"}},
			"supportedReasoningEfforts": []any{map[string]any{"reasoningEffort": "low"}},
		},
		map[string]any{
			"id": "gpt-5.4", "displayName": "GPT 5.4", "isDefault": true,
			"serviceTiers":              []any{map[string]any{"id": "priority", "name": "Priority"}, map[string]any{"id": "flex", "name": "Flex custom"}},
			"defaultReasoningEffort":    "high",
			"supportedReasoningEfforts": []any{map[string]any{"reasoningEffort": "high", "description": "More reasoning"}},
		},
	}

	models, err := mapCodexCatalogModels(entries, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].Label != "GPT 5.4" || !models[0].IsDefault {
		t.Fatalf("models = %+v", models)
	}
	tiers, _ := models[0].Metadata["serviceTiers"].([]any)
	if len(tiers) != 2 || tiers[1].(map[string]any)["id"] != "flex" || tiers[1].(map[string]any)["name"] != "Flex custom" {
		t.Fatalf("tiers = %+v", tiers)
	}
	if models[0].DefaultThinkingOptionID != "high" || len(models[0].ThinkingOptions) != 1 || !models[0].ThinkingOptions[0].IsDefault {
		t.Fatalf("reasoning options = %+v", models[0])
	}
}

func TestMapCodexCatalogModelsAddsUnadvertisedFlexOnlyWhenSupported(t *testing.T) {
	entries := []any{map[string]any{
		"id": "gpt-5.4", "serviceTiers": []any{map[string]any{"id": "priority", "name": "Priority"}},
	}}
	withoutFlex, err := mapCodexCatalogModels(entries, false)
	if err != nil {
		t.Fatal(err)
	}
	withFlex, err := mapCodexCatalogModels(entries, true)
	if err != nil {
		t.Fatal(err)
	}
	without, _ := withoutFlex[0].Metadata["serviceTiers"].([]any)
	with, _ := withFlex[0].Metadata["serviceTiers"].([]any)
	if len(without) != 1 || len(with) != 2 || with[0].(map[string]any)["id"] != "flex" {
		t.Fatalf("tiers without/with flex = %+v / %+v", without, with)
	}
}

func TestMapCodexCatalogModelsRejectsEmptyCatalog(t *testing.T) {
	if _, err := mapCodexCatalogModels(nil, false); err == nil {
		t.Fatal("empty catalog was accepted")
	}
}
