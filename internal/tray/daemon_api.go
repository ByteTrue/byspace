package tray

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/daemonapi"
	"github.com/ByteTrue/byspace/internal/netguard"
)

// The tray is a door: each menu action asks the daemon, over the same RPCs the CLI and the web
// settings use, for the one thing it does, and renders the state snapshot the daemon answers
// with. Nothing here looks a release up, downloads, stages, installs or relaunches anything.

const (
	// trayAskTimeout bounds a question with a short answer: the daemon's preferences, and a
	// restart or stop the daemon acknowledges before it goes away.
	trayAskTimeout = 10 * time.Second
	// trayStateTimeout bounds reading the state the daemon holds, which the tray does on every
	// refresh of its menu.
	trayStateTimeout = 3 * time.Second
	// trayUpdateTimeout bounds one check or install. A release download on a slow or proxied link
	// takes minutes, and the menu action waits for the daemon's answer.
	trayUpdateTimeout = 10 * time.Minute
	// trayReadLimit caps one frame the daemon sends. The configuration view is the largest answer.
	trayReadLimit = 8 << 20
)

// daemonConnection is the tray's side of the daemon API.
type daemonConnection struct {
	// addr reports where the daemon answers. It is read per ask: the tray host can end up serving
	// the daemon on a port other than the one it first asked for.
	addr func() string
	// homeDir is the home whose CLI credential the tray presents, the way the CLI does.
	homeDir string
}

// UpdateState reads the snapshot the daemon holds. It reaches nothing but the daemon's own
// memory, so the tray can render it as often as it likes: the periodic check belongs to the daemon.
func (c *daemonConnection) UpdateState(ctx context.Context) (daemonapi.UpdateState, error) {
	payload, err := c.ask(ctx, trayStateTimeout, trayRequest("daemon.update.get_state.request", "tray_update_state"), "daemon.update.get_state.response", "", nil)
	if err != nil {
		return daemonapi.UpdateState{}, err
	}
	return updateStateOf(payload)
}

// CheckForUpdates asks the daemon to look the newest release up and install what it found when
// the daemon's own auto-download preference allows it. It is one operation, the same one the web
// card's "Check for updates" sends: the tray reads no preference and chooses nothing. progress
// receives the phases the daemon reports while it works.
func (c *daemonConnection) CheckForUpdates(ctx context.Context, progress func(daemonapi.UpdateProgress)) (daemonapi.UpdateState, string, error) {
	payload, err := c.ask(ctx, trayUpdateTimeout, trayRequest("daemon.update.check_and_install.request", "tray_update_check"), "daemon.update.check_and_install.response", "", progress)
	if err != nil {
		return daemonapi.UpdateState{}, "", err
	}
	state, err := updateStateOf(payload)
	if err != nil {
		return daemonapi.UpdateState{}, "", err
	}
	refusal, _ := payload["refusal"].(string)
	return state, refusal, nil
}

// RestartNow asks the daemon to restart. The daemon hands the restart to the process that owns
// it, so the tray holds no relaunch of its own.
func (c *daemonConnection) RestartNow(ctx context.Context) error {
	message := trayRequest("daemon.restart.request", "tray_restart")
	message["reason"] = "restart requested from the tray"
	_, err := c.ask(ctx, trayAskTimeout, message, "daemon.restart.response", "restart_requested", nil)
	return err
}

// Stop asks the daemon to stop.
func (c *daemonConnection) Stop(ctx context.Context) error {
	message := trayRequest("daemon.shutdown.request", "tray_quit")
	message["reason"] = "stop requested from the tray"
	_, err := c.ask(ctx, trayAskTimeout, message, "daemon.shutdown.response", "shutdown_requested", nil)
	return err
}

// ask sends one session request to the daemon and reads frames until the daemon answers with
// wantType (and wantStatus, when the answer is a status frame). progress, when set, receives the
// update phases the daemon reports on the way.
func (c *daemonConnection) ask(ctx context.Context, timeout time.Duration, message map[string]any, wantType, wantStatus string, progress func(daemonapi.UpdateProgress)) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ws, err := c.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer ws.CloseNow()
	frame, err := json.Marshal(map[string]any{"type": "session", "message": message})
	if err != nil {
		return nil, err
	}
	if err := ws.Write(ctx, websocket.MessageText, frame); err != nil {
		return nil, err
	}
	for {
		received, err := readSessionFrame(ctx, ws)
		if err != nil {
			return nil, err
		}
		switch {
		case received.Type == wantType && (wantStatus == "" || statusOf(received.Payload) == wantStatus):
			var payload map[string]any
			if err := json.Unmarshal(received.Payload, &payload); err != nil {
				return nil, err
			}
			return payload, nil
		case received.Type == "rpc_error":
			var refused struct {
				Error string `json:"error"`
			}
			_ = json.Unmarshal(received.Payload, &refused)
			if strings.TrimSpace(refused.Error) == "" {
				refused.Error = "the daemon rejected the request"
			}
			return nil, errors.New(refused.Error)
		case received.Type == "daemon.update.progress" && progress != nil:
			var reported struct {
				Phase           string `json:"phase"`
				DownloadedBytes int64  `json:"downloadedBytes"`
				TotalBytes      int64  `json:"totalBytes"`
			}
			if json.Unmarshal(received.Payload, &reported) == nil {
				progress(daemonapi.UpdateProgress{
					Phase:           reported.Phase,
					DownloadedBytes: reported.DownloadedBytes,
					TotalBytes:      reported.TotalBytes,
				})
			}
		}
	}
}

// dial opens a WebSocket to the daemon and completes the handshake, the way the CLI does.
func (c *daemonConnection) dial(ctx context.Context) (*websocket.Conn, error) {
	addr := strings.TrimSpace(c.addr())
	if c.homeDir != "" {
		if lock, ok := daemon.ReadPIDLock(c.homeDir); ok && strings.TrimSpace(lock.OwnerEndpoint) != "" {
			addr = strings.TrimSpace(lock.OwnerEndpoint)
		}
	}
	if addr == "" {
		return nil, errors.New("the daemon's address is unknown")
	}
	dialAddr := daemon.DialAddress(addr)
	wsURL := "ws://" + dialAddr + "/ws"
	// The daemon is on this machine: an environment proxy must never stand between the tray and it.
	transport := &http.Transport{DialContext: netguard.Wrap(nil), Proxy: nil}
	if socketPath, ok := daemonSocketPath(dialAddr); ok {
		// A unix socket or named pipe has no host to dial, and the daemon's allowed-hosts rule
		// always accepts loopback as the Host.
		wsURL = "ws://localhost/ws"
		transport.DialContext = func(dialCtx context.Context, _, _ string) (net.Conn, error) {
			return daemonapi.DialOwnerEndpoint(dialCtx, socketPath)
		}
	}
	options := &websocket.DialOptions{HTTPClient: &http.Client{Transport: transport}}
	ws, _, err := websocket.Dial(ctx, wsURL, options)
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(trayReadLimit)
	clientInfo := map[string]any{"appKind": "desktop"}
	switch runtime.GOOS {
	case "darwin":
		clientInfo["platform"] = "macos"
		clientInfo["osName"] = "macOS"
	case "linux":
		clientInfo["platform"] = "linux"
		clientInfo["osName"] = "Linux"
	case "windows":
		clientInfo["platform"] = "windows"
		clientInfo["osName"] = "Windows"
	default:
		clientInfo["platform"] = "unknown"
	}
	if hostname, err := os.Hostname(); err == nil {
		if name := strings.TrimSuffix(strings.TrimSpace(hostname), ".local"); name != "" {
			clientInfo["name"] = name
		}
	}
	helloPayload := map[string]any{
		"type":            "hello",
		"clientId":        "byspace_tray",
		"clientType":      "cli",
		"protocolVersion": 1,
		"clientInfo":      clientInfo,
	}
	hello, _ := json.Marshal(helloPayload)
	if err := ws.Write(ctx, websocket.MessageText, hello); err != nil {
		ws.CloseNow()
		return nil, err
	}
	for {
		received, err := readSessionFrame(ctx, ws)
		if err != nil {
			ws.CloseNow()
			return nil, err
		}
		if received.Type == "status" && statusOf(received.Payload) == "server_info" {
			return ws, nil
		}
	}
}

// daemonSocketPath reports whether addr names a unix socket or a named pipe rather than a host:port.
func daemonSocketPath(addr string) (string, bool) {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" || strings.Contains(trimmed, "://") {
		return "", false
	}
	if filepath.IsAbs(trimmed) || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(strings.ToLower(trimmed), `\\.\pipe\`) {
		return trimmed, true
	}
	// A relative path with a separator is a socket too; a bare "host:port" is not.
	if strings.ContainsRune(trimmed, '/') && !strings.ContainsRune(trimmed, ':') {
		return trimmed, true
	}
	return "", false
}

// HelloRejectedError is the structured refusal a daemon sends before closing the socket.
type HelloRejectedError struct {
	Reason  string
	Accepts []string
	Message string
}

func (e *HelloRejectedError) Error() string {
	reason := strings.TrimSpace(e.Reason)
	if reason == "" {
		reason = "connection refused"
	}
	text := "daemon rejected hello: " + reason
	if len(e.Accepts) > 0 {
		text += " (accepts: " + strings.Join(e.Accepts, ", ") + ")"
	}
	if message := strings.TrimSpace(e.Message); message != "" {
		text += ": " + message
	}
	return text
}

// sessionFrame is one message the daemon sent inside a session envelope.
type sessionFrame struct {
	Type    string
	Payload json.RawMessage
}

// readSessionFrame reads until the next session frame and returns it. A structured
// hello.rejected refusal is returned as an error instead of being skipped until the socket
// closes with a bare EOF.
func readSessionFrame(ctx context.Context, ws *websocket.Conn) (sessionFrame, error) {
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			return sessionFrame{}, err
		}
		var envelope struct {
			Type    string          `json:"type"`
			Reason  string          `json:"reason"`
			Accepts []string        `json:"accepts"`
			Message json.RawMessage `json:"message"`
		}
		if json.Unmarshal(data, &envelope) != nil {
			continue
		}
		if envelope.Type == "hello.rejected" {
			var message string
			_ = json.Unmarshal(envelope.Message, &message)
			return sessionFrame{}, &HelloRejectedError{
				Reason:  strings.TrimSpace(envelope.Reason),
				Accepts: envelope.Accepts,
				Message: strings.TrimSpace(message),
			}
		}
		if envelope.Type != "session" {
			continue
		}
		var body struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(envelope.Message, &body) != nil || body.Type == "" {
			continue
		}
		return sessionFrame{Type: body.Type, Payload: body.Payload}, nil
	}
}

// statusOf reads the status a status frame carries.
func statusOf(payload json.RawMessage) string {
	var status struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal(payload, &status)
	return status.Status
}

// trayRequest builds a session request with the id the tray gives it.
func trayRequest(messageType, requestID string) map[string]any {
	return map[string]any{"type": messageType, "requestId": requestID}
}

// updateStateOf reads the snapshot an update answer carries.
func updateStateOf(payload map[string]any) (daemonapi.UpdateState, error) {
	stored, ok := payload["state"]
	if !ok {
		return daemonapi.UpdateState{}, errors.New("the daemon's answer carries no update state")
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		return daemonapi.UpdateState{}, err
	}
	var state daemonapi.UpdateState
	if err := json.Unmarshal(raw, &state); err != nil {
		return daemonapi.UpdateState{}, err
	}
	return state, nil
}
