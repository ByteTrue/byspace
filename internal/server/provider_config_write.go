package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

type configWrite struct {
	RequestID  string          `json:"requestId"`
	Config     map[string]any  `json:"config"`
	Profiles   json.RawMessage `json:"previousAgentProfiles"`
	Edit       json.RawMessage `json:"providerEdit"`
	Credential json.RawMessage `json:"providerCredential"`
}

type providerEdit struct {
	ServerID string `json:"serverId"`
	Provider string `json:"provider"`
	Revision string `json:"revision"`
	Kind     string `json:"kind"`
	ID       string `json:"id"`
}

// Reserved by the Add Provider catalog. A saved catalog command belongs to its preset.
var catalogPresets = strings.Fields("agy muse omp agoragentic-acp amp-acp auggie autohand cline copilot codebuddy-code codewhale cortex-code corust-agent crow-cli cursor deepagents devin dimcode dirac factory-droid fast-agent fx gemini gjc glm-acp-agent goose grok hermes hoplite junie kilo kiro kimi minimax-code minion-code mistral-vibe nova poolside qoder qwen-code sigit stakpak traecli vtcode")

var errInvalidEdit = errors.New("invalid provider edit")

func (e providerEdit) validate(serverID string, current, patch map[string]any) (string, error) {
	if e.ServerID != serverID || e.Provider == "" || e.ID == "" || len(patch) != 1 {
		return "", errInvalidEdit
	}
	raw, _ := current["providers"].(map[string]any)
	entry, _ := raw[e.Provider].(map[string]any)
	catalog := slices.Contains(catalogPresets, e.Provider)
	registered := providers.RegisteredProviderIDs()
	builtin := providers.IsKnownProvider(e.Provider)
	if e.Kind != "duplicate" && (e.ID != e.Provider || builtin || entry == nil || (entry["extends"] == nil && !catalog)) {
		return "", errInvalidEdit
	}
	edits, _ := patch["providers"].(map[string]any)
	values, _ := edits[e.ID].(map[string]any)
	if e.Kind == "remove" {
		ids, _ := patch["removeProviders"].([]any)
		if len(ids) == 1 && ids[0] == e.Provider {
			return "", nil
		}
		return "", errInvalidEdit
	}
	if len(edits) != 1 || values == nil {
		return "", errInvalidEdit
	}
	if e.Kind == "command" {
		_, saved := entry["command"]
		argv, _ := values["command"].([]any)
		if !saved || catalog || entry["extends"] != "acp" || len(values) != 1 || len(argv) == 0 {
			return "", errInvalidEdit
		}
		return "", nil // validateDaemonSettings validates each argument on the effective entry.
	}
	label, _ := values["label"].(string)
	if strings.TrimSpace(label) == "" || strings.ContainsRune(label, 0) {
		return "", errInvalidEdit
	}
	if e.Kind == "rename" && len(values) == 1 {
		return "", nil
	}
	if e.Kind != "duplicate" || len(values) != 2 || (!builtin && entry == nil) || slices.Contains(registered, e.ID) || providers.IsKnownProvider(e.ID) || slices.Contains(catalogPresets, e.ID) {
		return "", errInvalidEdit
	}
	resolved, err := providers.ResolveProvider(e.Provider, raw)
	if err != nil || !slices.Contains(registered, resolved.BaseID()) || values["extends"] != resolved.BaseID() {
		return "", errInvalidEdit
	}
	return e.ID, nil
}

func (s *Server) saveCheckedConfig(req configWrite, current map[string]any) error {
	switch {
	case req.Profiles != nil:
		var previous []any
		next, _ := req.Config["agentProfiles"].([]any)
		if len(req.Config) != 1 || req.Edit != nil || json.Unmarshal(req.Profiles, &previous) != nil {
			return errors.New("invalid roster precondition")
		}
		return s.store.SaveAgentProfiles(previous, next)
	case req.Edit != nil:
		var edit providerEdit
		if json.Unmarshal(req.Edit, &edit) != nil {
			return errInvalidEdit
		}
		createID, err := edit.validate(s.serverID, current, req.Config)
		if err != nil {
			return err
		}
		return s.store.SaveProviderEdit(req.Config, edit.Revision, createID)
	default:
		return s.store.SaveWithLogin(req.Config, s.applyStartAtLogin)
	}
}

func (s *Server) protectedProviderPatch(patch map[string]any) bool {
	for _, key := range []string{"codexSetups", "providerCredentials", "providerCredential", "providerRevision", "providerBases", "previousAgentProfiles", "providerEdit"} {
		if _, ok := patch[key]; ok {
			return true
		}
	}
	if patch["providers"] != nil || patch["agents"] != nil || patch["daemon"] != nil {
		current, err := s.store.LoadDaemonConfigChecked()
		if err != nil {
			return true
		}
		entries, _ := current["providers"].(map[string]any)
		if _, found := codexPublicConfig(patch, entries); found {
			return true
		}
	}
	for _, f := range s.providerCredentials {
		if _, found := f.publicConfig(patch); found {
			return true
		}
	}
	return false
}

type credentialView struct {
	store.CredentialPresence
	ServerID string `json:"serverId"`
	Provider string `json:"provider"`
	Required bool   `json:"required"`
}

func (s *Server) configForSession(ctx context.Context, sink frameSink) (map[string]any, error) {
	cfg, err := s.loadDaemonConfigView()
	if err != nil {
		return nil, err
	}
	cfg, _ = codexPublicConfig(cfg, nil)
	entries, _ := cfg["providers"].(map[string]any)
	cfg["codexSetups"] = s.codexViews(ctx, sink, entries)
	fields := map[string]credentialView{}
	for id, f := range s.providerCredentials {
		if entry, _ := entries[id].(map[string]any); entry == nil || entry["extends"] != f.base {
			continue
		}
		state, err := f.read(ctx, sink)
		if err == nil {
			fields[id] = credentialView{state, s.serverID, id, f.required}
		}
	}
	if len(fields) > 0 {
		cfg["providerCredentials"] = fields
	}
	return cfg, nil
}

// Decode both flat objects from the original frame. encoding/json normally
// accepts repeated keys, case-insensitive names and null scalar fields.
func exactObject(raw []byte, names ...string) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil, errCredentialDenied
	}
	result := map[string]json.RawMessage{}
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		var value json.RawMessage
		if err != nil || !ok || !slices.Contains(names, key) || result[key] != nil || d.Decode(&value) != nil || string(value) == "null" {
			return nil, errCredentialDenied
		}
		result[key] = value
	}
	if _, err := d.Token(); err != nil {
		return nil, errCredentialDenied
	}
	return result, nil
}

func (s *Server) changeProviderCredential(ctx context.Context, sink frameSink, raw []byte) (string, error) {
	frame, err := exactObject(raw, "type", "requestId", "config", "providerCredential")
	if err != nil || len(frame) != 4 {
		return "", errCredentialDenied
	}
	if _, err := exactObject(frame["config"]); err != nil {
		return "", errCredentialDenied
	}
	body := frame["providerCredential"]
	var tag struct{ Mode string }
	if json.Unmarshal(body, &tag) == nil && tag.Mode != "" {
		return s.changeCodex(ctx, sink, body)
	}
	fields, err := exactObject(body, "serverId", "provider", "field", "kind", "generation", "revision", "present", "value")
	if err != nil || fields["present"] == nil {
		return "", errCredentialDenied
	}
	var op struct {
		store.CredentialPresence
		ServerID, Provider, Field, Kind string
		Value                           *string
	}
	if json.Unmarshal(body, &op) != nil || op.ServerID != s.serverID || (op.Kind != "set" && op.Kind != "clear") {
		return "", errCredentialDenied
	}
	f, declared := s.providerCredentials[op.Provider]
	if !declared || f.id != op.Provider {
		return "", errCredentialDenied
	}
	if _, err := f.read(ctx, sink); err != nil {
		return "", errCredentialDenied
	}
	_, err = f.change(ctx, sink, credentialChange{field: op.Field, expected: op.CredentialPresence, clear: op.Kind == "clear", value: op.Value})
	return f.id, err
}

func (s *Server) sendConfigChange(ctx context.Context, sink frameSink, id string) {
	updated, err := s.configForSession(ctx, sink)
	if err != nil {
		s.sendSetDaemonConfigFailure(ctx, sink, id, errCredentialDenied)
		return
	}
	s.publishConfigChange(ctx, sink, id, updated)
}
func (s *Server) publishConfigChange(ctx context.Context, sink frameSink, id string, updated map[string]any) {
	_ = s.sendSessionMsg(ctx, sink, "daemon.config.set.response", map[string]any{
		"requestId": id,
		"config":    updated,
	})
	s.broadcastSessionMsg("status", map[string]any{
		"status": "daemon_config_changed",
		"config": updated,
	})
}

// The effective entries include inherited launches. An edit must refresh
// those dependants too, without running every unrelated adapter.
func (s *Server) refreshProviderConfig(ctx context.Context, req configWrite, previous map[string]any) {
	cfg, err := s.store.LoadDaemonConfigChecked()
	if err != nil {
		s.invalidateProviderCatalogs()
		return
	}
	if req.Edit == nil {
		s.invalidateProviderCatalogs()
		s.pushProviderSnapshot(ctx, cfg, nil, "")
		return
	}
	before, after := providersFromConfig(previous), providersFromConfig(cfg)
	var ids []string
	for id, entry := range before {
		if !reflect.DeepEqual(entry, after[id]) {
			ids = append(ids, id)
		}
	}
	for id := range after {
		if _, ok := before[id]; !ok {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	s.invalidateProviderAvailability(ids)
	for _, id := range ids {
		s.invalidateProviderObservations(id)
	}
	s.pushProviderSnapshot(ctx, cfg, ids, "")
}
