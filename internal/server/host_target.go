package server

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// hostTarget is the parsed form of a connected-host connection string. The raw connection is
// private to the daemon and never appears in summaries or errors.
type hostTarget struct {
	kind        string // "socket", "unix", "relay", "ssh"
	url         string
	socketPath  string
	password    string
	invite      string
	description string
	relay       *hostRelayOffer
	sshHost     string
	sshPort     string
	daemonPort  string
}

type hostRelayOffer struct {
	ServerID           string
	DaemonPublicKeyB64 string
	Endpoint           string
	UseTLS             bool
	Invite             string
}

var hostEndpointPattern = regexp.MustCompile(`^(?:[a-zA-Z0-9_][a-zA-Z0-9_.-]*|\[[0-9a-fA-F:.]+\]):[0-9]{1,5}$`)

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
			if strings.HasPrefix(strings.ToLower(socketPath), prefix) {
				socketPath = socketPath[len(prefix):]
				break
			}
		}
		if socketPath == "" || socketPath == "~" {
			return nil, invalidHostConnection()
		}
		pipe := strings.HasPrefix(trimmed, "pipe://") || strings.HasPrefix(strings.ToLower(trimmed), `\\.\pipe\`)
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
		if _, err := strconv.Atoi(trimmed); err == nil {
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

func validateHostEndpoint(endpoint string) error {
	if !hostEndpointPattern.MatchString(endpoint) {
		return invalidHostConnection()
	}
	parsed, err := url.Parse("http://" + endpoint)
	if err != nil || parsed.Hostname() == "" || parsed.Port() == "" {
		return invalidHostConnection()
	}
	port, err := strconv.Atoi(parsed.Port())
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

func parseTCPHostTarget(input string) (*hostTarget, error) {
	uri, err := url.Parse(input)
	if err != nil || uri.Scheme != "tcp" || uri.Hostname() == "" || uri.Port() == "" {
		return nil, invalidHostConnection()
	}
	if uri.User != nil || uri.Fragment != "" || (uri.Path != "" && uri.Path != "/") {
		return nil, invalidHostConnection()
	}
	if strings.Contains(uri.RawQuery, "invite=") && len(uri.Query()["invite"]) > 1 {
		return nil, invalidHostConnection()
	}
	endpoint, err := normalizeHostEndpoint(uri.Host)
	if err != nil {
		return nil, err
	}
	useTLS := uri.Query().Get("ssl") == "true"
	scheme := "ws"
	if useTLS {
		scheme = "wss"
	}
	return &hostTarget{
		kind:        "socket",
		url:         scheme + "://" + endpoint + "/ws",
		password:    uri.Query().Get("password"),
		invite:      uri.Query().Get("invite"),
		description: "tcp://" + endpoint,
	}, nil
}

func parseWebSocketHostTarget(input string) (*hostTarget, error) {
	uri, err := url.Parse(input)
	if err != nil || (uri.Scheme != "ws" && uri.Scheme != "wss") || uri.Hostname() == "" {
		return nil, invalidHostConnection()
	}
	if uri.User != nil || uri.Fragment != "" {
		return nil, invalidHostConnection()
	}
	password := uri.Query().Get("password")
	invite := uri.Query().Get("invite")
	description := uri.Scheme + "://" + uri.Host
	clean := *uri
	query := clean.Query()
	query.Del("password")
	query.Del("invite")
	clean.RawQuery = query.Encode()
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
	passwordFromFragment := ""
	if connectIndex >= 0 {
		decoded, err := url.QueryUnescape(trimmed[connectIndex+len("#connect="):])
		if err != nil {
			return nil, invalidHostConnection()
		}
		uriText = decoded
	}
	uri, err := url.Parse(uriText)
	if err != nil || uri.Scheme != "relay" || uri.Hostname() == "" || uri.Port() == "" || uri.User != nil {
		return nil, invalidHostConnection()
	}
	serverID, err := url.PathUnescape(strings.TrimPrefix(uri.Path, "/"))
	if err != nil || serverID == "" || strings.Contains(serverID, "/") {
		return nil, invalidHostConnection()
	}
	key := uri.Query().Get("key")
	if key == "" {
		return nil, invalidHostConnection()
	}
	endpoint, err := normalizeHostEndpoint(uri.Host)
	if err != nil {
		return nil, err
	}
	passwords := uri.Query()["invite"]
	if len(passwords) > 1 {
		return nil, invalidHostConnection()
	}
	password := uri.Query().Get("password")
	if passwordFromFragment != "" {
		password = passwordFromFragment
	}
	invite := uri.Query().Get("invite")
	offer := &hostRelayOffer{
		ServerID:           serverID,
		DaemonPublicKeyB64: key,
		Endpoint:           endpoint,
		UseTLS:             uri.Query().Get("ssl") == "true",
		Invite:             invite,
	}
	return &hostTarget{
		kind:        "relay",
		relay:       offer,
		password:    password,
		invite:      invite,
		description: "relay://" + endpoint + "/" + url.PathEscape(serverID),
	}, nil
}

func parseOfferHostTarget(input string) (*hostTarget, error) {
	idx := strings.Index(input, "#offer=")
	if idx < 0 {
		return nil, invalidHostConnection()
	}
	encoded := strings.TrimSpace(input[idx+len("#offer="):])
	if encoded == "" {
		return nil, invalidHostConnection()
	}
	decoded, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, invalidHostConnection()
	}
	var payload struct {
		V                  int    `json:"v"`
		ServerID           string `json:"serverId"`
		DaemonPublicKeyB64 string `json:"daemonPublicKeyB64"`
		Relay              struct {
			Endpoint string `json:"endpoint"`
			UseTLS   bool   `json:"useTls"`
		} `json:"relay"`
		Invite string `json:"invite"`
	}
	if err := json.Unmarshal(decoded, &payload); err != nil || payload.V != 2 ||
		payload.ServerID == "" || payload.DaemonPublicKeyB64 == "" || payload.Relay.Endpoint == "" {
		return nil, invalidHostConnection()
	}
	endpoint, err := normalizeHostEndpoint(payload.Relay.Endpoint)
	if err != nil {
		return nil, invalidHostConnection()
	}
	offer := &hostRelayOffer{
		ServerID: payload.ServerID, DaemonPublicKeyB64: payload.DaemonPublicKeyB64,
		Endpoint: endpoint, UseTLS: payload.Relay.UseTLS, Invite: payload.Invite,
	}
	return &hostTarget{
		kind:        "relay",
		relay:       offer,
		invite:      offer.Invite,
		description: "relay://" + endpoint + "/" + url.PathEscape(payload.ServerID),
	}, nil
}

func parseSSHHostTarget(input string) (*hostTarget, error) {
	// SSH host links are parsed for stored registration summaries; dialing them lives outside the
	// current transport set and reports a connection failure when attempted.
	uri, err := url.Parse(input)
	if err != nil || uri.Scheme != "ssh" || uri.Hostname() == "" || strings.HasPrefix(uri.Hostname(), "-") {
		return nil, invalidHostConnection()
	}
	passwords := uri.Query()["password"]
	if len(passwords) > 1 {
		return nil, invalidHostConnection()
	}
	daemonPort := uri.Query().Get("daemonPort")
	if daemonPort == "" {
		daemonPort = "6767"
	}
	if _, err := strconv.Atoi(daemonPort); err != nil {
		return nil, invalidHostConnection()
	}
	sshPort := uri.Port()
	description := "ssh://" + uri.Hostname()
	if sshPort != "" {
		description += ":" + sshPort
	}
	description += " (daemon port " + daemonPort + ")"
	return &hostTarget{
		kind:        "ssh",
		description: description,
		password:    uri.Query().Get("password"),
		sshHost:     uri.Hostname(),
		sshPort:     sshPort,
		daemonPort:  daemonPort,
	}, nil
}

var errHostUnsupported = errors.New("host transport unsupported")
