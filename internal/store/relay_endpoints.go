package store

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

const (
	OfficialRelayEndpointID = "relay_official"
	OfficialRelayLabel      = "Official relay"
	DefaultRelayAddress     = "app.byspace.cc.cd:443"
)

// RelayEndpoint is one daemon-wide Relay server the daemon attaches to.
//
// Address is the client-facing address clients dial. InternalAddress is the optional address the
// daemon itself dials when the relay is reachable on a private network; nil means Address.
type RelayEndpoint struct {
	ID              string  `json:"id"`
	Label           string  `json:"label"`
	Address         string  `json:"address"`
	UseTLS          bool    `json:"useTls"`
	InternalAddress *string `json:"internalAddress"`
	InternalUseTLS  *bool   `json:"internalUseTls"`
	Enabled         bool    `json:"enabled"`
}

// OfficialRelayEndpoint returns the pre-populated hosted relay entry.
func OfficialRelayEndpoint() RelayEndpoint {
	return RelayEndpoint{
		ID:      OfficialRelayEndpointID,
		Label:   OfficialRelayLabel,
		Address: DefaultRelayAddress,
		UseTLS:  true,
		Enabled: false,
	}
}

func DefaultRelayEndpoints() []RelayEndpoint {
	return []RelayEndpoint{OfficialRelayEndpoint()}
}

// NewRelayEndpointID generates an opaque stable endpoint identity.
func NewRelayEndpointID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "relay_" + hex.EncodeToString(b[:])
}

// RelayEndpointsFromConfig reads the endpoint list from a daemon config map. An absent key means
// the pre-populated official entry; an explicitly empty list stays empty.
func RelayEndpointsFromConfig(cfg map[string]any) []RelayEndpoint {
	if cfg == nil {
		return DefaultRelayEndpoints()
	}
	raw, present := cfg["relayEndpoints"]
	if !present || raw == nil {
		return DefaultRelayEndpoints()
	}
	endpoints, err := ParseRelayEndpoints(raw)
	if err != nil {
		return []RelayEndpoint{}
	}
	return endpoints
}

// ParseRelayEndpoints validates and normalizes a persisted or wire endpoint list.
func ParseRelayEndpoints(raw any) ([]RelayEndpoint, error) {
	items, ok := raw.([]any)
	if !ok {
		if typed, typedOK := raw.([]RelayEndpoint); typedOK {
			items = make([]any, len(typed))
			for i, endpoint := range typed {
				items[i] = relayEndpointToMap(endpoint)
			}
		} else if maps, mapsOK := raw.([]map[string]any); mapsOK {
			items = make([]any, len(maps))
			for i, endpoint := range maps {
				items[i] = endpoint
			}
		} else {
			return nil, fmt.Errorf("relayEndpoints: must be a list")
		}
	}
	out := make([]RelayEndpoint, 0, len(items))
	seenIDs := make(map[string]bool, len(items))
	seenAddresses := make(map[string]bool, len(items))
	for index, item := range items {
		entry, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("relayEndpoints[%d]: must be an object", index)
		}
		endpoint, err := parseRelayEndpointMap(entry, index)
		if err != nil {
			return nil, err
		}
		if seenIDs[endpoint.ID] {
			return nil, fmt.Errorf("relayEndpoints: duplicate endpoint id %q", endpoint.ID)
		}
		seenIDs[endpoint.ID] = true
		if seenAddresses[endpoint.Address] {
			return nil, fmt.Errorf("relayEndpoints: duplicate endpoint address %q", endpoint.Address)
		}
		seenAddresses[endpoint.Address] = true
		out = append(out, endpoint)
	}
	return out, nil
}

func parseRelayEndpointMap(entry map[string]any, index int) (RelayEndpoint, error) {
	prefix := fmt.Sprintf("relayEndpoints[%d]", index)
	idRaw, ok := entry["id"].(string)
	if !ok || strings.TrimSpace(idRaw) == "" {
		return RelayEndpoint{}, fmt.Errorf("%s.id: must be a non-empty string", prefix)
	}
	labelRaw, ok := entry["label"].(string)
	if !ok || strings.TrimSpace(labelRaw) == "" {
		return RelayEndpoint{}, fmt.Errorf("%s.label: must be a non-empty string", prefix)
	}
	addressRaw, ok := entry["address"].(string)
	if !ok {
		return RelayEndpoint{}, fmt.Errorf("%s.address: must be a string", prefix)
	}
	var useTLSPtr *bool
	if raw, present := entry["useTls"]; present && raw != nil {
		value, isBool := raw.(bool)
		if !isBool {
			return RelayEndpoint{}, fmt.Errorf("%s.useTls: must be a boolean", prefix)
		}
		useTLSPtr = &value
	}
	if useTLSPtr == nil {
		inferred := relayAddressImpliesTLS(addressRaw)
		useTLSPtr = &inferred
	}
	address, useTLS, err := NormalizeRelayAddress(addressRaw, useTLSPtr)
	if err != nil {
		return RelayEndpoint{}, fmt.Errorf("%s.address: %w", prefix, err)
	}

	var internalAddress *string
	var internalUseTLS *bool
	if raw, present := entry["internalAddress"]; present && raw != nil {
		value, isString := raw.(string)
		if !isString {
			return RelayEndpoint{}, fmt.Errorf("%s.internalAddress: must be a string or null", prefix)
		}
		if strings.TrimSpace(value) != "" {
			var internalTLSPtr *bool
			if tlsRaw, tlsPresent := entry["internalUseTls"]; tlsPresent && tlsRaw != nil {
				tlsValue, isBool := tlsRaw.(bool)
				if !isBool {
					return RelayEndpoint{}, fmt.Errorf("%s.internalUseTls: must be a boolean or null", prefix)
				}
				internalTLSPtr = &tlsValue
			}
			if internalTLSPtr == nil {
				inferred := relayAddressImpliesTLS(value)
				internalTLSPtr = &inferred
			}
			normalizedInternal, internalTLS, internalErr := NormalizeRelayAddress(value, internalTLSPtr)
			if internalErr != nil {
				return RelayEndpoint{}, fmt.Errorf("%s.internalAddress: %w", prefix, internalErr)
			}
			internalAddress = &normalizedInternal
			internalUseTLS = &internalTLS
		}
	}
	if raw, present := entry["internalUseTls"]; present && raw != nil && internalAddress == nil {
		if _, isBool := raw.(bool); !isBool {
			return RelayEndpoint{}, fmt.Errorf("%s.internalUseTls: must be a boolean or null", prefix)
		}
	}

	enabled := false
	if raw, present := entry["enabled"]; present && raw != nil {
		value, isBool := raw.(bool)
		if !isBool {
			return RelayEndpoint{}, fmt.Errorf("%s.enabled: must be a boolean", prefix)
		}
		enabled = value
	}
	return RelayEndpoint{
		ID:              strings.TrimSpace(idRaw),
		Label:           strings.TrimSpace(labelRaw),
		Address:         address,
		UseTLS:          useTLS,
		InternalAddress: internalAddress,
		InternalUseTLS:  internalUseTLS,
		Enabled:         enabled,
	}, nil
}

// NormalizeRelayAddress accepts host:port or ws(s):// (and http(s)://) URLs and returns the
// canonical host:port plus resolved TLS flag. Hostnames are lowercased so equivalent spellings
// collide as duplicates.
func NormalizeRelayAddress(raw string, useTLS *bool) (string, bool, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false, fmt.Errorf("must not be empty")
	}
	if strings.Contains(trimmed, "://") {
		parsed, err := url.Parse(trimmed)
		if err != nil || parsed.Hostname() == "" {
			return "", false, fmt.Errorf("invalid relay address %q", raw)
		}
		if parsed.User != nil {
			return "", false, fmt.Errorf("relay address must not include user info")
		}
		if parsed.RawQuery != "" || parsed.Fragment != "" {
			return "", false, fmt.Errorf("relay address must not include a query or fragment")
		}
		scheme := strings.ToLower(parsed.Scheme)
		var schemeTLS bool
		switch scheme {
		case "ws", "http":
			schemeTLS = false
		case "wss", "https":
			schemeTLS = true
		default:
			return "", false, fmt.Errorf("unsupported relay address scheme %q", parsed.Scheme)
		}
		// A ws(s):// URL names its own scheme; the scheme wins over a stale TLS switch so
		// equivalent addresses normalize to the same endpoint.
		resolvedTLS := schemeTLS
		port := parsed.Port()
		if port == "" {
			port = defaultRelayPort(resolvedTLS)
		}
		if err := validateRelayPort(port); err != nil {
			return "", false, err
		}
		host := strings.ToLower(strings.Trim(parsed.Hostname(), "[]"))
		if host == "" {
			return "", false, fmt.Errorf("relay address host is required")
		}
		return net.JoinHostPort(host, port), resolvedTLS, nil
	}

	hostPort := trimmed
	var host, port string
	if strings.HasPrefix(hostPort, "[") {
		end := strings.Index(hostPort, "]")
		if end < 0 {
			return "", false, fmt.Errorf("invalid IPv6 relay address %q", raw)
		}
		host = hostPort[1:end]
		rest := hostPort[end+1:]
		if rest != "" {
			if !strings.HasPrefix(rest, ":") {
				return "", false, fmt.Errorf("invalid relay address %q", raw)
			}
			port = rest[1:]
		}
	} else if strings.Count(hostPort, ":") > 1 {
		return "", false, fmt.Errorf("wrap IPv6 relay hosts in brackets, e.g. [::1]:8087")
	} else if index := strings.LastIndex(hostPort, ":"); index >= 0 {
		host = hostPort[:index]
		port = hostPort[index+1:]
	} else {
		host = hostPort
	}
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" || strings.ContainsAny(host, " \t\r\n/?#") {
		return "", false, fmt.Errorf("invalid relay address %q", raw)
	}
	resolvedTLS := false
	if useTLS != nil {
		resolvedTLS = *useTLS
	}
	if port == "" {
		port = defaultRelayPort(resolvedTLS)
	}
	if err := validateRelayPort(port); err != nil {
		return "", false, err
	}
	return net.JoinHostPort(host, port), resolvedTLS, nil
}

func defaultRelayPort(useTLS bool) string {
	if useTLS {
		return "443"
	}
	return "80"
}

func validateRelayPort(port string) error {
	parsed, err := strconv.Atoi(port)
	if err != nil || parsed < 1 || parsed > 65535 {
		return fmt.Errorf("relay port must be between 1 and 65535")
	}
	return nil
}

func relayAddressImpliesTLS(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(trimmed), "wss://") ||
		strings.HasPrefix(strings.ToLower(trimmed), "https://") {
		return true
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "ws://") ||
		strings.HasPrefix(strings.ToLower(trimmed), "http://") {
		return false
	}
	if _, port, err := net.SplitHostPort(trimmed); err == nil {
		return port == "443"
	}
	return true
}

// RelayEndpointsToAny serializes endpoints into the generic map list stored in config.json and
// carried by the daemon config view.
func RelayEndpointsToAny(endpoints []RelayEndpoint) []any {
	out := make([]any, 0, len(endpoints))
	for _, endpoint := range endpoints {
		out = append(out, relayEndpointToMap(endpoint))
	}
	return out
}

func relayEndpointToMap(endpoint RelayEndpoint) map[string]any {
	entry := map[string]any{
		"id":              endpoint.ID,
		"label":           endpoint.Label,
		"address":         endpoint.Address,
		"useTls":          endpoint.UseTLS,
		"internalAddress": nil,
		"internalUseTls":  nil,
		"enabled":         endpoint.Enabled,
	}
	if endpoint.InternalAddress != nil {
		entry["internalAddress"] = *endpoint.InternalAddress
	}
	if endpoint.InternalUseTLS != nil {
		entry["internalUseTls"] = *endpoint.InternalUseTLS
	}
	return entry
}

// HasEnabledRelayEndpoint reports whether any endpoint in the list is enabled.
func HasEnabledRelayEndpoint(endpoints []RelayEndpoint) bool {
	for _, endpoint := range endpoints {
		if endpoint.Enabled {
			return true
		}
	}
	return false
}

// EffectiveRelayDial returns the address and TLS setting the daemon dials for an endpoint.
func (e RelayEndpoint) EffectiveRelayDial() (string, bool) {
	if e.InternalAddress != nil && strings.TrimSpace(*e.InternalAddress) != "" {
		tls := e.UseTLS
		if e.InternalUseTLS != nil {
			tls = *e.InternalUseTLS
		}
		return *e.InternalAddress, tls
	}
	return e.Address, e.UseTLS
}
