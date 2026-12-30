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
	for _, req := range []result{
		{"type": "register_push_token", "token": "ExpoPushToken[muted]", "preferences": result{"enabled": false}},
		{"type": "register_push_token", "token": "ExpoPushToken[private]", "preferences": result{"hidePreviews": true}},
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
