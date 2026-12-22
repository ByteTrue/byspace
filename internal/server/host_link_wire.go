package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/e2ee"
)

// hostLinkWire is the host link's physical message channel: a direct WebSocket or a
// relay WebSocket wrapped in the offer-key-pinned E2EE client session.
type hostLinkWire struct {
	ws      *websocket.Conn
	session *e2ee.ClientSession
	cleanup func()
	writeMu sync.Mutex
	once    sync.Once
}

type hostLinkE2EETransport struct {
	ws *websocket.Conn
}

func (t *hostLinkE2EETransport) SendText(text string) error {
	ctx, cancel := context.WithTimeout(context.Background(), hostLinkConnectTimeout)
	defer cancel()
	return t.ws.Write(ctx, websocket.MessageText, []byte(text))
}

func (t *hostLinkE2EETransport) SendBinary(data []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), hostLinkConnectTimeout)
	defer cancel()
	return t.ws.Write(ctx, websocket.MessageBinary, data)
}

func (t *hostLinkE2EETransport) Close(code int, reason string) error {
	return t.ws.Close(websocket.StatusCode(code), reason)
}

func newRawHostLinkWire(ws *websocket.Conn, cleanup func()) *hostLinkWire {
	return &hostLinkWire{ws: ws, cleanup: cleanup}
}

func newEncryptedHostLinkWire(ws *websocket.Conn, session *e2ee.ClientSession, cleanup func()) *hostLinkWire {
	return &hostLinkWire{ws: ws, session: session, cleanup: cleanup}
}

func (w *hostLinkWire) Write(ctx context.Context, typ websocket.MessageType, data []byte) error {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	if w.session == nil {
		return w.ws.Write(ctx, typ, data)
	}
	return w.session.Send(e2ee.Frame{Data: data, IsBinary: typ == websocket.MessageBinary})
}

func (w *hostLinkWire) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	for {
		typ, raw, err := w.ws.Read(ctx)
		if err != nil {
			return 0, nil, err
		}
		if w.session == nil {
			return typ, raw, nil
		}
		frame, err := w.session.Receive(e2ee.Frame{Data: raw, IsBinary: typ == websocket.MessageBinary})
		if err != nil {
			return 0, nil, err
		}
		if frame == nil {
			continue
		}
		frameType := websocket.MessageText
		if frame.IsBinary {
			frameType = websocket.MessageBinary
		}
		return frameType, frame.Data, nil
	}
}

func (w *hostLinkWire) Close(code websocket.StatusCode, reason string) error {
	var err error
	w.once.Do(func() {
		err = w.ws.Close(code, reason)
		if w.cleanup != nil {
			w.cleanup()
		}
	})
	return err
}

func (w *hostLinkWire) CloseNow() error {
	var err error
	w.once.Do(func() {
		err = w.ws.CloseNow()
		if w.cleanup != nil {
			w.cleanup()
		}
	})
	return err
}

func websocketClientForDialer(dial func(context.Context) (net.Conn, error)) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dial(ctx)
			},
		},
	}
}

// openHostLinkWire opens the physical host link for a parsed target. Relay targets are
// always wrapped in E2EE derived from the offer's pinned daemon public key.
func openHostLinkWire(dialCtx, ctx context.Context, target *hostTarget) (*hostLinkWire, *hostLinkAttemptError) {
	var (
		wsConn  *websocket.Conn
		cleanup func()
	)
	failDial := func(transport string, err error) (*hostLinkWire, *hostLinkAttemptError) {
		if cleanup != nil {
			cleanup()
		}
		slog.Warn("host link dial failed", "transport", transport, "target", target.description, "error", err)
		return nil, &hostLinkAttemptError{code: "host_offline", message: "Cannot reach host"}
	}
	switch target.kind {
	case "socket":
		var err error
		wsConn, _, err = websocket.Dial(dialCtx, target.url, nil)
		if err != nil {
			return failDial("socket", err)
		}
	case "unix":
		httpClient := websocketClientForDialer(func(dialCtx context.Context) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(dialCtx, "unix", target.socketPath)
		})
		var err error
		wsConn, _, err = websocket.Dial(dialCtx, "ws://localhost/ws", &websocket.DialOptions{HTTPClient: httpClient})
		if err != nil {
			return failDial("unix", err)
		}
	case "pipe":
		httpClient := websocketClientForDialer(func(dialCtx context.Context) (net.Conn, error) {
			return dialHostPipeConnection(dialCtx, target.socketPath)
		})
		var err error
		wsConn, _, err = websocket.Dial(dialCtx, "ws://localhost/ws", &websocket.DialOptions{HTTPClient: httpClient})
		if err != nil {
			if errors.Is(err, errHostPipeUnsupported) {
				return nil, &hostLinkAttemptError{
					code: "unsupported_transport", message: "Named pipes are only available on Windows", terminal: true,
				}
			}
			return failDial("pipe", err)
		}
	case "ssh":
		tunnel, err := newHostSSHTunnel(dialCtx, target)
		if err != nil {
			slog.Warn("host link SSH tunnel failed to start", "target", target.description, "error", err)
			return nil, &hostLinkAttemptError{code: "host_offline", message: "Cannot reach host"}
		}
		cleanup = tunnel.close
		httpClient := websocketClientForDialer(tunnel.dial)
		wsConn, _, err = websocket.Dial(dialCtx, "ws://localhost/ws", &websocket.DialOptions{HTTPClient: httpClient})
		if err != nil {
			detail := tunnel.waitFailure(750 * time.Millisecond)
			tunnel.close()
			if sshFailureIsAuth(detail) {
				return nil, sshAuthenticationAttemptError(detail)
			}
			slog.Warn("host link SSH tunnel dial failed", "target", target.description, "detail", detail, "error", err)
			return nil, &hostLinkAttemptError{code: "host_offline", message: "Cannot reach host"}
		}
	case "relay":
		if target.relay == nil {
			return nil, &hostLinkAttemptError{code: "invalid_connection", message: "Invalid host connection", terminal: true}
		}
		var err error
		wsConn, _, err = websocket.Dial(dialCtx, buildHostRelayURL(target), nil)
		if err != nil {
			return failDial("relay", err)
		}
		wsConn.SetReadLimit(hostLinkAcceptMaxBytes)
		keyPair, err := e2ee.GenerateKeyPair()
		if err != nil {
			_ = wsConn.CloseNow()
			slog.Error("host link E2EE key generation failed", "error", err)
			return nil, &hostLinkAttemptError{code: "host_offline", message: "Encrypted host link handshake failed"}
		}
		peerPublicKey, err := e2ee.ImportKey(target.relay.DaemonPublicKeyB64)
		if err != nil {
			_ = wsConn.CloseNow()
			slog.Warn("host link rejected an invalid pinned relay key", "target", target.description, "error", err)
			return nil, &hostLinkAttemptError{code: "invalid_connection", message: "Invalid host connection", terminal: true}
		}
		transport := &hostLinkE2EETransport{ws: wsConn}
		session := e2ee.NewClientSession(transport, keyPair)
		if err := session.Begin(peerPublicKey); err != nil {
			_ = wsConn.CloseNow()
			slog.Warn("host link E2EE handshake failed to begin", "target", target.description, "error", err)
			return nil, &hostLinkAttemptError{code: "host_offline", message: "Encrypted host link handshake failed"}
		}
		wire := newEncryptedHostLinkWire(wsConn, session, cleanup)
		handshakeTimer := time.AfterFunc(hostLinkConnectTimeout, func() { _ = wsConn.CloseNow() })
		for !session.IsReady() {
			messageType, raw, readErr := wsConn.Read(ctx)
			if readErr != nil {
				handshakeTimer.Stop()
				_ = wire.CloseNow()
				slog.Warn("host link E2EE handshake read failed", "target", target.description, "error", readErr)
				return nil, &hostLinkAttemptError{code: "host_offline", message: "Encrypted host link handshake failed"}
			}
			if _, receiveErr := session.Receive(e2ee.Frame{
				Data: raw, IsBinary: messageType == websocket.MessageBinary,
			}); receiveErr != nil {
				handshakeTimer.Stop()
				_ = wire.CloseNow()
				slog.Warn("host link E2EE handshake failed", "target", target.description, "error", receiveErr)
				return nil, &hostLinkAttemptError{code: "host_offline", message: "Encrypted host link handshake failed"}
			}
		}
		handshakeTimer.Stop()
		wire.ws.SetReadLimit(hostLinkAcceptMaxBytes)
		return wire, nil
	default:
		return nil, &hostLinkAttemptError{code: "unsupported_transport", message: "Host transport is not supported", terminal: true}
	}
	wsConn.SetReadLimit(hostLinkAcceptMaxBytes)
	return newRawHostLinkWire(wsConn, cleanup), nil
}

// HostConnectionSocket is the message-level socket a CLI uses to speak to a daemon through any
// supported host target, including E2EE relay connections.
type HostConnectionSocket interface {
	Read(ctx context.Context) (websocket.MessageType, []byte, error)
	Write(ctx context.Context, typ websocket.MessageType, data []byte) error
	Close(code websocket.StatusCode, reason string) error
	CloseNow() error
}

type HostConnectionDial struct {
	Socket      HostConnectionSocket
	Description string
	Password    string
	Invite      string
}

// DialHostConnection opens the physical transport for a host target string. It performs the
// offer-key-pinned E2EE handshake for relay targets and leaves host auth (hello) to the caller.
func DialHostConnection(ctx context.Context, connection string) (*HostConnectionDial, error) {
	target, err := parseHostTarget(connection)
	if err != nil {
		if hostErr, ok := err.(*hostError); ok {
			return nil, fmt.Errorf("%s: %s", hostErr.code, hostErr.message)
		}
		return nil, err
	}
	dialCtx, cancel := context.WithTimeout(ctx, hostLinkConnectTimeout)
	defer cancel()
	wire, attemptErr := openHostLinkWire(dialCtx, ctx, target)
	if attemptErr != nil {
		code := attemptErr.code
		if code == "" {
			code = "host_offline"
		}
		return nil, fmt.Errorf("%s: %s", code, attemptErr.message)
	}
	return &HostConnectionDial{
		Socket:      wire,
		Description: target.description,
		Password:    target.password,
		Invite:      target.invite,
	}, nil
}
