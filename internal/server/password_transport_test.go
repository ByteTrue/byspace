package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/store"
)

func TestPasswordSourceAcrossTransports(t *testing.T) {
	t.Setenv("BYSPACE_TRUSTED_PROXIES", "")
	t.Setenv("BYSPACE_PASSWORD", "")
	t.Setenv("BYSPACE_RELAY_ENDPOINT", "")
	home := t.TempDir()
	if err := store.New(home).SaveDaemonConfig(map[string]any{"trustedProxies": []string{"127.0.0.1"}}); err != nil {
		t.Fatal(err)
	}
	srv := newFactoryTestServer(t, home)
	var elapsed atomic.Int64
	srv.passwords.reloadFromPersisted("fixture")
	srv.passwords.comparePassword = func(candidate, _ string) bool { return candidate == "accepted" }
	srv.passwords.limiter = newPasswordAttemptLimiter(passwordLimiterOptions{
		freeFailures: passwordIntPtr(0),
		now:          func() int64 { return 10000 + elapsed.Load() },
		sleep:        func(ms int64) { elapsed.Add(ms) },
	})
	checkRetry := func(peer, forwarded string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://localhost/api/status", nil)
		req.RemoteAddr = peer
		req.Header.Set("Authorization", "Bearer fixture")
		if forwarded != "" {
			req.Header.Set("X-Forwarded-For", forwarded)
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status=%d", w.Code)
		}
	}
	checkRetry("127.0.0.1:8000", "127.0.0.2")
	checkRetry("127.0.0.1:8001", "127.0.0.3")
	if elapsed := elapsed.Load(); elapsed != 0 {
		t.Fatalf("second source waited %dms", elapsed)
	}
	checkRetry("[::ffff:127.0.0.2]:8002", "")
	if elapsed := elapsed.Load(); elapsed != 500 {
		t.Fatalf("same source waited %dms", elapsed)
	}

	// Seed the relay's independent cooldown. The direct source owes 1000ms.
	srv.passwords.verifyFrom("relay", "fixture")
	conn, shared, cleanup := relaySession(t, srv)
	defer cleanup()
	writeEncrypted(t, conn, shared, helloFrameWithPassword("relay-fixture", "accepted"))
	if info := readEncrypted(t, conn, shared); !strings.Contains(info, "server_info") {
		t.Fatal("relay was not admitted")
	}
	if elapsed.Load() != 1000 {
		t.Fatal("relay did not use its own 500ms delay")
	}

	ts := httptest.NewServer(srv)
	defer ts.Close()
	login := func(forwarded string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		headers := http.Header{}
		if forwarded != "" {
			headers.Set("X-Forwarded-For", forwarded)
		}
		ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", &websocket.DialOptions{HTTPHeader: headers})
		if err != nil {
			t.Fatal(err)
		}
		defer ws.CloseNow()
		frame := helloFrameWithPassword("ws-fixture", "accepted")
		if err := ws.Write(ctx, websocket.MessageText, []byte(frame)); err != nil {
			t.Fatal(err)
		}
		readUntilSessionType(t, ctx, ws, "status", "server_info")
	}
	login("127.0.0.2")
	if elapsed := elapsed.Load(); elapsed != 1500 {
		t.Fatalf("proxied socket elapsed %dms", elapsed)
	}
	checkRetry("127.0.0.1:8003", "")
	login("")
	if elapsed := elapsed.Load(); elapsed != 2000 {
		t.Fatalf("direct socket elapsed %dms", elapsed)
	}
}

func TestPasswordSourceProxyPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, env, want string
		config          map[string]any
	}{
		{name: "default loopback", want: "ip:127.0.0.3"},
		{name: "direct", config: map[string]any{"trustedProxies": []any{}}, want: "ip:127.0.0.1"},
		{name: "nearest client", config: map[string]any{"trustedProxies": []any{"127.0.0.1"}}, want: "ip:127.0.0.2"},
		{name: "configured network", env: "127.0.0.0/8", config: map[string]any{"trustedProxies": []any{}}, want: "ip:127.0.0.3"},
		{name: "disabled", env: "false", want: "ip:127.0.0.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("BYSPACE_TRUSTED_PROXIES", tc.env)
			srv := &Server{passwordProxies: passwordProxies(tc.config)}
			req := httptest.NewRequest(http.MethodGet, "http://localhost/api/status", nil)
			req.RemoteAddr = "127.0.0.1:8001"
			req.Header.Add("X-Forwarded-For", "127.0.0.3")
			req.Header.Add("X-Forwarded-For", "127.0.0.2")
			if got := srv.requestPasswordSource(req); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
