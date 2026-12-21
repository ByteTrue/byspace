package providers

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

type openCodeModelRef struct {
	ProviderID string `json:"providerID"`
	ID         string `json:"id"`
	Variant    string `json:"variant,omitempty"`
}

type openCodeSessionInfo struct {
	ID    string            `json:"id"`
	Agent string            `json:"agent"`
	Model *openCodeModelRef `json:"model"`
}

func (s *OpenCodeSession) readControl(ctx context.Context, path string, out any) error {
	location := "?directory=" + url.QueryEscape(s.cwd)
	if strings.HasPrefix(path, "/api/model") || path == "/api/agent" {
		location = "?location%5Bdirectory%5D=" + url.QueryEscape(s.cwd)
	}
	if strings.HasPrefix(path, "/api/session/") {
		location = ""
	}
	return fetchOpenCodeV2Catalog(ctx, s.httpClient, s.baseURL+path+location, out)
}

func (s *OpenCodeSession) setV2Model(ctx context.Context, provider, id string) (*sdk.Model, error) {
	var selected openCodeModelRef
	if id == "" || id == "default" {
		if err := s.readControl(ctx, "/api/model/default", &selected); err != nil {
			return nil, err
		}
	} else {
		selected.ProviderID, selected.ID = openCodeModelParts(provider, id)
	}
	selected.Variant = ""
	var models []openCodeV2Model
	if err := s.readControl(ctx, "/api/model", &models); err != nil {
		return nil, err
	}
	var target *openCodeV2Model
	for i := range models {
		if models[i].Enabled && models[i].ProviderID == selected.ProviderID && models[i].ID == selected.ID {
			target = &models[i]
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("OpenCode model unavailable: %s/%s", selected.ProviderID, selected.ID)
	}
	var current openCodeSessionInfo
	if err := s.readControl(ctx, "/api/session/"+url.PathEscape(s.sessionID), &current); err != nil {
		return nil, err
	}
	if current.Model != nil && openCodeV2HasVariant(*target, current.Model.Variant) {
		selected.Variant = current.Model.Variant
	}
	if err := s.postOpenCodeV2(ctx, "/api/session/"+url.PathEscape(s.sessionID)+"/model", map[string]any{"model": selected}); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.modelProvider, s.model, s.thinking = selected.ProviderID, selected.ID, selected.Variant
	s.mu.Unlock()
	return &sdk.Model{Provider: selected.ProviderID, ID: selected.ID, Name: target.Name}, nil
}

func (s *OpenCodeSession) initializeControls(ctx context.Context, cfg LaunchConfig) error {
	// Ignoring an authored restriction while enabling automatic replies would
	// broaden access. This adapter does not install per-session permission rules.
	if _, authored := cfg.ProviderOptions["permission"]; authored {
		return fmt.Errorf("OpenCode per-session permission rules are not supported; configure them on the OpenCode server")
	}
	if cfg.Model != "" {
		if _, err := s.SetModel(ctx, cfg.ModelProvider, cfg.Model); err != nil {
			return err
		}
	}
	if cfg.ThinkingOptionID != "" {
		if err := s.SetThinkingLevel(ctx, cfg.ThinkingOptionID); err != nil {
			return err
		}
	}
	mode := openCodeProviderAgent(cfg.ProviderOptions)
	if mode == "" {
		mode = cfg.ModeID
	}
	if mode != "" {
		if err := s.SetMode(ctx, mode); err != nil {
			return err
		}
	}
	if value, present := cfg.ProviderOptions["auto_accept"]; present {
		return s.ApplyOptions(ctx, map[string]any{"auto_accept": value})
	}
	return nil
}

// ApplyOptions accepts only the explicit live approval toggle. It does not alter
// OpenCode's permission rules; native denials never become pending requests.
func (s *OpenCodeSession) ApplyOptions(ctx context.Context, options map[string]any) error {
	for key := range options {
		if key != "auto_accept" {
			return fmt.Errorf("OpenCode option %q cannot be changed live", key)
		}
	}
	value, present := options["auto_accept"]
	if !present {
		return nil
	}
	enabled, ok := value.(bool)
	if !ok {
		return fmt.Errorf("OpenCode auto_accept must be a boolean")
	}
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return fmt.Errorf("OpenCode session is closed")
	}
	previous := s.autoAccept
	s.autoAccept = enabled
	var pending []string
	if enabled {
		for id, request := range s.pendingPermissions {
			if request.card["kind"] != "question" && request.fields == nil {
				pending = append(pending, id)
			}
		}
	}
	s.mu.Unlock()
	for _, id := range pending {
		if err := s.respondToOpenCodePermissionContext(ctx, id, map[string]any{"behavior": "allow"}); err != nil {
			s.mu.Lock()
			s.autoAccept = previous
			s.mu.Unlock()
			return err
		}
	}
	return nil
}

func (s *OpenCodeSession) autoAcceptOpenCodePermission(id string) {
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	s.mu.Lock()
	request := s.pendingPermissions[id]
	enabled := s.autoAccept && request != nil && request.card["kind"] != "question" && request.fields == nil
	s.mu.Unlock()
	if !enabled {
		return
	}
	if err := s.respondToOpenCodePermission(id, map[string]any{"behavior": "allow"}); err != nil {
		s.mu.Lock()
		s.lastError = err.Error()
		s.mu.Unlock()
	}
}

func (s *OpenCodeSession) setV2Mode(ctx context.Context, mode string) error {
	var agents []openCodeV2Agent
	if err := s.readControl(ctx, "/api/agent", &agents); err != nil {
		return err
	}
	available := false
	for _, agent := range agents {
		if agent.ID == mode && !agent.Hidden && agent.Mode != "subagent" {
			available = true
			break
		}
	}
	if !available {
		return fmt.Errorf("OpenCode mode unavailable: %q", mode)
	}
	if err := s.postOpenCodeV2(ctx, "/api/session/"+url.PathEscape(s.sessionID)+"/agent", map[string]any{"agent": mode}); err != nil {
		return err
	}
	s.mu.Lock()
	s.modeID, s.providerAgent = mode, mode
	s.mu.Unlock()
	return nil
}

func (s *OpenCodeSession) refreshV2Controls(ctx context.Context) error {
	var info openCodeSessionInfo
	if err := s.readControl(ctx, "/api/session/"+url.PathEscape(s.sessionID), &info); err != nil {
		return err
	}
	if info.ID != s.sessionID {
		return fmt.Errorf("OpenCode returned an invalid session identity")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.model, s.modelProvider, s.thinking = "", "", ""
	if info.Model != nil {
		s.model, s.modelProvider, s.thinking = info.Model.ID, info.Model.ProviderID, normalizeOpenCodeVariant(info.Model.Variant)
	}
	s.modeID, s.providerAgent = info.Agent, info.Agent
	return nil
}

func normalizeOpenCodeVariant(variant string) string {
	variant = strings.TrimSpace(variant)
	if variant == "default" {
		return ""
	}
	return variant
}

func (s *OpenCodeSession) setV2Thinking(ctx context.Context, variant string) error {
	variant = normalizeOpenCodeVariant(variant)
	var info openCodeSessionInfo
	if err := s.readControl(ctx, "/api/session/"+url.PathEscape(s.sessionID), &info); err != nil {
		return err
	}
	if info.Model == nil {
		return fmt.Errorf("select an OpenCode model before changing its variant")
	}
	var models []openCodeV2Model
	if err := s.readControl(ctx, "/api/model", &models); err != nil {
		return err
	}
	available := false
	for _, model := range models {
		if model.Enabled && model.ProviderID == info.Model.ProviderID && model.ID == info.Model.ID {
			available = variant == "" || openCodeV2HasVariant(model, variant)
			break
		}
	}
	if !available {
		return fmt.Errorf("OpenCode variant unavailable for %s/%s: %q", info.Model.ProviderID, info.Model.ID, variant)
	}
	next := *info.Model
	next.Variant = variant
	if err := s.postOpenCodeV2(ctx, "/api/session/"+url.PathEscape(s.sessionID)+"/model", map[string]any{"model": next}); err != nil {
		return err
	}
	s.mu.Lock()
	s.model, s.modelProvider, s.thinking = next.ID, next.ProviderID, next.Variant
	s.mu.Unlock()
	return nil
}

func (s *OpenCodeSession) setV1Model(ctx context.Context, provider, id string) (*sdk.Model, error) {
	if id == "" || id == "default" {
		s.mu.Lock()
		s.model, s.modelProvider, s.thinking = "", "", ""
		s.mu.Unlock()
		return &sdk.Model{}, nil
	}
	provider, id = openCodeModelParts(provider, id)
	catalog, err := readOpenCodeV1Catalog(ctx, s.httpClient, s.baseURL, s.cwd)
	if err != nil {
		return nil, err
	}
	for _, target := range catalog.Models {
		if target.ID != provider+"/"+id {
			continue
		}
		s.mu.Lock()
		s.model, s.modelProvider = id, provider
		if !openCodeHasThinkingOption(target, s.thinking) {
			s.thinking = ""
		}
		s.mu.Unlock()
		return &sdk.Model{Provider: provider, ID: id, Name: target.Label}, nil
	}
	return nil, fmt.Errorf("OpenCode model unavailable: %s/%s", provider, id)
}

func openCodeHasThinkingOption(model sdk.CatalogModel, variant string) bool {
	if normalizeOpenCodeVariant(variant) == "" {
		return false
	}
	for _, option := range model.ThinkingOptions {
		if option.ID == variant {
			return true
		}
	}
	return false
}

func (s *OpenCodeSession) setV1Thinking(ctx context.Context, variant string) error {
	variant = normalizeOpenCodeVariant(variant)
	if variant != "" {
		catalog, err := readOpenCodeV1Catalog(ctx, s.httpClient, s.baseURL, s.cwd)
		if err != nil {
			return err
		}
		s.mu.Lock()
		provider, id := s.modelProvider, s.model
		s.mu.Unlock()
		provider, id = openCodeModelParts(provider, id)
		available := false
		for _, model := range catalog.Models {
			if model.ID == provider+"/"+id && openCodeHasThinkingOption(model, variant) {
				available = true
				break
			}
		}
		if !available {
			return fmt.Errorf("OpenCode variant unavailable for %s/%s: %q", provider, id, variant)
		}
	}
	s.mu.Lock()
	s.thinking = variant
	s.mu.Unlock()
	return nil
}

func (s *OpenCodeSession) setV1Mode(ctx context.Context, mode string) error {
	if mode == "default" {
		mode = ""
	}
	if mode != "" {
		var agents []openCodeV1Agent
		if err := s.readControl(ctx, "/agent", &agents); err != nil {
			return err
		}
		available := false
		for _, agent := range agents {
			if agent.Name == mode && !agent.Hidden && agent.Mode != "subagent" {
				available = true
				break
			}
		}
		if !available {
			return fmt.Errorf("OpenCode mode unavailable: %q", mode)
		}
	}
	s.mu.Lock()
	s.modeID, s.providerAgent = mode, mode
	s.mu.Unlock()
	return nil
}

func openCodeV2HasVariant(model openCodeV2Model, variant string) bool {
	if strings.TrimSpace(variant) == "" || variant == "default" {
		return false
	}
	for _, option := range model.Variants {
		if option.ID == variant {
			return true
		}
	}
	return false
}
