package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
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

// parseRelayEndpoint accepts host[:port] or ws(s)://host[:port].
//
// The scheme implies useTls, and a missing port defaults to 443 for TLS and 80 otherwise — which
// is why the scheme has to be read before the port is defaulted.
func parseRelayEndpoint(raw string) (relayEndpoint, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return relayEndpoint{}, errors.New("--relay-endpoint requires a value")
	}

	scheme := ""
	hostPort := trimmed
	for _, candidate := range []string{"wss", "ws", "https", "http"} {
		prefix := candidate + "://"
		if strings.HasPrefix(trimmed, prefix) {
			scheme = candidate
			hostPort = strings.TrimRight(strings.TrimPrefix(trimmed, prefix), "/")
			break
		}
	}

	defaultPort := func() int {
		if scheme == "ws" || scheme == "http" {
			return 80
		}
		return 443
	}

	var host, portText string
	if strings.HasPrefix(hostPort, "[") {
		// An IPv6 literal keeps its brackets; the port follows the closing bracket.
		end := strings.Index(hostPort, "]")
		if end < 0 {
			return relayEndpoint{}, fmt.Errorf("invalid --relay-endpoint value: %s (expected [host]:port)", raw)
		}
		host = hostPort[:end+1]
		rest := hostPort[end+1:]
		if rest != "" {
			if !strings.HasPrefix(rest, ":") {
				return relayEndpoint{}, fmt.Errorf("invalid --relay-endpoint value: %s (expected [host]:port)", raw)
			}
			portText = rest[1:]
		}
	} else if index := strings.LastIndex(hostPort, ":"); index >= 0 {
		host = hostPort[:index]
		portText = hostPort[index+1:]
		if strings.Contains(host, ":") {
			return relayEndpoint{}, fmt.Errorf(
				"invalid --relay-endpoint value: %s (wrap IPv6 hosts in brackets, e.g. [::1]:8081)", raw)
		}
	} else {
		host = hostPort
	}

	port := defaultPort()
	if portText != "" {
		parsed, err := strconv.Atoi(portText)
		if err != nil || parsed < 1 || parsed > 65535 {
			return relayEndpoint{}, fmt.Errorf(
				"invalid --relay-endpoint value: %s (expected host[:port] or ws(s)://host[:port])", raw)
		}
		port = parsed
	}
	if host == "" {
		return relayEndpoint{}, fmt.Errorf(
			"invalid --relay-endpoint value: %s (expected host[:port] or ws(s)://host[:port])", raw)
	}

	useTLS := port == 443
	if scheme != "" {
		useTLS = scheme == "wss" || scheme == "https"
	}
	return relayEndpoint{endpoint: net.JoinHostPort(strings.ToLower(strings.Trim(host, "[]")), strconv.Itoa(port)), useTLS: useTLS}, nil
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

	endpoints := store.RelayEndpointsFromConfig(st.LoadDaemonConfig())
	relayTouched := false
	// --relay-endpoint adds or updates that persisted endpoint and enables it. It does not replace
	// the other configured endpoints: the list is daemon-wide and managed as a set.
	if *relayEndpointFlag != "" {
		target, parseErr := parseRelayEndpoint(*relayEndpointFlag)
		if parseErr != nil {
			return parseErr
		}
		if normalized, resolvedTLS, normErr := store.NormalizeRelayAddress(target.endpoint, &target.useTLS); normErr == nil {
			target.endpoint = normalized
			target.useTLS = resolvedTLS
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
				endpoint.ID = store.OfficialRelayEndpointID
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
			if endpoints[i].ID == store.OfficialRelayEndpointID || endpoints[i].Address == store.DefaultRelayAddress {
				endpoints[i].Enabled = true
				enabledOfficial = true
				break
			}
		}
		if !enabledOfficial {
			official := store.OfficialRelayEndpoint()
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
		patch["app"] = map[string]any{"baseUrl": origin}
		existing := daemonConfigSection(st, "cors")
		origins, _ := existing["allowedOrigins"].([]any)
		merged := make([]any, 0, len(origins)+1)
		seen := false
		for _, item := range origins {
			if text, ok := item.(string); ok && text == *webOrigin {
				seen = true
			}
			merged = append(merged, item)
		}
		if !seen {
			merged = append(merged, *webOrigin)
		}
		patch["cors"] = map[string]any{"allowedOrigins": merged}
	}

	if _, err := st.SaveDaemonConfigChecked(patch); err != nil {
		return err
	}

	fmt.Fprintf(stdout, "bySpace home: %s\n", resolvedHome)
	fmt.Fprintf(stdout, "config:       %s\n", filepath.Join(resolvedHome, "config.json"))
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
