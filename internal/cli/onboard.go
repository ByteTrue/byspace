package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/store"
)

// `byspace onboard` writes a working configuration in one step.
//
// Ported from commands/onboard.ts. The wizard exists because a first run has several decisions
// that all have to be right before anything works — listen address, relay endpoints, Web base URL, CORS origin,
// MCP injection — and discovering them one failure at a time is a bad introduction. Every flag is
// optional; the defaults are what a single-machine setup wants, and running it again with one
// flag changed is how the user fixes it.

// relayEndpoint is the parsed --relay-endpoint value.
type relayEndpoint struct {
	endpoint string
	useTLS   bool
}

// parseRelayEndpoint accepts host[:port] or ws(s):// URLs and normalizes them through the same
// store policy the daemon and web settings use.
func parseRelayEndpoint(raw string) (relayEndpoint, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return relayEndpoint{}, errors.New("--relay-endpoint requires a value")
	}
	impliedTLS := store.RelayAddressImpliesTLS(trimmed)
	endpoint, useTLS, err := store.NormalizeRelayAddress(trimmed, &impliedTLS)
	if err != nil {
		return relayEndpoint{}, fmt.Errorf("invalid --relay-endpoint value: %s: %w", raw, err)
	}
	return relayEndpoint{endpoint: endpoint, useTLS: useTLS}, nil
}

// officialRelayID returns the official endpoint's stable id unless a customized entry already
// holds it; in that case the hosted entry gets a fresh id instead of colliding or overwriting it.
func officialRelayID(existing []store.RelayEndpoint) string {
	for _, endpoint := range existing {
		if endpoint.ID == store.OfficialRelayEndpointID {
			return store.NewRelayEndpointID()
		}
	}
	return store.OfficialRelayEndpointID
}

func relayLabelForEndpoint(endpoint string) string {
	host, _, err := net.SplitHostPort(endpoint)
	if err != nil || strings.TrimSpace(host) == "" {
		return "Relay"
	}
	if endpoint == store.DefaultRelayAddress {
		return store.OfficialRelayLabel
	}
	return host
}

// runOnboard writes the configuration.
func runOnboard(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("onboard", flag.ContinueOnError)
	homeDir := fs.String("home", "", "byspace home directory")
	listen := fs.String("listen", "", "daemon listen address")
	port := fs.Int("port", 0, "daemon port")
	relayOn := fs.Bool("relay", false, "enable the official hosted relay endpoint")
	noRelay := fs.Bool("no-relay", false, "disable every relay endpoint")
	relayEndpointFlag := fs.String("relay-endpoint", "", "add or update a relay endpoint (host[:port] or ws(s)://host[:port])")
	webOrigin := fs.String("web-origin", "", "canonical Web base URL that pairing links open")
	if err := fs.Parse(args); err != nil {
		return err
	}

	// Contradictory combinations are rejected rather than resolved by precedence: silently
	// picking one leaves the user with a config they did not ask for.
	if *listen != "" && *port != 0 {
		return errors.New("cannot use --listen and --port together")
	}
	if *noRelay && *relayEndpointFlag != "" {
		return errors.New("cannot use --no-relay together with --relay-endpoint")
	}
	if *relayOn && *noRelay {
		return errors.New("cannot use --relay together with --no-relay")
	}
	if *relayOn && *relayEndpointFlag != "" {
		return errors.New("cannot use --relay together with --relay-endpoint")
	}

	resolvedHome, err := home.Resolve(*homeDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(resolvedHome, 0o700); err != nil {
		return err
	}

	st := store.New(resolvedHome)
	patch := map[string]any{}

	if *listen != "" {
		patch["bindAddress"] = *listen
	} else if *port != 0 {
		patch["bindAddress"] = fmt.Sprintf("127.0.0.1:%d", *port)
	}

	endpoints, endpointsErr := store.RelayEndpointsFromConfig(st.LoadDaemonConfig())
	if endpointsErr != nil {
		return endpointsErr
	}
	relayTouched := false
	// --relay-endpoint adds or updates that persisted endpoint and enables it. It does not replace
	// the other configured endpoints: the list is daemon-wide and managed as a set.
	if *relayEndpointFlag != "" {
		target, parseErr := parseRelayEndpoint(*relayEndpointFlag)
		if parseErr != nil {
			return parseErr
		}
		updated := false
		for i := range endpoints {
			if endpoints[i].Address != target.endpoint {
				continue
			}
			endpoints[i].UseTLS = target.useTLS
			endpoints[i].Enabled = true
			updated = true
			break
		}
		if !updated {
			endpoint := store.RelayEndpoint{
				ID:      store.NewRelayEndpointID(),
				Label:   relayLabelForEndpoint(target.endpoint),
				Address: target.endpoint,
				UseTLS:  target.useTLS,
				Enabled: true,
			}
			if endpoint.Address == store.DefaultRelayAddress {
				endpoint.ID = officialRelayID(endpoints)
				endpoint.Label = store.OfficialRelayLabel
			}
			endpoints = append(endpoints, endpoint)
		}
		relayTouched = true
	} else if *noRelay {
		for i := range endpoints {
			endpoints[i].Enabled = false
		}
		relayTouched = true
	} else if *relayOn {
		enabledOfficial := false
		for i := range endpoints {
			if endpoints[i].Address == store.DefaultRelayAddress {
				endpoints[i].Enabled = true
				enabledOfficial = true
				break
			}
		}
		if !enabledOfficial {
			official := store.OfficialRelayEndpoint()
			official.ID = officialRelayID(endpoints)
			official.Enabled = true
			endpoints = append(endpoints, official)
		}
		relayTouched = true
	}
	if relayTouched {
		patch["relayEndpoints"] = store.RelayEndpointsToAny(endpoints)
	}

	if *webOrigin != "" {
		origin := strings.TrimRight(strings.TrimSpace(*webOrigin), "/")
		if origin == "" {
			return errors.New("--web-origin requires a URL")
		}
		patch["app"] = map[string]any{"baseUrl": origin}
		existing := daemonConfigSection(st, "cors")
		origins, _ := existing["allowedOrigins"].([]any)
		merged := make([]any, 0, len(origins)+1)
		seen := false
		for _, item := range origins {
			if text, ok := item.(string); ok && text == origin {
				seen = true
			}
			merged = append(merged, item)
		}
		if !seen {
			merged = append(merged, origin)
		}
		patch["cors"] = map[string]any{"allowedOrigins": merged}
	}

	if _, err := st.SaveDaemonConfigChecked(patch); err != nil {
		return err
	}

	fmt.Fprintf(stdout, "bySpace home: %s\n", resolvedHome)
	fmt.Fprintf(stdout, "config:       %s\n", filepath.Join(resolvedHome, home.ConfigFilename))
	if address, ok := patch["bindAddress"].(string); ok {
		fmt.Fprintf(stdout, "listen:       %s\n", address)
	}
	if relayTouched {
		enabled := make([]string, 0, len(endpoints))
		for _, endpoint := range endpoints {
			if endpoint.Enabled {
				enabled = append(enabled, fmt.Sprintf("%s (%s)", endpoint.Label, endpoint.Address))
			}
		}
		if len(enabled) > 0 {
			fmt.Fprintf(stdout, "relay:        enabled %s\n", strings.Join(enabled, ", "))
		} else {
			fmt.Fprintln(stdout, "relay:        disabled")
		}
	}
	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "Next: byspace daemon start, then open the web UI.")
	return nil
}

// daemonConfigSection reads one top-level section of the stored config.
func daemonConfigSection(st *store.Store, key string) map[string]any {
	cfg := st.LoadDaemonConfig()
	if cfg == nil {
		return map[string]any{}
	}
	section, ok := cfg[key].(map[string]any)
	if !ok {
		return map[string]any{}
	}
	return section
}
