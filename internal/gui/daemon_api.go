package gui

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/server"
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

// daemonClient is the tray's side of the daemon API.
type daemonClient struct {
	// addr reports where the daemon answers. It is read per ask: the tray host can end up serving
	// the daemon on a port other than the one it first asked for.
	addr func() string
	// homeDir is the home whose CLI credential the tray presents, the way the CLI does.
	homeDir string
}

// UpdateState reads the snapshot the daemon holds. It reaches nothing but the daemon's own
// memory, so the tray can render it as often as it likes: the periodic check belongs to the daemon.
func (c *daemonClient) UpdateState(ctx context.Context) (server.UpdateState, error) {
	payload, err := c.ask(ctx, trayStateTimeout, trayRequest("daemon.update.get_state.request", "tray_update_state"), "daemon.update.get_state.response", "", nil)
	if err != nil {
		return server.UpdateState{}, err
	}
	return updateStateOf(payload)
}

// CheckForUpdates asks the daemon to look the newest release up and, when the daemon's own
// auto-download preference allows it, to install what it found: with auto-download on the tray
// sends the install the web card's "Check for updates" sends, with it off the read-only check, so
// a check never installs something the user did not ask to install. progress receives the phases
// the daemon reports while it works.
func (c *daemonClient) CheckForUpdates(ctx context.Context, progress func(server.UpdateProgress)) (server.UpdateState, string, error) {
	requestType, responseType := "daemon.update.check.request", "daemon.update.check.response"
	prefs, err := c.updatePreferences(ctx)
	if err != nil {
		// Without the preference there is no way to honour it, and installing what the user may
		// have refused is worse than reporting what is available.
		log.Printf("byspace tray: cannot read the daemon's update preferences, checking only: %v", err)
	} else if prefs.AutoDownload {
		requestType, responseType = "daemon.update.install.request", "daemon.update.install.response"
	}
	payload, err := c.ask(ctx, trayUpdateTimeout, trayRequest(requestType, "tray_update_check"), responseType, "", progress)
	if err != nil {
		return server.UpdateState{}, "", err
	}
	state, err := updateStateOf(payload)
	if err != nil {
		return server.UpdateState{}, "", err
	}
	refusal, _ := payload["refusal"].(string)
	return state, refusal, nil
}

// RestartNow asks the daemon to restart. The daemon hands the restart to the process that owns
// it, so the tray holds no relaunch of its own.
func (c *daemonClient) RestartNow(ctx context.Context) error {
	message := trayRequest("restart_server_request", "tray_restart")
	message["reason"] = "restart requested from the tray"
	_, err := c.ask(ctx, trayAskTimeout, message, "status", "restart_requested", nil)
	return err
}

// Stop asks the daemon to stop.
func (c *daemonClient) Stop(ctx context.Context) error {
	message := trayRequest("shutdown_server_request", "tray_quit")
	message["reason"] = "stop requested from the tray"
	_, err := c.ask(ctx, trayAskTimeout, message, "status", "shutdown_requested", nil)
	return err
}

// updatePreferences reads the daemon's update preferences through the one settings channel.
func (c *daemonClient) updatePreferences(ctx context.Context) (server.UpdatePreferences, error) {
	payload, err := c.ask(ctx, trayAskTimeout, trayRequest("get_daemon_config_request", "tray_daemon_config"), "get_daemon_config_response", "", nil)
	if err != nil {
		return server.UpdatePreferences{}, err
	}
	config, _ := payload["config"].(map[string]any)
	stored, _ := config["update"].(map[string]any)
	return server.ResolveUpdatePreferences(stored), nil
}

// ask sends one session request to the daemon and reads frames until the daemon answers with
// wantType (and wantStatus, when the answer is a status frame). progress, when set, receives the
// update phases the daemon reports on the way.
func (c *daemonClient) ask(ctx context.Context, timeout time.Duration, message map[string]any, wantType, wantStatus string, progress func(server.UpdateProgress)) (map[string]any, error) {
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
				progress(server.UpdateProgress{
					Phase:           reported.Phase,
					DownloadedBytes: reported.DownloadedBytes,
					TotalBytes:      reported.TotalBytes,
				})
			}
		}
	}
}

// dial opens a WebSocket to the daemon and completes the handshake, the way the CLI does.
func (c *daemonClient) dial(ctx context.Context) (*websocket.Conn, error) {
	addr := strings.TrimSpace(c.addr())
	if addr == "" {
		return nil, errors.New("the daemon's address is unknown")
	}
	dialAddr := daemon.DialAddress(addr)
	wsURL := "ws://" + dialAddr + "/ws"
	// The daemon is on this machine: an environment proxy must never stand between the tray and it.
	transport := &http.Transport{Proxy: nil}
	if socketPath, ok := daemonSocketPath(dialAddr); ok {
		// A unix socket or named pipe has no host to dial, and the daemon's allowed-hosts rule
		// always accepts loopback as the Host.
		wsURL = "ws://localhost/ws"
		transport.DialContext = func(dialCtx context.Context, _, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(dialCtx, "unix", socketPath)
		}
	}
	options := &websocket.DialOptions{HTTPClient: &http.Client{Transport: transport}}
	if credential := server.LoadCLICredential(c.homeDir); credential != "" {
		options.HTTPHeader = http.Header{"Authorization": []string{"Bearer " + credential}}
		// The daemon also accepts the bearer as a subprotocol for proxies that strip Authorization.
		options.Subprotocols = []string{"byspace.bearer." + credential}
	}
	ws, _, err := websocket.Dial(ctx, wsURL, options)
	if err != nil {
		return nil, err
	}
	ws.SetReadLimit(trayReadLimit)
	hello := `{"type":"hello","clientId":"byspace_tray","protocolVersion":1}`
	if err := ws.Write(ctx, websocket.MessageText, []byte(hello)); err != nil {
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
	if filepath.IsAbs(trimmed) || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, `\\.\pipe\`) {
		return trimmed, true
	}
	// A relative path with a separator is a socket too; a bare "host:port" is not.
	if strings.ContainsRune(trimmed, '/') && !strings.ContainsRune(trimmed, ':') {
		return trimmed, true
	}
	return "", false
}

// sessionFrame is one message the daemon sent inside a session envelope.
type sessionFrame struct {
	Type    string
	Payload json.RawMessage
}

// readSessionFrame reads until the next session frame and returns it.
func readSessionFrame(ctx context.Context, ws *websocket.Conn) (sessionFrame, error) {
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			return sessionFrame{}, err
		}
		var envelope struct {
			Type    string `json:"type"`
			Message struct {
				Type    string          `json:"type"`
				Payload json.RawMessage `json:"payload"`
			} `json:"message"`
		}
		if json.Unmarshal(data, &envelope) != nil || envelope.Type != "session" {
			continue
		}
		return sessionFrame{Type: envelope.Message.Type, Payload: envelope.Message.Payload}, nil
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
func updateStateOf(payload map[string]any) (server.UpdateState, error) {
	stored, ok := payload["state"]
	if !ok {
		return server.UpdateState{}, errors.New("the daemon's answer carries no update state")
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		return server.UpdateState{}, err
	}
	var state server.UpdateState
	if err := json.Unmarshal(raw, &state); err != nil {
		return server.UpdateState{}, err
	}
	return state, nil
}
