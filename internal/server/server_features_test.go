package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/store"
)

func runtimeFeatures(webPush, daemonPasswordManagement, daemonAccounts bool) map[string]any {
	return map[string]any{
		"webPush":                  webPush,
		"daemonPasswordManagement": daemonPasswordManagement,
		"daemonAccounts":           daemonAccounts,
	}
}

func dialFeatureInfoSession(t *testing.T, ctx context.Context, wsURL, clientID string, extra map[string]any) (*websocket.Conn, map[string]any) {
	t.Helper()
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	hello := map[string]any{
		"type": "hello", "clientId": clientID, "clientType": "browser", "protocolVersion": 1,
	}
	for key, value := range extra {
		hello[key] = value
	}
	raw, err := json.Marshal(hello)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatal(err)
	}
	return ws, readUntilSessionType(t, ctx, ws, "status", "server_info")
}

func readHTTPStatusFeatures(t *testing.T, srv *Server) map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode /api/status: %v", err)
	}
	features, ok := payload["features"].(map[string]any)
	if !ok {
		t.Fatalf("/api/status features = %#v", payload["features"])
	}
	return features
}

func TestHTTPStatusAndWebSocketServerInfoShareRuntimeFeatures(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ctx, wsURL := directHelloGate(t, srv)

	httpFeatures := readHTTPStatusFeatures(t, srv)
	want := runtimeFeatures(true, true, true)
	if !reflect.DeepEqual(httpFeatures, want) {
		t.Fatalf("HTTP features = %#v, want %#v", httpFeatures, want)
	}

	owner, ownerInfo := dialFeatureInfoSession(t, ctx, wsURL, "features-owner", nil)
	wsFeatures, ok := ownerInfo["features"].(map[string]any)
	if !ok {
		t.Fatalf("WebSocket features = %#v", ownerInfo["features"])
	}
	if !reflect.DeepEqual(wsFeatures, httpFeatures) {
		t.Fatalf("HTTP features %#v != WebSocket features %#v", httpFeatures, wsFeatures)
	}

	// A restricted session still receives the host capability map, while its permissions stay capped.
	restricted, restrictedInfo := dialFeatureInfoSession(t, ctx, wsURL, "features-restricted", map[string]any{
		"sessionPermissions": []string{"workspace.read"},
	})
	restrictedFeatures, ok := restrictedInfo["features"].(map[string]any)
	if !ok || !reflect.DeepEqual(restrictedFeatures, httpFeatures) {
		t.Fatalf("restricted features = %#v, want %#v", restrictedInfo["features"], httpFeatures)
	}
	permissions, _ := restrictedInfo["permissions"].([]any)
	if !reflect.DeepEqual(permissions, []any{"workspace.read"}) {
		t.Fatalf("restricted permissions = %#v, want [workspace.read]", restrictedInfo["permissions"])
	}
	sendSessionFrame(t, ctx, restricted, map[string]any{
		"type": "get_daemon_config_request", "requestId": "restricted_config",
	})
	denied := readUntilSessionType(t, ctx, restricted, "status", "error")
	if denied["requestId"] != "restricted_config" ||
		denied["error"] != "Permission denied for get_daemon_config_request" {
		t.Fatalf("restricted request = %#v", denied)
	}

	// Reconnecting reproduces the same capability map.
	if err := owner.Close(websocket.StatusNormalClosure, "reconnect"); err != nil {
		t.Fatal(err)
	}
	_, reconnectedInfo := dialFeatureInfoSession(t, ctx, wsURL, "features-owner-reconnected", nil)
	reconnectedFeatures, ok := reconnectedInfo["features"].(map[string]any)
	if !ok || !reflect.DeepEqual(reconnectedFeatures, httpFeatures) {
		t.Fatalf("reconnected features = %#v, want %#v", reconnectedInfo["features"], httpFeatures)
	}
}

func TestPasswordProtectedHTTPAndWebSocketPublishSameFeatures(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	setDaemonPassword(t, srv, "features-password")
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)

	unauth, err := http.Get(ts.URL + "/api/status")
	if err != nil {
		t.Fatal(err)
	}
	_ = unauth.Body.Close()
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /api/status = %d, want 401", unauth.StatusCode)
	}

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/api/status", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer features-password")
	auth, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var httpPayload map[string]any
	if err := json.NewDecoder(auth.Body).Decode(&httpPayload); err != nil {
		t.Fatal(err)
	}
	_ = auth.Body.Close()
	if auth.StatusCode != http.StatusOK {
		t.Fatalf("authenticated /api/status = %d, want 200", auth.StatusCode)
	}
	httpFeatures, ok := httpPayload["features"].(map[string]any)
	if !ok {
		t.Fatalf("HTTP features = %#v", httpPayload["features"])
	}

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	_, info := dialFeatureInfoSession(t, ctx, wsURL, "password-features", map[string]any{
		"auth": map[string]any{"kind": "password", "password": "features-password"},
	})
	wsFeatures, ok := info["features"].(map[string]any)
	if !ok {
		t.Fatalf("WebSocket features = %#v", info["features"])
	}
	want := runtimeFeatures(true, true, true)
	if !reflect.DeepEqual(httpFeatures, want) || !reflect.DeepEqual(wsFeatures, want) {
		t.Fatalf("HTTP features = %#v, WebSocket features = %#v, want %#v", httpFeatures, wsFeatures, want)
	}
}

func TestServerInfoFeaturesFollowRuntimeState(t *testing.T) {
	bare := &Server{serverID: "srv_bare", version: "test", listenAddr: "127.0.0.1:0", store: store.New(t.TempDir())}
	bareFeatures, ok := bare.buildServerInfoPayload()["features"].(map[string]any)
	if !ok {
		t.Fatalf("bare server features = %#v", bare.buildServerInfoPayload()["features"])
	}
	if want := runtimeFeatures(false, false, false); !reflect.DeepEqual(bareFeatures, want) {
		t.Fatalf("bare server features = %#v, want %#v", bareFeatures, want)
	}
	if httpFeatures := readHTTPStatusFeatures(t, bare); !reflect.DeepEqual(httpFeatures, bareFeatures) {
		t.Fatalf("bare HTTP features = %#v, want %#v", httpFeatures, bareFeatures)
	}

	configured := &Server{
		vapidKeys: home.VAPIDKeys{PublicKey: "vapid-public-key"},
		passwords: &daemonPasswordStore{},
		access:    &accessService{},
	}
	configuredFeatures, ok := configured.buildServerInfoPayload()["features"].(map[string]any)
	if !ok {
		t.Fatalf("configured server features = %#v", configured.buildServerInfoPayload()["features"])
	}
	if want := runtimeFeatures(true, true, true); !reflect.DeepEqual(configuredFeatures, want) {
		t.Fatalf("configured server features = %#v, want %#v", configuredFeatures, want)
	}
}
