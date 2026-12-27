package server

import (
	"sort"

	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/providers"
)

// sessionProvider selects a configured client without probing or inventing a command.
// Optional clients exist only after opt-in; a filter is not itself configuration.
func (s *Server) sessionProvider(id string) (providers.ProviderSpec, error) {
	resolved, err := selectProvider(id, s.store.LoadDaemonConfig())
	return resolved.Spec(), err
}

func (s *Server) sessionProviderIDs() []string {
	return sessionProviderIDs(s.store.LoadDaemonConfig())
}

func sessionProviderIDs(cfg map[string]any) []string {
	ids := providers.ServedProviderIDs()
	for id := range providersFromConfig(cfg) {
		ids[id] = true
	}
	out := make([]string, 0, len(ids))
	for id := range ids {
		resolved, err := selectProvider(id, cfg)
		if err != nil {
			continue
		}
		driver, ok := providers.DriverForProtocol(resolved.Spec().Protocol)
		if ok && driver.SupportsSessionListing() {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func (s *Server) piHistoryOptions(provider, cwd string, limit int) (pi.HistoryOptions, error) {
	resolved, err := selectProvider(provider, s.store.LoadDaemonConfig())
	if err != nil {
		return pi.HistoryOptions{}, err
	}
	return providers.PiHistoryOptionsFor(s.providerLaunchConfig(provider, resolved.Config(), cwd), resolved.Spec(), limit)
}

func (s *Server) claudeHistoryDirectory(provider string) string {
	return providers.ClaudeHistoryRoot(s.providerLaunchConfig(provider, s.providerConfigFor(provider), ""))
}
