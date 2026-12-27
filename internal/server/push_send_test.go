package server

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"github.com/ByteTrue/byspace/internal/home"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/push/pushtest"
	"github.com/ByteTrue/byspace/internal/store"
)

func pushServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	keys, err := home.LoadOrCreateVAPIDKeys(dir)
	if err != nil {
		t.Fatal(err)
	}
	return &Server{homeDir: dir, serverID: "test-host", vapidKeys: keys}
}

type testBrowser struct {
	key   *ecdh.PrivateKey
	auth  []byte
	token string
}

func subscribeBrowser(t *testing.T, url string) testBrowser {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	if _, err := rand.Read(auth); err != nil {
		t.Fatal(err)
	}
	token, err := json.Marshal(map[string]any{"endpoint": url, "keys": map[string]any{"p256dh": base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()), "auth": base64.RawURLEncoding.EncodeToString(auth)}})
	if err != nil {
		t.Fatal(err)
	}
	return testBrowser{key, auth, string(token)}
}
func (b testBrowser) register(t *testing.T, s *Server, enabled, hidden bool, events ...string) {
	t.Helper()
	filters := map[string]bool{"agentPermission": false, "agentError": false, "agentFinished": false, "terminalNeedsInput": false, "terminalFinished": false}
	for _, event := range events {
		filters[event] = true
	}
	raw, _ := json.Marshal(map[string]any{"type": "push.register.request", "requestId": "register", "token": b.token, "locale": "zh-CN", "preferences": map[string]any{"enabled": enabled, "hidePreviews": hidden, "events": filters}})
	var ack bool
	s.handleSessionMessage(t.Context(), &recordingSink{onText: func(message string) {
		ack = strings.Contains(message, `"type":"push.register.response"`) && strings.Contains(message, `"error":null`)
	}}, raw)
	if !ack {
		t.Fatal("registration was not acknowledged")
	}
}

func TestPushFiltersAndRedactsBeforeDelivery(t *testing.T) {
	s := pushServer(t)
	type delivery struct {
		path, encoding, auth string
		body                 []byte
	}
	deliveries := make(chan delivery, 16)
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		deliveries <- delivery{r.URL.Path, r.Header.Get("Content-Encoding"), r.Header.Get("Authorization"), body}
		w.WriteHeader(http.StatusCreated)
	}))
	defer receiver.Close()
	s.pushHTTPClient = receiver.Client()
	browsers := map[string]testBrowser{}
	for _, path := range []string{"/open", "/hidden", "/off", "/terminal"} {
		browsers[path] = subscribeBrowser(t, receiver.URL+path)
	}
	browsers["/open"].register(t, s, true, false, "agentError")
	browsers["/hidden"].register(t, s, true, true, "agentError", "terminalNeedsInput")
	browsers["/off"].register(t, s, false, false, "agentError")
	browsers["/terminal"].register(t, s, true, false, "terminalNeedsInput")
	title := "\x1b[31mprivate\x1b[0m <b>work</b>"
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	rec := store.AgentRecord{ID: "agt", WorkspaceID: "w", Title: &title}
	s.broadcastAgentAttention(rec, "error", stamp)
	s.broadcastAgentAttention(rec, "error", stamp)
	s.broadcastAgentAttention(rec, "finished", stamp)
	s.bgWg.Wait()
	verify := func(idKey, id, visible string) {
		t.Helper()
		if len(deliveries) != 2 {
			t.Fatalf("got %d deliveries, want only two eligible browsers", len(deliveries))
		}
		seen := map[string]bool{}
		for range 2 {
			d := <-deliveries
			if d.encoding != "aes128gcm" || !strings.HasPrefix(d.auth, "vapid t=") || strings.Contains(string(d.body), "private") {
				t.Fatal("not encrypted Web Push")
			}
			b := browsers[d.path]
			body := pushtest.Receive(t, b.key, b.auth, d.body)
			var payload map[string]any
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Fatal(err)
			}
			if payload["serverId"] != s.serverID || payload[idKey] != id || payload["timestamp"] != stamp {
				t.Fatalf("missing route or identity: %s", body)
			}
			if d.path == "/hidden" {
				if strings.Contains(string(body), "private") || payload["title"] != "BySpace" || payload["body"] != "打开 BySpace 查看更新。" {
					t.Fatalf("unredacted: %s", body)
				}
			} else if d.path != visible || payload["body"] != "private work" {
				t.Fatalf("unexpected %s: %s", d.path, body)
			}
			seen[d.path] = true
		}
		if !seen[visible] || !seen["/hidden"] {
			t.Fatalf("incorrect destinations: %v", seen)
		}
	}
	verify("agentId", "agt", "/open")
	s.sendPush(t.Context(), pushEvent{TerminalID: "term", Reason: "needs_input", Timestamp: stamp, Preview: title})
	verify("terminalId", "term", "/terminal")
}

func TestPushRejectsStaleRemovalAndFailedPreferenceUpdates(t *testing.T) {
	s := pushServer(t)
	const endpoint = "https://push.example.invalid/device"
	first := subscribeBrowser(t, endpoint)
	first.register(t, s, true, false, "agentError")
	old := s.pushDevices(time.Now())[endpoint]
	replacement := subscribeBrowser(t, endpoint)
	replacement.register(t, s, true, true, "agentPermission")
	if err := s.updatePushDevice(old, true); err != nil {
		t.Fatal(err)
	}
	current := s.pushDevices(time.Now())[endpoint]
	if current.Token != replacement.token {
		t.Fatal("late 410 removed the replacement")
	}
	current.Preferences.HidePreviews = nil
	if err := s.updatePushDevice(current, false); err == nil || len(s.pushDevices(time.Now())) != 0 {
		t.Fatal("failed update continued using earlier preferences")
	}
	replacement.register(t, s, true, false, "agentError")
	if len(s.pushDevices(time.Now())) != 1 {
		t.Fatal("successful retry did not resume delivery")
	}
	raw, _ := json.Marshal(map[string]any{"type": "push.unregister.request", "requestId": "unregister", "token": replacement.token})
	sink := &recordingSink{}
	s.handleSessionMessage(t.Context(), sink, raw)
	responses := notificationFrames(t, sink, "push.unregister.response")
	if len(responses) != 1 || responses[0]["error"] != nil || len(s.pushDevices(time.Now())) != 0 {
		t.Fatal("revocation failed")
	}
}

func TestPushLeaseRefreshAndPrune(t *testing.T) {
	s := pushServer(t)
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusGone) }))
	defer receiver.Close()
	s.pushHTTPClient = receiver.Client()
	browser := subscribeBrowser(t, receiver.URL+"/gone")
	browser.register(t, s, true, false, "agentPermission")
	browser.register(t, s, true, true, "agentPermission")
	if len(s.pushDevices(time.Now())) != 1 || len(s.pushDevices(time.Now().Add(49*time.Hour))) != 0 {
		t.Fatal("duplicate or expired device")
	}
	s.sendPush(context.Background(), pushEvent{AgentID: "a", Reason: "permission", Timestamp: time.Now().UTC().Format(time.RFC3339Nano)})
	if len(s.pushDevices(time.Now())) != 0 {
		t.Fatal("gone subscription was not pruned")
	}
}
