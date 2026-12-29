//go:build js && wasm

package main

import (
	"context"
	"syscall/js"
	"testing"

	"github.com/syumai/workers-go/exp/cloudflare/durableobjects"
	cfws "github.com/syumai/workers-go/exp/cloudflare/websocket"

	"github.com/ByteTrue/byspace/internal/relay"
)

// From the repository root run
// NODE_OPTIONS="--require=$PWD/workers/relay/testdata/runtime.cjs" GOMAXPROCS=1 GOOS=js GOARCH=wasm go test -exec="$(go env GOROOT)/lib/wasm/go_js_wasm_exec" ./workers/relay
func TestDepartureFaults(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, fault               string
		overflow, sibling, retain bool
	}{
		{"admission", "server-control", false, false, false},
		{"control close", "server-control", false, false, false},
		{"data close", "server:a", false, false, false},
		{"overflow", "server-control", true, false, false},
		{"unknown clients", "client:a", false, false, true},
		{"live sibling", "server-control", true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := js.Global().Call("newTestRegistry")
			r := &room{state: durableobjects.DurableObjectStateFromJS(registry), frames: relay.NewFrameBuffer()}
			socket := func(role, id string) *cfws.HibernatingConn {
				return cfws.HibernatingConnFromJS(registry.Call("socket", role, id))
			}
			send := func(s *cfws.HibernatingConn) {
				t.Helper()
				if err := r.WebSocketMessage(ctx, s, cfws.TextMessage, []byte("frame")); err != nil {
					t.Fatal(err)
				}
			}
			a := socket("client", "a")
			if tc.sibling {
				socket("client", "a")
			}
			send(a)
			role, id := "server", ""
			switch tc.fault {
			case "server:a":
				id = "a"
			case "client:a":
				role, id = "client", "a"
			}
			broken := socket(role, id).JSValue()
			broken.Set("readyState", 2)
			broken.Set("value", "")
			if tc.overflow {
				for i := 1; i <= 200; i++ {
					send(a)
				}
				if code := a.JSValue().Get("code"); code.Type() != js.TypeNumber || code.Int() != 1013 {
					t.Fatalf("overflow close = %v", code)
				}
			}
			if tc.name == "admission" {
				// A previously unreadable close left a queue but no live socket.
				view := &roomView{room: r}
				client, ok := view.activeConnection(a.JSValue())
				if !ok || !writeAttachment(a.JSValue(), client, true) {
					t.Fatal("cannot retire client")
				}
				view.beforeRegister(client)
				if !view.failed {
					t.Fatal("admission ignored unavailable control")
				}
			} else {
				r.WebSocketClose(ctx, a, 1000, "", true)
			}
			// Attach directly to the buffer so admission-time cleanup cannot mask a leaked queue.
			dst := socket("server", "a")
			view := &roomView{room: r}
			route, ok := view.activeConnection(dst.JSValue())
			if !ok {
				t.Fatal("bad destination")
			}
			relay.Router{}.Connected(ctx, view, r.frames, &wsPeer{conn: dst, route: route, view: view}, route)
			want := 0
			if tc.retain {
				want = 1
				if tc.overflow {
					want = 200
				}
			}
			if got := dst.JSValue().Get("sent").Length(); got != want {
				t.Errorf("retained %d, want %d", got, want)
			}
			b, peer := socket("client", "b"), socket("server", "b")
			send(b)
			if peer.JSValue().Get("sent").Length() != 1 {
				t.Errorf("healthy B failed, close=%v", b.JSValue().Get("code"))
			}
		})
	}
}
