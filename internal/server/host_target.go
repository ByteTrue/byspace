package server

import (
	"encoding/base64"
	"encoding/json"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// hostTarget is the parsed form of a connected-host connection string. The raw connection is
// private to the daemon and never appears in summaries or errors.
type hostTarget struct {
	kind        string // "socket", "unix", "relay", "ssh", "pipe"
	url         string
	socketPath  string
	password    string
	invite      string
	description string
	relay       *hostRelayOffer
	sshHost     string // user@host as passed to OpenSSH (no brackets around IPv6)
	sshPort     string
	daemonPort  string
}

type hostRelayOffer struct {
	Version             int // 2 or 3
	ServerID            string
	DaemonPublicKeyB64  string
	Endpoint            string
	UseTLS              bool
	RouteID             string
	MinimumSecurityMode string // "" or "protected"
	Label               string
	Invite              string
}

var hostEndpointPattern = regexp.MustCompile(`^(?:[a-zA-Z0-9_][a-zA-Z0-9_.-]*|\[[0-9a-fA-F:.]+\]):[0-9]{1,5}$`)
var hostRelayRoutePattern = regexp.MustCompile(`^rt-[a-z2-7]{52}$`)

func invalidHostConnection() error {
	return &hostError{
		code:    "invalid_connection",
		message: "Invalid host connection. Use host:port, ws(s)://, tcp://, unix://, pipe://, ssh:// or a pairing URL.",
	}
}

func parseHostTarget(input string) (*hostTarget, error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return nil, invalidHostConnection()
	}
	switch {
	case strings.HasPrefix(trimmed, "ssh://"):
		return parseSSHHostTarget(trimmed)
	case strings.HasPrefix(trimmed, "relay://") || strings.Contains(trimmed, "#connect="):
		return parseRelayHostTarget(trimmed)
	case strings.Contains(trimmed, "#offer="):
		return parseOfferHostTarget(trimmed)
	case strings.HasPrefix(trimmed, "unix://") || strings.HasPrefix(trimmed, "pipe://") ||
		strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "~") ||
		strings.HasPrefix(strings.ToLower(trimmed), `\\.\pipe\`):
		socketPath := trimmed
		for _, prefix := range []string{"unix://", "pipe://"} {
			if strings.HasPrefix(socketPath, prefix) {
				socketPath = socketPath[len(prefix):]
				break
			}
		}
		if socketPath == "" || socketPath == "~" || strings.ContainsRune(socketPath, '\x00') {
			return nil, invalidHostConnection()
		}
		pipe := strings.HasPrefix(trimmed, "pipe://") ||
			strings.HasPrefix(strings.ToLower(trimmed), `\\.\pipe\`)
		kind := "unix"
		description := "unix://" + socketPath
		if pipe {
			kind = "pipe"
			description = "pipe://" + socketPath
		}
		return &hostTarget{kind: kind, socketPath: socketPath, description: description}, nil
	case strings.HasPrefix(trimmed, "tcp://"):
		return parseTCPHostTarget(trimmed)
	case strings.HasPrefix(trimmed, "ws://") || strings.HasPrefix(trimmed, "wss://"):
		return parseWebSocketHostTarget(trimmed)
	case strings.Contains(trimmed, "://"):
		return nil, invalidHostConnection()
	default:
		if isDecimalDigits(trimmed) {
			if err := validateHostEndpoint("127.0.0.1:" + trimmed); err != nil {
				return nil, err
			}
			trimmed = "127.0.0.1:" + trimmed
		}
		if err := validateHostEndpoint(trimmed); err != nil {
			return nil, err
		}
		return &hostTarget{
			kind:        "socket",
			url:         "ws://" + trimmed + "/ws",
			description: "tcp://" + trimmed,
		}, nil
	}
}

func isDecimalDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func validateHostEndpoint(endpoint string) error {
	if !hostEndpointPattern.MatchString(endpoint) {
		return invalidHostConnection()
	}
	parsed, err := url.Parse("http://" + endpoint)
	if err != nil || parsed.Hostname() == "" || parsed.Port() == "" {
		return invalidHostConnection()
	}
	if isUnspecifiedHost(parsed.Hostname()) {
		return invalidHostConnection()
	}
	if err := validateHostPort(parsed.Port()); err != nil {
		return err
	}
	return nil
}

func validateHostPort(portText string) error {
	if !isDecimalDigits(portText) {
		return invalidHostConnection()
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return invalidHostConnection()
	}
	return nil
}

func normalizeHostEndpoint(endpoint string) (string, error) {
	if err := validateHostEndpoint(endpoint); err != nil {
		return "", err
	}
	parsed, err := url.Parse("http://" + endpoint)
	if err != nil {
		return "", invalidHostConnection()
	}
	return parsed.Host, nil
}

func parseQueryForTarget(uri *url.URL) (url.Values, error) {
	values, err := url.ParseQuery(uri.RawQuery)
	if err != nil {
		return nil, invalidHostConnection()
	}
	return values, nil
}

func singleQueryValue(values url.Values, key string) (string, bool, error) {
	list, ok := values[key]
	if !ok {
		return "", false, nil
	}
	if len(list) > 1 {
		return "", false, invalidHostConnection()
	}
	return list[0], true, nil
}

func rejectUnknownQueryKeys(values url.Values, allowed ...string) error {
	for key := range values {
		known := false
		for _, candidate := range allowed {
			if key == candidate {
				known = true
				break
			}
		}
		if !known {
			return invalidHostConnection()
		}
	}
	return nil
}

func rejectDuplicateQueryValues(values url.Values, keys ...string) error {
	for _, key := range keys {
		if len(values[key]) > 1 {
			return invalidHostConnection()
		}
	}
	return nil
}

func parseTCPHostTarget(input string) (*hostTarget, error) {
	uri, err := url.Parse(input)
	if err != nil || uri.Scheme != "tcp" || uri.Hostname() == "" || uri.Port() == "" {
		return nil, invalidHostConnection()
	}
	if uri.User != nil || uri.Fragment != "" || (uri.Path != "" && uri.Path != "/") {
		return nil, invalidHostConnection()
	}
	query, err := parseQueryForTarget(uri)
	if err != nil {
		return nil, err
	}
	if err := rejectDuplicateQueryValues(query, "password", "invite", "ssl"); err != nil {
		return nil, err
	}
	if err := rejectUnknownQueryKeys(query, "password", "invite", "ssl"); err != nil {
		return nil, err
	}
	endpoint, err := normalizeHostEndpoint(uri.Host)
	if err != nil {
		return nil, err
	}
	useTLS := query.Get("ssl") == "true"
	scheme := "ws"
	if useTLS {
		scheme = "wss"
	}
	return &hostTarget{
		kind:        "socket",
		url:         scheme + "://" + endpoint + "/ws",
		password:    query.Get("password"),
		invite:      query.Get("invite"),
		description: "tcp://" + endpoint,
	}, nil
}

func parseWebSocketHostTarget(input string) (*hostTarget, error) {
	uri, err := url.Parse(input)
	if err != nil || (uri.Scheme != "ws" && uri.Scheme != "wss") || uri.Hostname() == "" {
		return nil, invalidHostConnection()
	}
	if isUnspecifiedHost(uri.Hostname()) {
		return nil, invalidHostConnection()
	}
	if uri.User != nil || uri.Fragment != "" {
		return nil, invalidHostConnection()
	}
	if uri.Port() != "" {
		if err := validateHostPort(uri.Port()); err != nil {
			return nil, err
		}
	}
	query, err := parseQueryForTarget(uri)
	if err != nil {
		return nil, err
	}
	if err := rejectDuplicateQueryValues(query, "password", "invite"); err != nil {
		return nil, err
	}
	if err := rejectUnknownQueryKeys(query, "password", "invite"); err != nil {
		return nil, err
	}
	password := query.Get("password")
	invite := query.Get("invite")
	description := uri.Scheme + "://" + uri.Host
	clean := *uri
	nextQuery := clean.Query()
	nextQuery.Del("password")
	nextQuery.Del("invite")
	clean.RawQuery = nextQuery.Encode()
	if clean.Path == "" || clean.Path == "/" {
		clean.Path = "/ws"
	}
	return &hostTarget{
		kind:        "socket",
		url:         clean.String(),
		password:    password,
		invite:      invite,
		description: description,
	}, nil
}

func parseRelayHostTarget(input string) (*hostTarget, error) {
	trimmed := strings.TrimSpace(input)
	connectIndex := strings.Index(trimmed, "#connect=")
	uriText := trimmed
	if connectIndex >= 0 {
		decoded, err := url.PathUnescape(trimmed[connectIndex+len("#connect="):])
		if err != nil {
			return nil, invalidHostConnection()
		}
		uriText = decoded
	}
	uri, err := url.Parse(uriText)
	if err != nil || uri.Scheme != "relay" || uri.Hostname() == "" || uri.Port() == "" || uri.User != nil || uri.Fragment != "" {
		return nil, invalidHostConnection()
	}
	serverID, err := url.PathUnescape(strings.TrimPrefix(uri.Path, "/"))
	if err != nil || serverID == "" || strings.Contains(serverID, "/") {
		return nil, invalidHostConnection()
	}
	query, err := parseQueryForTarget(uri)
	if err != nil {
		return nil, err
	}
	if err := rejectDuplicateQueryValues(query, "key", "password", "invite", "ssl", "route", "security", "label"); err != nil {
		return nil, err
	}
	if err := rejectUnknownQueryKeys(query, "key", "password", "invite", "ssl", "route", "security", "label"); err != nil {
		return nil, err
	}
	key := query.Get("key")
	if key == "" {
		return nil, invalidHostConnection()
	}
	endpoint, err := normalizeHostEndpoint(uri.Host)
	if err != nil {
		return nil, err
	}
	security := query.Get("security")
	if _, present := query["security"]; present && security != "protected" {
		return nil, invalidHostConnection()
	}
	routeID := query.Get("route")
	if _, present := query["route"]; present && !hostRelayRoutePattern.MatchString(routeID) {
		return nil, invalidHostConnection()
	}
	version := 2
	if routeID != "" {
		version = 3
	}
	invite := query.Get("invite")
	offer := &hostRelayOffer{
		Version:            version,
		ServerID:           serverID,
		DaemonPublicKeyB64: key,
		Endpoint:           endpoint,
		UseTLS:             query.Get("ssl") == "true",
		RouteID:            routeID,
		Label:              strings.TrimSpace(query.Get("label")),
		Invite:             invite,
	}
	if security == "protected" {
		offer.MinimumSecurityMode = "protected"
	}
	return &hostTarget{
		kind:        "relay",
		relay:       offer,
		password:    query.Get("password"),
		invite:      invite,
		description: "relay://" + endpoint + "/" + url.PathEscape(serverID),
	}, nil
}

func decodeOfferPayload(encoded string) ([]byte, error) {
	if encoded == "" {
		return nil, invalidHostConnection()
	}
	if decoded, err := base64.RawURLEncoding.DecodeString(encoded); err == nil {
		return decoded, nil
	}
	decoded, err := base64.URLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, invalidHostConnection()
	}
	return decoded, nil
}

func offerStringField(fields map[string]json.RawMessage, key string, required bool) (string, bool, error) {
	raw, ok := fields[key]
	if !ok {
		if required {
			return "", false, invalidHostConnection()
		}
		return "", false, nil
	}
	if strings.TrimSpace(string(raw)) == "null" {
		return "", true, invalidHostConnection()
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", true, invalidHostConnection()
	}
	if required && value == "" {
		return "", true, invalidHostConnection()
	}
	return value, true, nil
}

func parseOfferHostTarget(input string) (*hostTarget, error) {
	idx := strings.Index(input, "#offer=")
	if idx < 0 {
		return nil, invalidHostConnection()
	}
	encoded := strings.TrimSpace(input[idx+len("#offer="):])
	decoded, err := decodeOfferPayload(encoded)
	if err != nil {
		return nil, invalidHostConnection()
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(decoded, &fields); err != nil || fields == nil {
		return nil, invalidHostConnection()
	}
	versionRaw, ok := fields["v"]
	if !ok {
		return nil, invalidHostConnection()
	}
	var version int
	if err := json.Unmarshal(versionRaw, &version); err != nil || (version != 2 && version != 3) {
		return nil, invalidHostConnection()
	}
	serverID, _, err := offerStringField(fields, "serverId", true)
	if err != nil {
		return nil, err
	}
	key, _, err := offerStringField(fields, "daemonPublicKeyB64", true)
	if err != nil {
		return nil, err
	}
	security := ""
	if value, present, err := offerStringField(fields, "minimumSecurityMode", false); err != nil {
		return nil, err
	} else if present {
		if value != "protected" {
			return nil, invalidHostConnection()
		}
		security = value
	}
	invite := ""
	if value, present, err := offerStringField(fields, "invite", false); err != nil {
		return nil, err
	} else if present {
		if value == "" {
			return nil, invalidHostConnection()
		}
		invite = value
	}
	if _, _, err := offerStringField(fields, "hostname", false); err != nil {
		return nil, err
	}
	label := ""
	if value, present, err := offerStringField(fields, "label", false); err != nil {
		return nil, err
	} else if present {
		label = strings.TrimSpace(value)
	}
	relayRaw, ok := fields["relay"]
	if !ok {
		return nil, invalidHostConnection()
	}
	var relayFields map[string]json.RawMessage
	if err := json.Unmarshal(relayRaw, &relayFields); err != nil || relayFields == nil {
		return nil, invalidHostConnection()
	}
	endpoint, _, err := offerStringField(relayFields, "endpoint", true)
	if err != nil {
		return nil, err
	}
	useTLS := false
	useTLSPresent := false
	if raw, present := relayFields["useTls"]; present {
		if strings.TrimSpace(string(raw)) == "null" {
			return nil, invalidHostConnection()
		}
		if err := json.Unmarshal(raw, &useTLS); err != nil {
			return nil, invalidHostConnection()
		}
		useTLSPresent = true
	}
	routeID := ""
	if version == 3 {
		value, _, err := offerStringField(relayFields, "routeId", true)
		if err != nil || !hostRelayRoutePattern.MatchString(value) {
			return nil, invalidHostConnection()
		}
		routeID = value
	}
	endpoint, err = normalizeHostEndpoint(endpoint)
	if err != nil {
		return nil, invalidHostConnection()
	}
	if !useTLSPresent {
		if _, port, splitErr := net.SplitHostPort(endpoint); splitErr == nil && port == "443" {
			useTLS = true
		}
	}
	offer := &hostRelayOffer{
		Version:             version,
		ServerID:            serverID,
		DaemonPublicKeyB64:  key,
		Endpoint:            endpoint,
		UseTLS:              useTLS,
		RouteID:             routeID,
		MinimumSecurityMode: security,
		Label:               label,
		Invite:              invite,
	}
	return &hostTarget{
		kind:        "relay",
		relay:       offer,
		invite:      offer.Invite,
		description: "relay://" + endpoint + "/" + url.PathEscape(serverID),
	}, nil
}

func validateSshHost(host string) (string, error) {
	trimmed := strings.TrimSpace(host)
	if trimmed == "" || strings.HasPrefix(trimmed, "-") {
		return "", invalidHostConnection()
	}
	for _, r := range trimmed {
		if unicode.IsSpace(r) || r == '\x00' || unicode.IsControl(r) {
			return "", invalidHostConnection()
		}
	}
	return trimmed, nil
}

func parseSSHHostTarget(input string) (*hostTarget, error) {
	uri, err := url.Parse(input)
	if err != nil || uri.Scheme != "ssh" || uri.Hostname() == "" || uri.Fragment != "" {
		return nil, invalidHostConnection()
	}
	if uri.Path != "" && uri.Path != "/" {
		return nil, invalidHostConnection()
	}
	query, err := parseQueryForTarget(uri)
	if err != nil {
		return nil, err
	}
	if err := rejectDuplicateQueryValues(query, "password", "daemonPort"); err != nil {
		return nil, err
	}
	for key := range query {
		if key != "daemonPort" && key != "password" {
			return nil, invalidHostConnection()
		}
	}
	password := query.Get("password")
	daemonPort := "6767"
	if raw, present := query["daemonPort"]; present {
		if len(raw) != 1 || validateHostPort(raw[0]) != nil {
			return nil, invalidHostConnection()
		}
		daemonPort = raw[0]
	}
	hostname, err := validateSshHost(uri.Hostname())
	if err != nil {
		return nil, err
	}
	if isUnspecifiedHost(hostname) {
		return nil, invalidHostConnection()
	}
	username := ""
	if uri.User != nil {
		if _, hasPassword := uri.User.Password(); hasPassword {
			return nil, invalidHostConnection()
		}
		username = uri.User.Username()
	}
	sshHost := hostname
	if username != "" {
		combined, err := validateSshHost(username + "@" + hostname)
		if err != nil {
			return nil, err
		}
		sshHost = combined
	}
	sshPort := uri.Port()
	if sshPort != "" && validateHostPort(sshPort) != nil {
		return nil, invalidHostConnection()
	}
	displayHost := hostname
	if strings.Contains(hostname, ":") {
		displayHost = "[" + hostname + "]"
	}
	description := "ssh://" + displayHost
	if sshPort != "" {
		description += ":" + sshPort
	}
	description += " (daemon port " + daemonPort + ")"
	return &hostTarget{
		kind:        "ssh",
		description: description,
		password:    password,
		sshHost:     sshHost,
		sshPort:     sshPort,
		daemonPort:  daemonPort,
	}, nil
}
