package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

type gooseBackend struct {
	ID         string `json:"providerId"`
	Name       string `json:"providerName"`
	Configured bool   `json:"configured"`
	Models     []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"models"`
}

func (s *ACPSession) gooseBackends(ctx context.Context) []gooseBackend {
	response, err := s.rpcCall(ctx, "_goose/unstable/providers/list", map[string]any{"providerIds": []string{}})
	if err != nil {
		return nil // Older Goose versions do not expose this optional extension.
	}
	data, err := json.Marshal(response)
	if err != nil {
		return nil
	}
	var inventory struct {
		Entries []gooseBackend `json:"entries"`
	}
	if json.Unmarshal(data, &inventory) != nil {
		return nil
	}
	configured := make([]gooseBackend, 0, len(inventory.Entries))
	for _, backend := range inventory.Entries {
		if backend.Configured && backend.ID != "" {
			configured = append(configured, backend)
		}
	}
	return configured
}

func (s *ACPSession) gooseDefault(ctx context.Context, key string) string {
	response, err := s.rpcCall(ctx, "_goose/unstable/config/read", map[string]any{"key": key})
	if err != nil {
		return ""
	}
	value, _ := response["value"].(string)
	return value
}

// gooseModelIDLocked keeps the raw native model internally and qualifies only the public ID.
// Slashes inside the native model ID belong to that model, not to additional backends.
func (s *ACPSession) gooseModelIDLocked(model string) string {
	if s.provider == "goose" && model != "" {
		backend := acpOption(s.configOptions, "provider").current
		if backend != "" && backend != "goose" {
			return backend + "/" + model
		}
	}
	return model
}

func (s *ACPSession) setGooseModel(ctx context.Context, value string) (bool, error) {
	s.gooseSelectionMu.Lock()
	defer s.gooseSelectionMu.Unlock()
	backendID, modelID, qualified := strings.Cut(value, "/")
	if !qualified || backendID == "" || modelID == "" {
		return false, nil
	}
	for _, backend := range s.gooseBackends(ctx) {
		if backend.ID != backendID {
			continue
		}
		available := false
		for _, model := range backend.Models {
			available = available || model.ID == modelID
		}
		if !available {
			return true, fmt.Errorf("Goose model %q is not available", value)
		}
		if err := s.setGooseOption(ctx, "provider", backendID); err != nil {
			return true, fmt.Errorf("Goose backend selection: %w", err)
		}
		if err := s.setGooseOption(ctx, "model", modelID); err != nil {
			return true, fmt.Errorf("Goose backend %q applied, but model %q was not confirmed: %w", backendID, modelID, err)
		}
		return true, nil
	}
	return false, nil // Legacy, unqualified native IDs retain the ordinary ACP path.
}

// Unlike generic ACP's compatibility setters, Goose's two-step control must not invent an
// acknowledgement: after a partial failure the accepted backend and its current model are truth.
func (s *ACPSession) setGooseOption(ctx context.Context, category, value string) error {
	s.mu.Lock()
	option := acpOption(s.configOptions, category)
	sid, revision := s.sessionID, s.nextNegotiatedRevision
	s.mu.Unlock()
	if option.id == "" || !option.contains(value) {
		return fmt.Errorf("Goose %s %q is not available", category, value)
	}
	result, err := s.rpcCall(ctx, "session/set_config_option", map[string]any{
		"sessionId": sid, "configId": option.id, "value": value,
	})
	if err != nil {
		return err
	}
	s.emitMu.Lock()
	defer s.emitMu.Unlock()
	s.mu.Lock()
	var events []map[string]any
	if options, ok := result["configOptions"].([]any); ok {
		events = s.applyNegotiatedConfigOptionsLocked(options)
	}
	confirmed := s.nextNegotiatedRevision > revision && acpOption(s.configOptions, category).current == value
	subs := s.copySubscribersLocked()
	s.mu.Unlock()
	s.deliverEvents(subs, events)
	if !confirmed {
		return fmt.Errorf("native response did not acknowledge %s %q", category, value)
	}
	return nil
}

func (s *ACPSession) gooseCatalog(ctx context.Context, catalog ProviderCatalog) ProviderCatalog {
	var models []sdk.CatalogModel
	for _, backend := range s.gooseBackends(ctx) {
		for _, model := range backend.Models {
			if model.ID == "" {
				continue
			}
			models = append(models, sdk.CatalogModel{
				ID: backend.ID + "/" + model.ID, Label: model.Name, Description: backend.Name,
				Provider: s.provider, IsSelectable: true,
			})
		}
	}
	if len(models) == 0 {
		return catalog
	}
	backend := s.gooseDefault(ctx, "GOOSE_PROVIDER")
	model := s.gooseDefault(ctx, "GOOSE_MODEL")
	for i := range models {
		models[i].IsDefault = backend != "" && model != "" && models[i].ID == backend+"/"+model
	}
	catalog.Models = models
	return catalog
}
