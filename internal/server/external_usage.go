package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
)

// These limitations describe the pinned report, not a claim that all APIs from
// the vendor are unsupported. Inference credentials never imply billing access.
func externalUsageLimitation(source string) string {
	switch source {
	case "grok":
		return "Grok CLI billing is unsupported: no documented public reader for its credit balance and usage-period report is integrated. CLI login/session extraction is not supported."
	case "kimi":
		return "Kimi Code quota is unsupported: no documented public regional usage/limits reader is integrated. OAuth login stores and session reuse are not supported."
	case "opencode-go":
		return "OpenCode Go subscription quota is unsupported: no documented public Go billing reader is integrated. Console sessions and OpenCode login stores are not read."
	case "zai":
		return "Z.ai subscription metadata is unsupported: no documented public subscription-list reader is integrated. An inference API key does not authorize private billing APIs."
	}
	return ""
}

func usageIntegrationSources(sources []providers.UsageSource, raw any) []providers.UsageSource {
	if raw == nil {
		return sources
	}
	configured, ok := raw.(map[string]any)
	if !ok {
		return append(sources, providers.UsageSource{ID: "usage:configuration", Label: "Usage integrations", Refresh: "unsupported", ConfigurationError: "usageIntegrations must be an object of explicitly configured integrations."})
	}
	ids := make([]string, 0, len(configured))
	for id := range configured {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		source := providers.UsageSource{ID: "usage:" + id, Label: "Usage integration", Refresh: "manual"}
		var integration providers.UsageIntegration
		encoded, err := json.Marshal(configured[id])
		if err == nil {
			decoder := json.NewDecoder(bytes.NewReader(encoded))
			decoder.DisallowUnknownFields()
			err = decoder.Decode(&integration)
		}
		if err != nil || strings.TrimSpace(id) == "" || configured[id] == nil {
			source.ConfigurationError = "Invalid usage integration; use only documented non-secret configuration fields."
		} else {
			source.Integration = &integration
			if integration.Label != "" {
				source.Label = integration.Label
			}
			if externalUsageLimitation(integration.Source) != "" {
				source.Refresh = "unsupported"
			}
		}
		sources = append(sources, source)
	}
	return sources
}

func (s *Server) pruneExternalUsage(sources []providers.UsageSource) {
	active := make(map[string]bool)
	for _, source := range sources {
		if source.Integration != nil && source.Integration.Enabled {
			active[source.ID] = true
		}
	}
	s.accountUsageMu.Lock()
	defer s.accountUsageMu.Unlock()
	for id := range s.externalUsageReports {
		if !active[id] {
			delete(s.externalUsageReports, id)
		}
	}
}

func (s *Server) clearExternalUsage(sourceID string) {
	s.accountUsageMu.Lock()
	delete(s.externalUsageReports, sourceID)
	s.accountUsageMu.Unlock()
}

func (s *Server) externalUsageReport(ctx context.Context, source providers.UsageSource, refresh bool) []providers.AccountUsage {
	empty := providers.AccountUsage{Provider: source.ID, DisplayName: source.Label, Status: "missing", Windows: []providers.AccountUsageWindow{}}
	if source.ConfigurationError != "" {
		s.clearExternalUsage(source.ID)
		empty.Status = "error"
		empty.Error = &source.ConfigurationError
		return []providers.AccountUsage{empty}
	}
	config := source.Integration
	if config == nil || !config.Enabled {
		s.clearExternalUsage(source.ID)
		empty.Error = stringPointer("No enabled usage integration. Configure a dedicated account scope; existing Agent credentials are never reused.")
		return []providers.AccountUsage{empty}
	}
	if reason := externalUsageLimitation(config.Source); reason != "" {
		s.clearExternalUsage(source.ID)
		empty.Status = "unsupported"
		empty.Refresh = "unsupported"
		empty.Error = &reason
		return []providers.AccountUsage{empty}
	}
	if err := config.Validate(); err != nil {
		s.clearExternalUsage(source.ID)
		empty.Status = "error"
		empty.Error = stringPointer(err.Error())
		return []providers.AccountUsage{empty}
	}
	// Config contains references only. A changed revision, key-file path, meter or
	// deployment is a new scope, including for a cached read with no I/O.
	encoded, _ := json.Marshal(config)
	scope := string(encoded)
	s.accountUsageMu.Lock()
	state := s.externalUsageReports[source.ID]
	if state == nil || state.scope != scope {
		state = &accountUsageState{scope: scope, id: rand.Text()}
		s.externalUsageReports[source.ID] = state
	}
	if !refresh {
		reports := append([]providers.AccountUsage(nil), state.reports...)
		s.accountUsageMu.Unlock()
		if len(reports) > 0 {
			return reports
		}
		empty.Status = "not_fetched"
		return []providers.AccountUsage{empty}
	}
	state.generation++
	generation := state.generation
	s.accountUsageMu.Unlock()
	report, err := s.externalUsageReader.Read(ctx, *config)
	if err != nil {
		report = accountUsageError(config.Source, err, providers.AccountUsage{})
	}
	report.Provider = config.Source
	report.AccountID = state.id
	report.AccountLabel = config.Label
	report.SourceLabel = stringPointer(config.Region + " · " + config.Meter)
	report.FetchedAt = stringPointer(time.Now().UTC().Format(time.RFC3339Nano))
	current := s.store.LoadDaemonConfig()
	// Re-evaluate through the same strict decoder; edits/removal cannot publish a
	// response from the old integration, and do not cause a second request.
	valid := false
	for _, candidate := range usageIntegrationSources(nil, current["usageIntegrations"]) {
		if candidate.ID == source.ID && candidate.Integration != nil {
			next, _ := json.Marshal(candidate.Integration)
			valid = string(next) == scope
		}
	}
	s.accountUsageMu.Lock()
	if !valid || s.externalUsageReports[source.ID] != state || state.generation != generation {
		s.accountUsageMu.Unlock()
		return s.providerAccountUsage(ctx, source.ID, false)
	}
	// External failures never carry lastSuccessful across a possible key-file
	// rotation. The next explicit refresh is the only way to populate a new report.
	state.reports = []providers.AccountUsage{report}
	s.accountUsageMu.Unlock()
	return []providers.AccountUsage{report}
}
