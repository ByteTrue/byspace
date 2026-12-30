package tray

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/selfupdate"
	"github.com/ByteTrue/byspace/internal/server"
	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
	"github.com/ByteTrue/byspace/internal/testutil/updatefixture"
)

// The tray is tested as a trigger: every menu action is asserted to call the daemon API, over the
// wire, with the production connection. The daemon on the other end is either a recording stand-in
// that answers what the tray asks, or the real in-process daemon (see the control-channel test).

// recordingDaemon answers the RPCs the tray asks and records every session request it receives.
type recordingDaemon struct {
	server *httptest.Server

	mu       sync.Mutex
	asks     []string
	hellos   []map[string]any
	config   map[string]any
	state    map[string]any
	progress []map[string]any
}

func newRecordingDaemon(t *testing.T) *recordingDaemon {
	t.Helper()
	d := &recordingDaemon{
		config: map[string]any{},
		state:  map[string]any{"currentVersion": "0.33.2", "phase": "idle"},
	}
	d.server = httptest.NewServer(http.HandlerFunc(d.serve))
	t.Cleanup(d.server.Close)
	return d
}

func (d *recordingDaemon) addr() string {
	return strings.TrimPrefix(d.server.URL, "http://")
}

func (d *recordingDaemon) connection() *daemonConnection {
	return &daemonConnection{addr: d.addr}
}

func (d *recordingDaemon) firstHello() map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.hellos) == 0 {
		return nil
	}
	return d.hellos[0]
}

func (d *recordingDaemon) setState(state map[string]any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.state = state
}

func (d *recordingDaemon) setProgress(frames ...map[string]any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.progress = frames
}

// askedTypes reports the session requests the tray sent, in order.
func (d *recordingDaemon) askedTypes() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.asks)
}

func (d *recordingDaemon) serve(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ctx := r.Context()
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			return
		}
		var envelope struct {
			Type    string          `json:"type"`
			Message json.RawMessage `json:"message"`
		}
		if json.Unmarshal(data, &envelope) != nil {
			continue
		}
		switch envelope.Type {
		case "hello":
			var hello map[string]any
			_ = json.Unmarshal(data, &hello)
			d.mu.Lock()
			d.hellos = append(d.hellos, hello)
			d.mu.Unlock()
			d.send(ctx, ws, "status", map[string]any{"status": "server_info", "version": "0.33.2"})
		case "session":
			var message struct {
				Type      string `json:"type"`
				RequestID string `json:"requestId"`
			}
			_ = json.Unmarshal(envelope.Message, &message)
			d.mu.Lock()
			d.asks = append(d.asks, message.Type)
			d.mu.Unlock()
			d.answer(ctx, ws, message.Type, message.RequestID)
		}
	}
}

func (d *recordingDaemon) answer(ctx context.Context, ws *websocket.Conn, messageType, requestID string) {
	d.mu.Lock()
	config, state, progress := d.config, d.state, d.progress
	d.mu.Unlock()
	switch messageType {
	case "daemon.config.get.request":
		d.send(ctx, ws, "daemon.config.get.response", map[string]any{
			"requestId": requestID,
			"config":    map[string]any{"update": config},
		})
	case "daemon.update.get_state.request":
		d.send(ctx, ws, "daemon.update.get_state.response", map[string]any{"requestId": requestID, "state": state})
	case "daemon.update.check.request":
		d.send(ctx, ws, "daemon.update.check.response", map[string]any{"requestId": requestID, "state": state})
	case "daemon.update.install.request":
		d.send(ctx, ws, "daemon.update.install.response", map[string]any{
			"requestId": requestID,
			"installed": true,
			"refusal":   nil,
			"state":     state,
		})
	case "daemon.update.check_and_install.request":
		for _, frame := range progress {
			frame["requestId"] = requestID
			d.send(ctx, ws, "daemon.update.progress", frame)
		}
		d.send(ctx, ws, "daemon.update.check_and_install.response", map[string]any{
			"requestId": requestID,
			"installed": true,
			"refusal":   nil,
			"state":     state,
		})
	case "daemon.restart.request":
		d.send(ctx, ws, "daemon.restart.response", map[string]any{"status": "restart_requested", "connectionId": "", "requestId": requestID})
	case "daemon.shutdown.request":
		d.send(ctx, ws, "daemon.shutdown.response", map[string]any{"status": "shutdown_requested", "connectionId": "", "requestId": requestID})
	}
}

func (d *recordingDaemon) send(ctx context.Context, ws *websocket.Conn, messageType string, payload map[string]any) {
	frame, err := json.Marshal(map[string]any{
		"type":    "session",
		"message": map[string]any{"type": messageType, "payload": payload},
	})
	if err != nil {
		return
	}
	_ = ws.Write(ctx, websocket.MessageText, frame)
}

// Check for updates asks the daemon for the one operation that looks the release up and installs
// what it found only when the daemon's own auto-download preference allows it. The tray reads no
// preference and picks nothing: what a check does is the daemon's answer.
func TestTrayCheckForUpdatesAsksTheDaemonForTheOneOperation(t *testing.T) {
	daemon := newRecordingDaemon(t)
	menu := trayMenuActions(trayWordsForLocale("en"), daemon.connection(), func(string) error { return nil }, func() {}, func(string) {})

	menu.onCheck()

	want := []string{"daemon.update.check_and_install.request"}
	if asks := daemon.askedTypes(); !slices.Equal(asks, want) {
		t.Fatalf("the tray asked the daemon for %v, want %v", asks, want)
	}
}

// Restart now and Quit reach the real daemon's control channel — the one the daemon's idle
// watcher and an explicit restart use — so the tray holds no restart or stop of its own.
func TestTrayRestartAndQuitReachTheDaemonControlChannel(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	homeDir := t.TempDir()
	srv, err := server.New(server.Options{HomeDir: homeDir, Version: "0.0.0-test", PiCommand: providerfixture.Configure(t, homeDir, "")})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	connection := &daemonConnection{
		addr:    func() string { return strings.TrimPrefix(ts.URL, "http://") },
		homeDir: homeDir,
	}
	quit := make(chan struct{}, 1)
	menu := trayMenuActions(trayWordsForLocale("en"), connection, func(string) error { return nil }, func() { quit <- struct{}{} }, func(string) {})

	menu.onRestart()
	select {
	case req := <-srv.ControlRequests():
		if !req.Restart {
			t.Fatalf("the daemon was handed %+v, want a restart", req)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Restart now never reached the daemon")
	}

	menu.onQuit()
	select {
	case req := <-srv.ControlRequests():
		if req.Restart {
			t.Fatalf("the daemon was handed %+v, want a stop", req)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Quit never reached the daemon")
	}
	select {
	case <-quit:
	case <-time.After(5 * time.Second):
		t.Fatal("Quit did not stop the tray")
	}
}

// Open interface opens the local daemon's web address and nothing else: it asks the daemon for no
// update, restart or stop.
func TestTrayOpenInterfaceOnlyOpensTheLocalDaemonWebAddress(t *testing.T) {
	daemon := newRecordingDaemon(t)
	var opened []string
	menu := trayMenuActions(trayWordsForLocale("en"), daemon.connection(), func(url string) error {
		opened = append(opened, url)
		return nil
	}, func() {}, func(string) {})

	menu.onOpen()

	if len(opened) != 1 || opened[0] != "http://"+daemon.addr()+"/" {
		t.Fatalf("Open interface opened %v, want the local daemon's web address", opened)
	}
	if asks := daemon.askedTypes(); len(asks) != 0 {
		t.Fatalf("Open interface asked the daemon for %v", asks)
	}
}

// The tray renders the snapshot the daemon answers with: the phases while it works, and what is
// installed and waiting for an idle moment afterwards.
func TestTrayRendersTheDaemonUpdateState(t *testing.T) {
	daemon := newRecordingDaemon(t)
	daemon.setProgress(map[string]any{"phase": "downloading", "downloadedBytes": 50, "totalBytes": 100})
	daemon.setState(map[string]any{
		"currentVersion":   "0.33.2",
		"installedVersion": "0.34.0",
		"pendingRestart":   true,
		"latestVersion":    "0.34.0",
		"phase":            "idle",
	})
	var labels []string
	menu := trayMenuActions(trayWordsForLocale("en"), daemon.connection(), func(string) error { return nil }, func() {}, func(label string) {
		labels = append(labels, label)
	})

	menu.onCheck()

	if !slices.ContainsFunc(labels, func(label string) bool { return strings.Contains(label, "50%") }) {
		t.Fatalf("the tray showed %v, want the download's progress", labels)
	}
	if len(labels) == 0 {
		t.Fatal("the tray showed nothing")
	}
	last := labels[len(labels)-1]
	if !strings.Contains(last, "0.34.0") || !strings.Contains(last, "waiting") {
		t.Fatalf("the tray shows %q, want the installed version waiting for an idle moment", last)
	}
}

// The tray's own poll reads the daemon's state and asks for nothing else: the periodic check
// belongs to the daemon.
func TestTrayStateReadAsksTheDaemonForNothingButItsState(t *testing.T) {
	daemon := newRecordingDaemon(t)
	daemon.setState(map[string]any{
		"currentVersion":   "0.33.2",
		"installedVersion": "0.34.0",
		"pendingRestart":   true,
		"phase":            "idle",
	})

	state, err := daemon.connection().UpdateState(context.Background())
	if err != nil {
		t.Fatalf("UpdateState: %v", err)
	}

	if asks := daemon.askedTypes(); len(asks) != 1 || asks[0] != "daemon.update.get_state.request" {
		t.Fatalf("the tray asked the daemon for %v, want its update state only", asks)
	}
	if !state.PendingRestart || state.InstalledVersion == nil || *state.InstalledVersion != "0.34.0" {
		t.Fatalf("the tray read %+v, want the installed version waiting for a restart", state)
	}
	if label := trayWordsForLocale("en").updateLabel(state); !strings.Contains(label, "0.34.0") || !strings.Contains(label, "waiting") {
		t.Fatalf("the tray renders %q, want the installed version waiting for an idle moment", label)
	}
}

func TestTrayHelloCarriesNoLocalCredential(t *testing.T) {
	d := newRecordingDaemon(t)
	connection := &daemonConnection{addr: d.addr}
	if _, err := connection.UpdateState(context.Background()); err != nil {
		t.Fatalf("UpdateState: %v", err)
	}
	hello := d.firstHello()
	if hello == nil {
		t.Fatal("tray sent no hello")
	}
	if _, present := hello["auth"]; present {
		t.Fatalf("tray hello must rely on owner IPC, got auth = %#v", hello["auth"])
	}
}

func TestTrayDialsOwnerIPCOverPublishingHome(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_PASSWORD", "{{SECRET_3phtvzjc}}")
	homeDir := t.TempDir()
	srv, err := server.New(isolatedServerOptions(t, server.Options{HomeDir: homeDir, Version: "0.33.2"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ownerLn, err := server.StartOwnerListener(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	httpSrv := &http.Server{Handler: srv, ConnContext: server.OwnerConnContext}
	go func() { _ = httpSrv.Serve(ownerLn) }()
	t.Cleanup(func() {
		_ = httpSrv.Close()
		_ = ownerLn.Close()
	})
	discardListen := "127.0.0.1:1"
	if err := daemon.WritePIDLock(homeDir, daemon.PIDLockInfo{PID: 999_999, Listen: &discardListen, OwnerEndpoint: ownerLn.Endpoint()}); err != nil {
		t.Fatal(err)
	}
	connection := &daemonConnection{
		addr:    func() string { return discardListen },
		homeDir: homeDir,
	}
	if _, err := connection.UpdateState(context.Background()); err != nil {
		t.Fatalf("tray could not reach password-protected daemon over owner IPC: %v", err)
	}
}

func isolatedServerOptions(t *testing.T, opts server.Options) server.Options {
	t.Helper()
	opts.PiCommand = providerfixture.Configure(t, opts.HomeDir, opts.PiCommand)
	return opts
}

func TestTraySurfacesStructuredHelloRejection(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_PASSWORD", "tray-owner-refusal")
	homeDir := t.TempDir()
	srv, err := server.New(isolatedServerOptions(t, server.Options{HomeDir: homeDir, Version: "0.33.2"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	connection := &daemonConnection{addr: func() string { return strings.TrimPrefix(ts.URL, "http://") }}
	_, err = connection.UpdateState(context.Background())
	if err == nil {
		t.Fatal("tray connected to a password-protected daemon without a credential")
	}
	var rejection *HelloRejectedError
	if !errors.As(err, &rejection) {
		t.Fatalf("tray error = %T %v, want *HelloRejectedError", err, err)
	}
	if rejection.Reason != "password_required" {
		t.Fatalf("rejection reason = %q, want password_required", rejection.Reason)
	}
	if !slices.Contains(rejection.Accepts, "password") {
		t.Fatalf("rejection accepts = %v, want password", rejection.Accepts)
	}
	if rejection.Message == "" {
		t.Fatal("rejection message is empty")
	}
	if strings.Contains(err.Error(), "EOF") {
		t.Fatalf("tray lost the structured refusal to a socket EOF: %v", err)
	}
	if !strings.Contains(err.Error(), "password_required") || !strings.Contains(err.Error(), "password") {
		t.Fatalf("tray error text = %q, want reason and accepted methods", err.Error())
	}

	var labels []string
	menu := trayMenuActions(trayWordsForLocale("en"), connection, func(string) error { return nil }, func() {}, func(label string) {
		labels = append(labels, label)
	})
	menu.onCheck()
	if len(labels) == 0 || !strings.Contains(labels[len(labels)-1], "password_required") {
		t.Fatalf("tray rendered %v, want the structured refusal reason", labels)
	}
}

func TestTraySurfacesDaemonUpdateVerificationRefusalAndPreservesPredecessor(t *testing.T) {
	predecessor := updatefixture.BySpaceBinary(t, "0.38.1")

	for _, tc := range []struct {
		name    string
		payload []byte
		wantErr string
	}{
		{"wrong version binary", predecessor, `reports version "0.38.1", want "0.38.2"`},
		{"16 plain-text bytes", []byte("not-a-real-bin!\n"), "not a valid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
			sum := sha256.Sum256(tc.payload)
			sumHex := hex.EncodeToString(sum[:])
			assetName := selfupdate.BinaryAsset()
			feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/feed" {
					_ = json.NewEncoder(w).Encode(selfupdate.Release{
						Version: "0.38.2",
						URL:     "https://example.invalid/releases/v0.38.2",
						Assets: map[string]selfupdate.Asset{
							assetName: {
								URL:    "http://" + r.Host + "/download",
								Size:   int64(len(tc.payload)),
								SHA256: sumHex,
							},
						},
					})
					return
				}
				_, _ = w.Write(tc.payload)
			}))
			t.Cleanup(feed.Close)
			t.Setenv("BYSPACE_UPDATE_FEED", feed.URL+"/feed")

			homeDir := t.TempDir()
			exe := filepath.Join(t.TempDir(), updatefixture.ExecutableName())
			if err := os.WriteFile(exe, predecessor, 0o755); err != nil {
				t.Fatal(err)
			}
			srv, err := server.New(isolatedServerOptions(t, server.Options{
				HomeDir:          homeDir,
				Version:          "0.38.1",
				UpdateExecutable: exe,
			}))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = srv.Close() })
			ts := httptest.NewServer(srv)
			t.Cleanup(ts.Close)

			connection := &daemonConnection{
				addr:    func() string { return strings.TrimPrefix(ts.URL, "http://") },
				homeDir: homeDir,
			}
			var labels []string
			menu := trayMenuActions(trayWordsForLocale("en"), connection, func(string) error { return nil }, func() {}, func(label string) {
				labels = append(labels, label)
			})
			menu.onCheck()

			if len(labels) == 0 {
				t.Fatal("tray rendered no result label")
			}
			last := labels[len(labels)-1]
			if !strings.Contains(last, tc.wantErr) {
				t.Fatalf("tray rendered %q, want substring %q", last, tc.wantErr)
			}
			if strings.Contains(last, "installed") || strings.Contains(last, "waiting") {
				t.Fatalf("tray rendered false success: %q", last)
			}
			state, err := connection.UpdateState(context.Background())
			if err != nil {
				t.Fatalf("UpdateState: %v", err)
			}
			if state.PendingRestart || state.InstalledVersion != nil {
				t.Fatalf("daemon entered pending restart after rejected update: %+v", state)
			}
			gotBytes, err := os.ReadFile(exe)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(gotBytes, predecessor) {
				t.Fatalf("predecessor executable changed on disk")
			}
			updatefixture.AssertInstalledProductAndVersion(t, exe, "0.38.1")
		})
	}
}

func TestTrayRendersUpdateErrorEvenWithPriorPendingRestart(t *testing.T) {
	daemon := newRecordingDaemon(t)
	daemon.setState(map[string]any{
		"currentVersion":   "0.38.1",
		"installedVersion": "0.38.2",
		"pendingRestart":   true,
		"error":            "recovery required: previous verified executable preserved at /tmp/byspace.old",
		"phase":            "idle",
	})
	state, err := daemon.connection().UpdateState(context.Background())
	if err != nil {
		t.Fatalf("UpdateState: %v", err)
	}
	label := trayWordsForLocale("en").updateLabel(state)
	if !strings.Contains(label, "recovery required") {
		t.Fatalf("tray label = %q, want visible recovery error", label)
	}
}
