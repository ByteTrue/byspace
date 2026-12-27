package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type connectedClientsDialHello struct {
	clientID           string
	clientType         string
	appVersion         string
	clientInfo         map[string]any
	hostLink           bool
	sessionPermissions []string
}

func dialConnectedClient(
	t *testing.T,
	ctx context.Context,
	wsURL string,
	spec connectedClientsDialHello,
	userAgent string,
) *websocket.Conn {
	t.Helper()
	options := &websocket.DialOptions{}
	if userAgent != "" {
		options.HTTPHeader = http.Header{"User-Agent": []string{userAgent}}
	}
	ws, _, err := websocket.Dial(ctx, wsURL, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	hello := map[string]any{
		"type": "hello", "clientId": spec.clientID, "clientType": spec.clientType,
		"protocolVersion": WSProtocolVersion,
	}
	if spec.appVersion != "" {
		hello["appVersion"] = spec.appVersion
	}
	if spec.clientInfo != nil {
		hello["clientInfo"] = spec.clientInfo
	}
	if spec.hostLink {
		hello["hostLink"] = true
	}
	if spec.sessionPermissions != nil {
		hello["sessionPermissions"] = spec.sessionPermissions
	}
	raw, err := json.Marshal(hello)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatal(err)
	}
	readUntilSessionType(t, ctx, ws, "status", "server_info")
	return ws
}

var connectedClientsRequestSeq atomic.Int64

func listConnectedClients(t *testing.T, ctx context.Context, ws *websocket.Conn, includeInternal bool) []map[string]any {
	t.Helper()
	requestID := fmt.Sprintf("clients_%d", connectedClientsRequestSeq.Add(1))
	frame, err := json.Marshal(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type": "daemon.clients.list.request", "requestId": requestID,
			"includeInternal": includeInternal,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Write(ctx, websocket.MessageText, frame); err != nil {
		t.Fatalf("write clients list: %v", err)
	}
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read clients list %s: %v", requestID, err)
		}
		payload, ok := matchSessionFrame(data, "daemon.clients.list.response", "")
		if !ok || payload["requestId"] != requestID {
			continue
		}
		rawSessions, _ := payload["sessions"].([]any)
		sessions := make([]map[string]any, 0, len(rawSessions))
		for _, raw := range rawSessions {
			if entry, ok := raw.(map[string]any); ok {
				sessions = append(sessions, entry)
			}
		}
		return sessions
	}
}

func eventuallyConnectedClients(
	t *testing.T,
	ctx context.Context,
	ws *websocket.Conn,
	includeInternal bool,
	accept func([]map[string]any) bool,
) []map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last []map[string]any
	for time.Now().Before(deadline) {
		last = listConnectedClients(t, ctx, ws, includeInternal)
		if accept(last) {
			return last
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("connected clients condition not met; last = %+v", last)
	return nil
}

func findClientSession(sessions []map[string]any, clientName string) map[string]any {
	for _, session := range sessions {
		if session["name"] == clientName {
			return session
		}
	}
	return nil
}

func clientSessionIDs(sessions []map[string]any) []string {
	ids := make([]string, 0, len(sessions))
	for _, session := range sessions {
		id, _ := session["sessionId"].(string)
		ids = append(ids, id)
	}
	return ids
}

func TestConnectedClientsAggregateSocketsAndKeepReconnectingSession(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"

	owner := dialConnectedClient(t, ctx, wsURL, connectedClientsDialHello{
		clientID: "owner-browser", clientType: "browser",
	}, "")
	initial := listConnectedClients(t, ctx, owner, false)
	if len(initial) != 1 || initial[0]["isCurrentSession"] != true {
		t.Fatalf("initial sessions = %+v", initial)
	}

	phoneHello := connectedClientsDialHello{
		clientID: "phone-browser", clientType: "mobile", appVersion: "0.37.1",
		clientInfo: map[string]any{"name": "Phone", "platform": "ios", "osName": "iOS"},
	}
	phoneA := dialConnectedClient(t, ctx, wsURL, phoneHello, "")
	phoneB := dialConnectedClient(t, ctx, wsURL, phoneHello, "")

	aggregated := eventuallyConnectedClients(t, ctx, owner, false, func(sessions []map[string]any) bool {
		phone := findClientSession(sessions, "Phone")
		return phone != nil && phone["socketCount"] == float64(2)
	})
	phone := findClientSession(aggregated, "Phone")
	if len(aggregated) != 2 || phone == nil {
		t.Fatalf("aggregated sessions = %+v", aggregated)
	}
	phoneSessionID, _ := phone["sessionId"].(string)
	if phoneSessionID == "" {
		t.Fatalf("phone session missing id: %+v", phone)
	}

	_ = phoneB.Close(websocket.StatusNormalClosure, "one tab closed")
	oneSocket := eventuallyConnectedClients(t, ctx, owner, false, func(sessions []map[string]any) bool {
		entry := findClientSession(sessions, "Phone")
		return entry != nil && entry["socketCount"] == float64(1)
	})
	phone = findClientSession(oneSocket, "Phone")
	if phone["sessionId"] != phoneSessionID || phone["socketCount"] != float64(1) {
		t.Fatalf("phone after one socket closed = %+v", phone)
	}

	_ = phoneA.Close(websocket.StatusNormalClosure, "phone gone")
	reconnecting := eventuallyConnectedClients(t, ctx, owner, false, func(sessions []map[string]any) bool {
		entry := findClientSession(sessions, "Phone")
		return entry != nil && entry["socketCount"] == float64(0)
	})
	phone = findClientSession(reconnecting, "Phone")
	if phone["sessionId"] != phoneSessionID || phone["socketCount"] != float64(0) {
		t.Fatalf("phone in reconnect grace = %+v", phone)
	}
	if phone["remoteIp"] != "127.0.0.1" || phone["ipSource"] != "direct" {
		t.Fatalf("phone retained identity = %+v", phone)
	}

	phoneC := dialConnectedClient(t, ctx, wsURL, phoneHello, "")
	resumed := eventuallyConnectedClients(t, ctx, owner, false, func(sessions []map[string]any) bool {
		entry := findClientSession(sessions, "Phone")
		return entry != nil && entry["socketCount"] == float64(1)
	})
	phone = findClientSession(resumed, "Phone")
	if phone["sessionId"] != phoneSessionID || phone["socketCount"] != float64(1) {
		t.Fatalf("phone after reconnect = %+v", phone)
	}

	ownList := listConnectedClients(t, ctx, phoneC, false)
	phone = findClientSession(ownList, "Phone")
	if phone == nil || phone["isCurrentSession"] != true {
		t.Fatalf("phone list does not mark itself current: %+v", ownList)
	}
	ownerEntry := findClientSession(ownList, "Web")
	if ownerEntry == nil && len(ownList) > 0 {
		// Owner has no name and clientType browser; it renders through appKind/fallbacks.
		for _, entry := range ownList {
			if entry["sessionId"] != phoneSessionID {
				ownerEntry = entry
			}
		}
	}
	if ownerEntry != nil && ownerEntry["isCurrentSession"] != false {
		t.Fatalf("owner entry marked current for phone: %+v", ownerEntry)
	}
}

func TestConnectedClientsFilterInternalSessionsButKeepCurrentAndHostLinks(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"

	currentCLI := dialConnectedClient(t, ctx, wsURL, connectedClientsDialHello{
		clientID: "owner-cli", clientType: "cli", clientInfo: map[string]any{"name": "Current CLI"},
	}, "")
	_ = dialConnectedClient(t, ctx, wsURL, connectedClientsDialHello{
		clientID: "internal-cli", clientType: "cli", clientInfo: map[string]any{"name": "Internal CLI"},
	}, "")
	_ = dialConnectedClient(t, ctx, wsURL, connectedClientsDialHello{
		clientID: "internal-mcp", clientType: "mcp", clientInfo: map[string]any{"name": "Internal MCP"},
	}, "")
	_ = dialConnectedClient(t, ctx, wsURL, connectedClientsDialHello{
		clientID: "peer-host-link", clientType: "cli", hostLink: true,
		clientInfo: map[string]any{"name": "Peer daemon", "appKind": "daemon"},
	}, "")
	_ = dialConnectedClient(t, ctx, wsURL, connectedClientsDialHello{
		clientID: "visible-browser", clientType: "browser", clientInfo: map[string]any{"name": "Visible browser"},
	}, "")

	visible := listConnectedClients(t, ctx, currentCLI, false)
	names := map[string]bool{}
	for _, session := range visible {
		name, _ := session["name"].(string)
		names[name] = true
	}
	if !names["Current CLI"] || !names["Peer daemon"] || !names["Visible browser"] {
		t.Fatalf("visible sessions missing expected entries: %+v", visible)
	}
	if names["Internal CLI"] || names["Internal MCP"] {
		t.Fatalf("internal sessions leaked into default list: %+v", visible)
	}
	hostLink := findClientSession(visible, "Peer daemon")
	if hostLink == nil || hostLink["servesHostLink"] != true || hostLink["appKind"] != "daemon" {
		t.Fatalf("host link session = %+v", hostLink)
	}

	full := listConnectedClients(t, ctx, currentCLI, true)
	for _, name := range []string{"Current CLI", "Internal CLI", "Internal MCP", "Peer daemon", "Visible browser"} {
		if findClientSession(full, name) == nil {
			t.Fatalf("includeInternal list missing %q: %+v", name, full)
		}
	}
}

func TestConnectedClientsMetadataSanitizationAndFallbacks(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"

	owner := dialConnectedClient(t, ctx, wsURL, connectedClientsDialHello{
		clientID: "metadata-owner", clientType: "cli", clientInfo: map[string]any{"name": "Owner"},
	}, "")
	_ = dialConnectedClient(t, ctx, wsURL, connectedClientsDialHello{
		clientID: "dirty-client", clientType: "mobile", appVersion: "0.19.0\n",
		clientInfo: map[string]any{
			"name":        "  Evil\u202E\u0007\n\tDevice\u2066Name\u200F  ",
			"platform":    "macos",
			"appKind":     "desktop\r\n",
			"osName":      "macOS\u001B[31m",
			"osVersion":   "15.3\u202A.1",
			"deviceModel": "MacBook\t\tPro",
			"browserName": "Chrome\u007F",
		},
	}, "")
	_ = dialConnectedClient(t, ctx, wsURL, connectedClientsDialHello{
		clientID: "browser-fallback", clientType: "browser",
	}, "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	_ = dialConnectedClient(t, ctx, wsURL, connectedClientsDialHello{
		clientID: "legacy-electron", clientType: "mobile", appVersion: "0.18.2",
	}, "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) BySpace/0.18.2 Chrome/130.0.0.0 Electron/33.2.0 Safari/537.36")
	_ = dialConnectedClient(t, ctx, wsURL, connectedClientsDialHello{
		clientID: "retired-hub-client", clientType: "hub",
	}, "")
	_ = dialConnectedClient(t, ctx, wsURL, connectedClientsDialHello{
		clientID: "raw-host-link", clientType: "cli", hostLink: true,
	}, "")

	sessions := listConnectedClients(t, ctx, owner, true)
	byDevice := func(deviceKey string) map[string]any {
		for _, session := range sessions {
			if session["deviceKey"] == deviceKey {
				return session
			}
		}
		return nil
	}

	dirty := byDevice("client:owner:dirty-client")
	if dirty == nil {
		t.Fatalf("dirty session missing: %+v", sessions)
	}
	if dirty["name"] != "Evil DeviceName" || dirty["appKind"] != "desktop" ||
		dirty["osName"] != "macOS[31m" || dirty["osVersion"] != "15.3.1" ||
		dirty["deviceModel"] != "MacBook Pro" || dirty["browserName"] != "Chrome" ||
		dirty["appVersion"] != "0.19.0" {
		t.Fatalf("sanitized metadata = %+v", dirty)
	}

	browser := byDevice("client:owner:browser-fallback")
	if browser == nil {
		t.Fatalf("browser fallback missing: %+v", sessions)
	}
	if browser["appKind"] != "web" || browser["browserName"] != "Chrome" ||
		browser["osName"] != "macOS" || browser["name"] != "Chrome on macOS" {
		t.Fatalf("browser UA fallback = %+v", browser)
	}

	electron := byDevice("client:owner:legacy-electron")
	if electron == nil {
		t.Fatalf("electron fallback missing: %+v", sessions)
	}
	if electron["appKind"] != "desktop" || electron["platform"] != "macos" ||
		electron["osName"] != "macOS" || electron["clientType"] != "mobile" {
		t.Fatalf("electron UA fallback = %+v", electron)
	}

	retiredHub := byDevice("client:owner:retired-hub-client")
	if retiredHub == nil {
		t.Fatalf("retired hub client session missing: %+v", sessions)
	}
	if retiredHub["clientType"] != "browser" || retiredHub["appKind"] != "web" {
		t.Fatalf("retired hub client must fall back to a browser session: %+v", retiredHub)
	}

	hostLink := byDevice("client:owner:raw-host-link")
	if hostLink == nil {
		t.Fatalf("host link missing: %+v", sessions)
	}
	if hostLink["servesHostLink"] != true || hostLink["appKind"] != "daemon" {
		t.Fatalf("host link defaults = %+v", hostLink)
	}
}

func TestNormalizeObservedRemoteIPAndTransportClassification(t *testing.T) {
	ipCases := map[string]string{
		"::ffff:100.84.12.9": "100.84.12.9",
		"[2001:db8::42]":     "2001:db8::42",
		"fe80::1%en0":        "fe80::1",
		" 192.168.1.5 ":      "192.168.1.5",
		"2001:db8::42":       "2001:db8::42",
		"not-an-ip":          "",
		"::ffff:999.1.1.1":   "",
		"[fe80::1%25en0]":    "fe80::1",
	}
	for raw, want := range ipCases {
		if got := normalizeObservedRemoteIP(raw); got != want {
			t.Errorf("normalizeObservedRemoteIP(%q) = %q, want %q", raw, got, want)
		}
	}
	ipSourceCases := []struct {
		transport string
		raw       string
		ip        string
		source    string
	}{
		{"direct", "::ffff:192.168.1.25", "192.168.1.25", "direct"},
		{"local", "127.0.0.1", "127.0.0.1", "direct"},
		{"tailscale", "100.84.12.9", "100.84.12.9", "direct"},
		{"relay", "198.51.100.1", "", ""},
		{"via", "198.51.100.1", "", ""},
		{"local_ipc", "127.0.0.1", "", ""},
	}
	for _, tc := range ipSourceCases {
		ip, source := resolveObservedRemoteIP(tc.transport, tc.raw)
		if ip != tc.ip || source != tc.source {
			t.Errorf("resolveObservedRemoteIP(%q, %q) = (%q, %q), want (%q, %q)",
				tc.transport, tc.raw, ip, source, tc.ip, tc.source)
		}
	}
}

func TestConnectedClientsSortCurrentThenLiveThenRetainedByConnectedAt(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"

	current := dialConnectedClient(t, ctx, wsURL, connectedClientsDialHello{
		clientID: "sort-owner", clientType: "cli", clientInfo: map[string]any{"name": "Current"},
	}, "")
	time.Sleep(2 * time.Millisecond)
	retainedWS := dialConnectedClient(t, ctx, wsURL, connectedClientsDialHello{
		clientID: "sort-retained", clientType: "browser", clientInfo: map[string]any{"name": "Retained"},
	}, "")
	time.Sleep(2 * time.Millisecond)
	_ = dialConnectedClient(t, ctx, wsURL, connectedClientsDialHello{
		clientID: "sort-live-1", clientType: "browser", clientInfo: map[string]any{"name": "Live one"},
	}, "")
	time.Sleep(2 * time.Millisecond)
	_ = dialConnectedClient(t, ctx, wsURL, connectedClientsDialHello{
		clientID: "sort-live-2", clientType: "browser", clientInfo: map[string]any{"name": "Live two"},
	}, "")

	_ = retainedWS.Close(websocket.StatusNormalClosure, "retained")
	sessions := eventuallyConnectedClients(t, ctx, current, false, func(sessions []map[string]any) bool {
		entry := findClientSession(sessions, "Retained")
		return entry != nil && entry["socketCount"] == float64(0)
	})
	names := make([]string, 0, len(sessions))
	for _, session := range sessions {
		name, _ := session["name"].(string)
		names = append(names, name)
	}
	want := []string{"Current", "Live one", "Live two", "Retained"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("session order = %v, want %v", names, want)
	}
}
