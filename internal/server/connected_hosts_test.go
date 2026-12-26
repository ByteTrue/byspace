package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
)

func hostTestServer(t *testing.T, homeDir string) (*Server, *httptest.Server, string) {
	t.Helper()
	srv := newIsolatedTestServer(t, homeDir)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return srv, ts, ts.Listener.Addr().String()
}

func hostRPCRequest(t *testing.T, ctx context.Context, ws *websocket.Conn, request map[string]any, wantType string) map[string]any {
	t.Helper()
	sendSessionFrame(t, ctx, ws, request)
	return readUntilSessionType(t, ctx, ws, wantType, "")
}

func hostRPCError(t *testing.T, ctx context.Context, ws *websocket.Conn, request map[string]any) (string, string) {
	t.Helper()
	sendSessionFrame(t, ctx, ws, request)
	payload := readUntilSessionType(t, ctx, ws, "rpc_error", "")
	code, _ := payload["code"].(string)
	message, _ := payload["error"].(string)
	return code, message
}

func listHostsForTest(t *testing.T, ctx context.Context, ws *websocket.Conn) []map[string]any {
	t.Helper()
	payload := hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.list.request", "requestId": "list_hosts",
	}, "hosts.list.response")
	directory := payload["directory"].(map[string]any)
	rawHosts := directory["hosts"].([]any)
	out := make([]map[string]any, 0, len(rawHosts))
	for _, raw := range rawHosts {
		out = append(out, raw.(map[string]any))
	}
	return out
}

func waitForHost(t *testing.T, ctx context.Context, ws *websocket.Conn, index int, predicate func(host map[string]any) bool) map[string]any {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		hosts := listHostsForTest(t, ctx, ws)
		if index < len(hosts) && predicate(hosts[index]) {
			return hosts[index]
		}
		if time.Now().After(deadline) {
			t.Fatalf("host %d did not reach expected state: %+v", index, hosts)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestConnectedHostsAddListUpdateAuthorityAndPersistence(t *testing.T) {
	home := t.TempDir()
	srv, ts, _ := hostTestServer(t, home)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	ws := dialOpenSession(t, ctx, wsURL, "host-owner")

	hosts := listHostsForTest(t, ctx, ws)
	if len(hosts) != 0 {
		t.Fatalf("initial hosts = %+v", hosts)
	}
	for _, bad := range []string{
		"alice:example-secret@localhost:6767",
		"not-a-scheme://localhost:6767",
		"localhost/path:6767",
	} {
		code, message := hostRPCError(t, ctx, ws, map[string]any{
			"type": "hosts.add.request", "requestId": "bad_add",
			"input": map[string]any{"connection": bad},
		})
		if code != "invalid_connection" {
			t.Fatalf("bad connection %q failure = %s %s", bad, code, message)
		}
		if strings.Contains(message, "example-secret") {
			t.Fatalf("error leaked secret: %s", message)
		}
	}
	if hosts := listHostsForTest(t, ctx, ws); len(hosts) != 0 {
		t.Fatalf("invalid additions persisted: %+v", hosts)
	}

	created := hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.add.request", "requestId": "add_1",
		"input": map[string]any{
			"connection": "tcp://127.0.0.1:1?password=private-secret",
			"label":      "Unavailable", "metadata": map[string]any{"team": "infra"},
			"sourceKey": "stable",
		},
	}, "hosts.add.response")["host"].(map[string]any)
	id := created["registrationId"].(string)
	if !strings.HasPrefix(id, "hst_") || created["label"] != "Unavailable" ||
		created["source"].(map[string]any)["id"] != "owner" ||
		created["source"].(map[string]any)["key"] != "stable" ||
		created["targetDescription"] != "tcp://127.0.0.1:1" {
		t.Fatalf("created host = %+v", created)
	}
	if _, leaked := created["connection"]; leaked {
		t.Fatalf("summary exposed private connection: %+v", created)
	}
	rawList, _ := json.Marshal(listHostsForTest(t, ctx, ws))
	if strings.Contains(string(rawList), "private-secret") {
		t.Fatalf("list leaked private connection: %s", rawList)
	}
	hostsPath := filepath.Join(home, "hosts.json")
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(hostsPath); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("hosts.json mode = %v err=%v", info, err)
		}
	}

	disabled := hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.update.request", "requestId": "disable_1",
		"registrationId": id, "patch": map[string]any{"enabled": false},
	}, "hosts.update.response")["host"].(map[string]any)
	if disabled["enabled"] != false || disabled["status"] != "disabled" {
		t.Fatalf("disabled host = %+v", disabled)
	}

	// Re-adding the same source key and configuration is idempotent and returns the disabled row.
	repeated := hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.add.request", "requestId": "add_repeat",
		"input": map[string]any{
			"connection": "tcp://127.0.0.1:1?password=private-secret",
			"label":      "Unavailable", "metadata": map[string]any{"team": "infra"},
			"sourceKey": "stable",
		},
	}, "hosts.add.response")["host"].(map[string]any)
	if repeated["registrationId"] != id || repeated["enabled"] != false {
		t.Fatalf("idempotent add = %+v", repeated)
	}
	code, _ := hostRPCError(t, ctx, ws, map[string]any{
		"type": "hosts.add.request", "requestId": "conflict",
		"input": map[string]any{"connection": "127.0.0.1:2", "sourceKey": "stable"},
	})
	if code != "source_conflict" {
		t.Fatalf("source conflict code = %s", code)
	}

	// Authority: another source cannot replace connection/metadata, but access managers can; a source
	// can always edit its own display/enabled fields.
	registry := srv.connectedHosts
	other := hostActor{SourceID: "somebody"}
	if _, err := registry.update(id, hostUpdateInput{Connection: func() *string { v := "tcp://127.0.0.1:3"; return &v }()}, other); err == nil || err.code != "permission_denied" {
		t.Fatalf("other source replace connection error = %v", err)
	}
	if err := registry.remove(id, other); err == nil || err.code != "permission_denied" {
		t.Fatalf("other source remove error = %v", err)
	}
	label := "Renamed"
	if _, err := registry.update(id, hostUpdateInput{Label: &label, HasLabel: true}, other); err != nil {
		t.Fatalf("label update by tunnel manager error = %v", err)
	}
	if _, err := registry.update(id, hostUpdateInput{ReplaceIdentity: true}, hostActor{SourceID: "owner"}); err == nil || err.code != "invalid_connection" {
		t.Fatalf("replace identity without connection error = %v", err)
	}
	conn := "tcp://127.0.0.1:4"
	if _, err := registry.update(id, hostUpdateInput{Connection: &conn}, hostActor{SourceID: "somebody", ManageSources: true}); err != nil {
		t.Fatalf("manager connection update error = %v", err)
	}

	if _, err := registry.update(id, hostUpdateInput{Enabled: boolHostPtr(false)}, hostActor{SourceID: "owner"}); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.update(id, hostUpdateInput{Label: strHostPtr("Persistent"), HasLabel: true}, hostActor{SourceID: "owner"}); err != nil {
		t.Fatal(err)
	}
	// Restart: disabled configuration and source survive.
	_ = ws.CloseNow()
	_ = srv.Close()
	restarted, ts2, _ := hostTestServer(t, home)
	_ = restarted
	ctx2, cancel2 := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel2()
	ws2 := dialOpenSession(t, ctx2, "ws"+strings.TrimPrefix(ts2.URL, "http")+"/ws", "host-restart")
	hosts = listHostsForTest(t, ctx2, ws2)
	if len(hosts) != 1 || hosts[0]["registrationId"] != id || hosts[0]["label"] != "Persistent" ||
		hosts[0]["enabled"] != false || hosts[0]["status"] != "disabled" {
		t.Fatalf("restarted hosts = %+v", hosts)
	}
	// Manager removal works.
	if err := restarted.connectedHosts.remove(id, hostActor{SourceID: "manager", ManageSources: true}); err != nil {
		t.Fatalf("manager remove error = %v", err)
	}
	if hosts := listHostsForTest(t, ctx2, ws2); len(hosts) != 0 {
		t.Fatalf("hosts after remove = %+v", hosts)
	}
}

func TestConnectedHostUsesRelayOfferLabelWhenNoExplicitLabel(t *testing.T) {
	_, ts, _ := hostTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	ws := dialOpenSession(t, ctx, wsURL, "host-label-owner")

	fromOffer := hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.add.request", "requestId": "add_offer_label",
		"input": map[string]any{
			"connection": "relay://127.0.0.1:1/srv_remote?key=pk_test&ssl=true&label=Home+VPS",
		},
	}, "hosts.add.response")["host"].(map[string]any)
	if fromOffer["label"] != "Home VPS" {
		t.Fatalf("offer label default = %+v, want Home VPS", fromOffer)
	}

	explicit := hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.add.request", "requestId": "add_explicit_label",
		"input": map[string]any{
			"connection": "relay://127.0.0.1:1/srv_remote?key=pk_test&ssl=true&label=Offer+Name",
			"label":      "Explicit name",
		},
	}, "hosts.add.response")["host"].(map[string]any)
	if explicit["label"] != "Explicit name" {
		t.Fatalf("explicit label = %+v, want explicit to win", explicit)
	}
}

func boolHostPtr(v bool) *bool    { return &v }
func strHostPtr(v string) *string { return &v }

func hostConnectionForAddr(addr string, extra string) string {
	return "tcp://" + addr + extra
}

func TestConnectedHostsLinkSelfDuplicateIdentityAndRecovery(t *testing.T) {
	a, tsA, addrA := hostTestServer(t, t.TempDir())
	b, _, addrB := hostTestServer(t, t.TempDir())
	_ = a
	_ = b
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(tsA.URL, "http")+"/ws", "host-admin")

	// Self host: identity is discovered and persisted before reporting self_host.
	selfCreated := hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.add.request", "requestId": "self_add",
		"input": map[string]any{"connection": "tcp://" + addrA},
	}, "hosts.add.response")["host"].(map[string]any)
	selfID := selfCreated["registrationId"].(string)
	selfHost := waitForHost(t, ctx, ws, 0, func(host map[string]any) bool {
		errObj, _ := host["error"].(map[string]any)
		return errObj != nil && errObj["code"] == "self_host"
	})
	if selfHost["serverId"] != a.ServerID() || selfHost["status"] != "error" || selfHost["nextRetryAt"] != nil {
		t.Fatalf("self host = %+v", selfHost)
	}
	hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.remove.request", "requestId": "self_rm", "registrationId": selfID,
	}, "hosts.remove.response")

	// Reach B online.
	online := hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.add.request", "requestId": "b_add",
		"input": map[string]any{"connection": "tcp://" + addrB},
	}, "hosts.add.response")["host"].(map[string]any)
	bRegistration := online["registrationId"].(string)
	bHost := waitForHost(t, ctx, ws, 0, func(host map[string]any) bool {
		return host["status"] == "online"
	})
	if bHost["serverId"] != b.ServerID() || bHost["error"] != nil || bHost["nextRetryAt"] != nil {
		t.Fatalf("online B host = %+v", bHost)
	}
	if permissions, ok := bHost["permissions"].([]any); !ok || len(permissions) == 0 {
		t.Fatalf("online host permissions = %+v", bHost["permissions"])
	}
	if _, hasVersion := bHost["version"]; !hasVersion {
		t.Fatalf("online host missing version: %+v", bHost)
	}
	if _, hasConnected := bHost["connectedAt"]; !hasConnected {
		t.Fatalf("online host missing connectedAt: %+v", bHost)
	}

	// A second registration to the same daemon via ws:// is a terminal duplicate.
	hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.add.request", "requestId": "dup_add",
		"input": map[string]any{"connection": "ws://" + addrB + "/ws"},
	}, "hosts.add.response")
	duplicate := waitForHost(t, ctx, ws, 1, func(host map[string]any) bool {
		errObj, _ := host["error"].(map[string]any)
		return errObj != nil && errObj["code"] == "duplicate_host"
	})
	if duplicate["serverId"] != b.ServerID() || duplicate["status"] != "error" || duplicate["nextRetryAt"] != nil {
		t.Fatalf("duplicate host = %+v", duplicate)
	}
	hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.remove.request", "requestId": "dup_rm",
		"registrationId": duplicate["registrationId"],
	}, "hosts.remove.response")

	// Changing the destination without explicit replacement pins the old identity and reports mismatch.
	c, tsC, _ := hostTestServer(t, t.TempDir())
	_ = tsC
	hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.update.request", "requestId": "change_c",
		"registrationId": bRegistration,
		"patch":          map[string]any{"connection": "tcp://" + tsC.Listener.Addr().String()},
	}, "hosts.update.response")
	mismatch := waitForHost(t, ctx, ws, 0, func(host map[string]any) bool {
		errObj, _ := host["error"].(map[string]any)
		return errObj != nil && errObj["code"] == "server_id_mismatch"
	})
	if mismatch["serverId"] != b.ServerID() || mismatch["status"] != "error" {
		t.Fatalf("mismatch host = %+v", mismatch)
	}
	hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.update.request", "requestId": "replace_c",
		"registrationId": bRegistration,
		"patch": map[string]any{
			"connection": "tcp://" + tsC.Listener.Addr().String(), "replaceIdentity": true,
		},
	}, "hosts.update.response")
	replaced := waitForHost(t, ctx, ws, 0, func(host map[string]any) bool {
		return host["status"] == "online" && host["serverId"] == c.ServerID()
	})
	if replaced["error"] != nil {
		t.Fatalf("replaced host = %+v", replaced)
	}
	hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.remove.request", "requestId": "replace_rm", "registrationId": bRegistration,
	}, "hosts.remove.response")

	// Authentication refusal is terminal; replacing credentials brings the host online.
	secureB, _, addrSecure := hostTestServer(t, t.TempDir())
	setDaemonPassword(t, secureB, "right-password")
	authHost := hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.add.request", "requestId": "auth_add",
		"input": map[string]any{"connection": "tcp://" + addrSecure + "?password=wrong-password"},
	}, "hosts.add.response")["host"].(map[string]any)
	authID := authHost["registrationId"].(string)
	authFailed := waitForHost(t, ctx, ws, 0, func(host map[string]any) bool {
		errObj, _ := host["error"].(map[string]any)
		return errObj != nil && errObj["code"] == "authentication_failed"
	})
	if authFailed["status"] != "error" || authFailed["nextRetryAt"] != nil {
		t.Fatalf("auth failed host = %+v", authFailed)
	}
	rawList, _ := json.Marshal(authFailed)
	if strings.Contains(string(rawList), "wrong-password") {
		t.Fatalf("host listing leaked password: %s", rawList)
	}
	hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.update.request", "requestId": "auth_fix",
		"registrationId": authID,
		"patch":          map[string]any{"connection": "tcp://" + addrSecure + "?password=right-password"},
	}, "hosts.update.response")
	waitForHost(t, ctx, ws, 0, func(host map[string]any) bool {
		return host["status"] == "online" && host["serverId"] == secureB.ServerID()
	})
	hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.remove.request", "requestId": "auth_rm", "registrationId": authID,
	}, "hosts.remove.response")

	// Unreachable target becomes online once a daemon starts on the reserved address.
	reservation, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	reservedAddr := reservation.Addr().String()
	_ = reservation.Close()
	unreachable := hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.add.request", "requestId": "unreachable_add",
		"input": map[string]any{"connection": "tcp://" + reservedAddr},
	}, "hosts.add.response")["host"].(map[string]any)
	unreachableID := unreachable["registrationId"].(string)
	offline := waitForHost(t, ctx, ws, 0, func(host map[string]any) bool {
		return host["status"] == "offline" && host["nextRetryAt"] != nil
	})
	if offline["error"].(map[string]any)["code"] != "host_offline" {
		t.Fatalf("offline host = %+v", offline)
	}
	listener, err := net.Listen("tcp", reservedAddr)
	if err != nil {
		t.Skipf("could not re-bind reserved port: %v", err)
	}
	startedB := newIsolatedTestServer(t, t.TempDir())
	startedServer := httptest.NewUnstartedServer(startedB)
	startedServer.Listener = listener
	startedServer.Start()
	t.Cleanup(startedServer.Close)
	waitForHost(t, ctx, ws, 0, func(host map[string]any) bool {
		return host["status"] == "online" && host["serverId"] == startedB.ServerID()
	})
	hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.remove.request", "requestId": "unreachable_rm", "registrationId": unreachableID,
	}, "hosts.remove.response")
}

func TestConnectedHostsRouteFramesAndPermissionCeiling(t *testing.T) {
	a, tsA, _ := hostTestServer(t, t.TempDir())
	_ = a
	_, _, addrB := hostTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(tsA.URL, "http")+"/ws", "route-admin")
	created := hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.add.request", "requestId": "route_add",
		"input": map[string]any{"connection": "tcp://" + addrB},
	}, "hosts.add.response")["host"].(map[string]any)
	waitForHost(t, ctx, ws, 0, func(host map[string]any) bool { return host["status"] == "online" })
	host := listHostsForTest(t, ctx, ws)[0]
	serverID := host["serverId"].(string)

	opened := hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.route.open.request", "requestId": "route_open",
		"serverId": serverID, "scopeId": "scope-one",
	}, "hosts.route.open.response")
	routeID := opened["routeId"].(string)
	if routeID == "" {
		t.Fatalf("route open response = %+v", opened)
	}
	hello := `{"type":"hello","clientId":"logical","clientType":"browser","protocolVersion":1}`
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "hosts.route.frame.request", "routeId": routeID, "data": hello, "binary": false,
	})
	readRouted := func(match func(string) bool) string {
		t.Helper()
		for {
			frame := readUntilSessionType(t, ctx, ws, "hosts.route.frame", "")
			if frame["subscriptionId"] != routeID {
				t.Fatalf("route frame = %+v", frame)
			}
			data, _ := frame["data"].(string)
			if match(data) {
				return data
			}
		}
	}
	data := readRouted(func(raw string) bool {
		return strings.Contains(raw, `"status":"server_info"`)
	})
	var serverInfoEnvelope struct {
		Type    string `json:"type"`
		Message struct {
			Type    string `json:"type"`
			Payload struct {
				Status   string         `json:"status"`
				ServerID string         `json:"serverId"`
				Features map[string]any `json:"features"`
			} `json:"payload"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(data), &serverInfoEnvelope); err != nil {
		t.Fatalf("route server_info data = %v", data)
	}
	if serverInfoEnvelope.Message.Type != "status" ||
		serverInfoEnvelope.Message.Payload.Status != "server_info" ||
		serverInfoEnvelope.Message.Payload.ServerID != serverID ||
		serverInfoEnvelope.Message.Payload.Features["connectedHosts"] != true ||
		serverInfoEnvelope.Message.Payload.Features["hostMultiplexing"] != true {
		t.Fatalf("routed server_info = %+v", serverInfoEnvelope)
	}

	// A routed session request reaches B and its response flows back through the route.
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "hosts.route.frame.request", "routeId": routeID, "binary": false,
		"data": `{"type":"session","message":{"type":"fetch_workspaces_request","requestId":"ws_req_1"}}`,
	})
	responseData := readRouted(func(raw string) bool {
		return strings.Contains(raw, `"fetch_workspaces_response"`)
	})
	if !strings.Contains(responseData, `"fetch_workspaces_response"`) ||
		!strings.Contains(responseData, `"ws_req_1"`) {
		t.Fatalf("routed response data = %s", responseData)
	}

	// Closing the route returns the route to the caller and closes the remote channel.
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "hosts.route.close.request", "routeId": routeID,
	})
	closed := readUntilSessionType(t, ctx, ws, "hosts.route.closed", "")
	if closed["subscriptionId"] != routeID || closed["code"] == "" {
		t.Fatalf("route closed = %+v", closed)
	}
	hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.remove.request", "requestId": "route_rm",
		"registrationId": created["registrationId"],
	}, "hosts.remove.response")
}

func TestConnectedHostsObserveChangedAndListPermissions(t *testing.T) {
	a, tsA, addrB := hostTestServer(t, t.TempDir())
	_ = a
	_, _, _ = hostTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(tsA.URL, "http")+"/ws", "observe-owner")
	listPayload := hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.list.request", "requestId": "observe_list", "observe": true,
	}, "hosts.list.response")
	subID, _ := listPayload["subscriptionId"].(string)
	if subID == "" {
		t.Fatalf("observe response missing subscriptionId: %+v", listPayload)
	}
	hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.add.request", "requestId": "observe_add",
		"input": map[string]any{"connection": "tcp://" + addrB},
	}, "hosts.add.response")
	changed := readUntilSessionType(t, ctx, ws, "hosts.changed", "")
	if changed["subscriptionId"] != subID {
		t.Fatalf("hosts.changed = %+v", changed)
	}
	directory := changed["directory"].(map[string]any)
	if len(directory["hosts"].([]any)) != 1 {
		t.Fatalf("changed directory = %+v", directory)
	}
}

func TestConnectedHostsPublishCapabilityErrorWithRetryState(t *testing.T) {
	const id = "destination"
	serverID := "srv_legacy"
	hosts := &connectedHosts{rows: []*storedConnectedHost{{
		RegistrationID: id, ServerID: &serverID, Enabled: true, Status: "connecting", generation: 1,
	}}}
	snapshot := func() map[string]any { return hosts.list()["hosts"].([]map[string]any)[0] }
	checkConnecting := func() {
		t.Helper()
		host := snapshot()
		if host["status"] != "connecting" || host["error"] != nil || host["nextRetryAt"] != nil {
			t.Errorf("connecting host advertised an incomplete or stale retry: %+v", host)
		}
	}

	// A list request can arrive after the handshake but before runLink schedules its retry.
	failure := hosts.handleServerInfo(id, 1, hostLinkServerInfo{ServerID: serverID})
	if failure == nil || !failure.unsupported {
		t.Fatalf("missing capability failure: %v", failure)
	}
	checkConnecting()
	next := formatHostTime(time.Now().Add(time.Minute))
	hosts.setOfflineState(id, 1, failure.code, failure.message, &next)
	host := snapshot()
	detail, _ := host["error"].(map[string]any)
	if host["status"] != "offline" || detail["code"] != "unsupported_capability" || host["nextRetryAt"] != next {
		t.Fatalf("incomplete retry state: %+v", host)
	}
	hosts.setStatusConnecting(id, 1)
	checkConnecting()
}

func TestConnectedHostsNotifyObserversWhenRetryBegins(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const id = "peer"
		hosts := &connectedHosts{rows: []*storedConnectedHost{{
			RegistrationID: id, Enabled: true, Status: "connecting", generation: 2,
		}}}
		next := formatHostTime(time.Now().Add(time.Minute))
		hosts.setOfflineState(id, 2, "host_offline", "Connection interrupted", &next)
		updates := make(chan map[string]any, 3)
		hosts.onChanged = func() { updates <- hosts.list()["hosts"].([]map[string]any)[0] }
		hosts.setStatusConnecting(id, 1)
		synctest.Wait()
		if len(updates) != 0 {
			t.Fatal("a replaced link published a retry")
		}
		hosts.setStatusConnecting(id, 2)
		hosts.setStatusConnecting(id, 2)
		synctest.Wait()
		if len(updates) != 1 {
			t.Fatalf("retry notifications = %d, want one for the transition", len(updates))
		}
		if row := <-updates; row["status"] != "connecting" || row["error"] != nil || row["nextRetryAt"] != nil {
			t.Fatalf("retry still shows stale failure: %+v", row)
		}
	})
}

func TestConnectedHostsUnsupportedCapabilityRetriesUntilUpgraded(t *testing.T) {
	// A minimal legacy daemon that advertises no connected-host capabilities until upgraded.
	var mu sync.Mutex
	upgraded := false
	var connectionCount int
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ctx := r.Context()
		mu.Lock()
		connectionCount++
		currentFeatures := map[string]any(nil)
		if upgraded {
			currentFeatures = map[string]any{"connectedHosts": true, "hostMultiplexing": true}
		}
		mu.Unlock()
		_, raw, err := ws.Read(ctx)
		if err != nil {
			return
		}
		var hello map[string]any
		_ = json.Unmarshal(raw, &hello)
		if hello["type"] != "hello" {
			return
		}
		payload := map[string]any{
			"status": "server_info", "serverId": "srv_legacy", "hostname": "legacy",
			"version": "0.1.0", "features": currentFeatures,
		}
		_ = ws.Write(ctx, websocket.MessageText, mustJSONForTest(map[string]any{
			"type": "session", "message": map[string]any{"type": "status", "payload": payload},
		}))
		for {
			if _, _, err := ws.Read(ctx); err != nil {
				return
			}
		}
	}))
	defer legacy.Close()
	legacyAddr := legacy.Listener.Addr().String()

	_, tsA, _ := hostTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(tsA.URL, "http")+"/ws", "legacy-admin")
	hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.add.request", "requestId": "legacy_add",
		"input": map[string]any{"connection": "tcp://" + legacyAddr},
	}, "hosts.add.response")
	unsupported := waitForHost(t, ctx, ws, 0, func(host map[string]any) bool {
		errObj, _ := host["error"].(map[string]any)
		return errObj != nil && errObj["code"] == "unsupported_capability"
	})
	if unsupported["serverId"] != "srv_legacy" {
		t.Fatalf("legacy host = %+v", unsupported)
	}
	if unsupported["status"] != "offline" || unsupported["nextRetryAt"] == nil {
		t.Fatalf("unsupported capability must schedule retry: %+v", unsupported)
	}
	// Upgrading the destination lets the pending retry bring it online with its guidance cleared.
	mu.Lock()
	upgraded = true
	mu.Unlock()
	online := waitForHost(t, ctx, ws, 0, func(host map[string]any) bool {
		return host["status"] == "online"
	})
	if online["serverId"] != "srv_legacy" || online["error"] != nil || online["nextRetryAt"] != nil {
		t.Fatalf("upgraded host = %+v", online)
	}
	mu.Lock()
	attempts := connectionCount
	mu.Unlock()
	if attempts < 2 {
		t.Fatalf("expected legacy capability retry, connections = %d", attempts)
	}
}

func mustJSONForTest(value any) []byte {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return encoded
}

func TestHostRouteBinaryFrameCodecAndPermissionIntersection(t *testing.T) {
	payload := []byte{0x01, 0x02, 0xfe, 0xff}
	encoded, err := encodeHostRouteFrame("sub_route", payload)
	if err != nil || encoded[0] != hostRouteOpcode {
		t.Fatalf("encode err=%v frame=%x", err, encoded)
	}
	routeID, decoded, ok := decodeHostRouteFrame(encoded)
	if !ok || routeID != "sub_route" || string(decoded) != string(payload) {
		t.Fatalf("decode = %q %x ok=%v", routeID, decoded, ok)
	}
	bad := []byte{0x10, 0, 1, 'a'}
	if _, _, ok := decodeHostRouteFrame(bad); ok {
		t.Fatal("wrong opcode must not decode as a host route")
	}
	ceiling := intersectHostPermissions(
		[]string{"daemon.read", "daemon.manage", "tunnel.manage", "access.manage", "workspace.read", "workspace.write"},
		[]string{"daemon.read", "workspace.read", "workspace.write", "access.manage", "not.a.permission"},
	)
	if len(ceiling) != 4 || ceiling[0] != "daemon.read" || ceiling[1] != "access.manage" || ceiling[2] != "workspace.read" || ceiling[3] != "workspace.write" {
		t.Fatalf("intersected permissions = %+v", ceiling)
	}
	if empty := intersectHostPermissions([]string{"daemon.read"}, []string{}); len(empty) != 0 {
		t.Fatalf("empty ceiling must fail closed: %+v", empty)
	}
}
