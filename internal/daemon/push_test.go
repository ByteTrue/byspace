package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/crypto/bcrypt"
)

func TestTerminalPreviewRenewal(t *testing.T) {
	a, err := openAccess(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Close()
	a.data.Accounts = []account{{ID: "owner", Permissions: []string{"workspace.read"}}}
	a.password = "fixture"
	p := &peer{account: "owner", id: "mobile"}
	token := "ExpoPushToken[terminal]"
	event := result{"reason": "needs_input", "title": "Terminal needs input", "serverId": "s", "workspaceId": "w", "terminalId": "t", "cwd": "private directory", "body": "private name"}
	for _, step := range []struct {
		prefs  string
		hidden bool
	}{{`{"hidePreviews":true}`, true}, {`{"events":{"terminalNeedsInput":true}}`, true}, {`{"hidePreviews":false}`, false}, {"null", false}} {
		req := AccessRequest{Token: token}
		if err := json.Unmarshal([]byte(step.prefs), &req.Preferences); err != nil {
			t.Fatal(err)
		}
		a.registerPhone(p, req)
		var raw []byte
		if err := a.db.QueryRow("SELECT preferences FROM phones WHERE token=?", token).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var prefs *pushPreferences
		if err := json.Unmarshal(raw, &prefs); err != nil {
			t.Fatal(err)
		}
		m := prefs.message(token, event)
		data := object(m["data"])
		if data["terminalId"] != "t" || data["workspaceId"] != "w" || data["serverId"] != "s" {
			t.Fatal(m)
		}
		if step.hidden {
			if m["body"] != "Open BySpace to view." || len(data) != 3 {
				t.Fatal(m)
			}
		} else if m["body"] != event["body"] || data["cwd"] != event["cwd"] {
			t.Fatal(m)
		}
	}
}

// Only synthetic tokens and a loopback receiver are used. Exercise the
// session protocol across a real disconnect and database reopen.
func TestMobileOfflineDelivery(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	hash, _ := bcrypt.GenerateFromPassword([]byte("isolated"), bcrypt.MinCost)
	open := func() *access {
		a, err := openAccess(home)
		if err != nil {
			t.Fatal(err)
		}
		a.peers = map[*peer]bool{}
		a.serverID = "fixture"
		a.password = string(hash)
		return a
	}
	a := open()
	ws := httptest.NewServer(http.HandlerFunc(a.connect))
	defer ws.Close()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ws.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	c.WriteJSON(result{"type": "hello", "protocolVersion": 1, "clientType": "mobile", "clientId": "test", "auth": result{"kind": "password", "password": "isolated"}})
	var msg result
	if err = c.ReadJSON(&msg); err != nil {
		t.Fatal(err)
	}
	if object(object(object(msg["message"])["payload"])["features"])["pushNotificationHidePreviews"] != true {
		t.Error("mobile client cannot register hidePreviews")
	}
	for _, req := range []result{
		{"type": "register_push_token", "token": "ExpoPushToken[muted]", "preferences": result{"enabled": false}},
		{"type": "register_push_token", "token": "ExpoPushToken[private]", "preferences": result{"hidePreviews": true}},
		// Old clients renew without some or all preferences.
		{"type": "register_push_token", "token": "ExpoPushToken[private]", "preferences": result{"enabled": true}},
		{"type": "register_push_token", "token": "ExpoPushToken[private]"},
		{"type": "register_push_token", "token": "ExpoPushToken[muted]"},
		{"type": "ping", "requestId": "ready"},
	} {
		if err = c.WriteJSON(result{"type": "session", "message": req}); err != nil {
			t.Fatal(err)
		}
	}
	if err = c.ReadJSON(&msg); err != nil || object(msg["message"])["type"] != "pong" {
		t.Fatal(err, msg)
	}
	c.Close()
	ws.Close()
	a.db.Close()

	delivered := make(chan result, 10)
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var batch []result
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&batch) != nil {
			t.Error("invalid delivery")
		}
		for _, item := range batch {
			delivered <- item
		}
		w.Write([]byte(`{"data":[{"status":"ok"}]}`))
	}))
	defer sink.Close()
	a = open()
	defer a.db.Close()
	stop := a.startPush(t.Context(), sink.URL)
	event := result{"id": "agent", "workspaceId": "hidden", "attentionReason": "permission", "pendingPermissions": []result{{"title": "private details"}}}
	a.mu.Lock()
	a.agentAttention(event)
	a.mu.Unlock()
	select {
	case got := <-delivered:
		data := object(got["data"])
		if got["to"] != "ExpoPushToken[private]" || got["body"] != "Open BySpace to view." || len(data) != 2 || data["serverId"] != "fixture" || data["agentId"] != "agent" || got["priority"] != "high" {
			t.Error(got)
		}
	case <-time.After(5 * time.Second):
		t.Error("no alert")
	}
	a.mu.Lock()
	a.replacePassword("", nil)
	a.agentAttention(event)
	a.mu.Unlock()
	stop()
	if len(delivered) != 0 {
		t.Fatal("muted or revoked recipient received a notification")
	}
}
