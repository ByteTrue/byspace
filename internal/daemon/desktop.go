package daemon

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/ByteTrue/byspace/internal/local"
	"github.com/gorilla/websocket"
)

// The private session endpoint is separate from both the public mux and
// supervisor commands. The user-only pipe authenticates both ends.
func (a *access) listenDesktop() (func() error, error) {
	ln, err := local.ListenDesktop(a.home)
	if err != nil {
		return nil, err
	}
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws" || r.Header.Get("Origin") != "" || r.Header.Get("Byspace-Server") != a.serverID {
			http.Error(w, "Desktop identity mismatch", 403)
			return
		}
		a.upgrade(w, r, true)
	})}
	go srv.Serve(ln)
	return srv.Close, nil
}

func DialDesktop(ctx context.Context, home, serverID string) (*websocket.Conn, error) {
	if serverID == "" {
		return nil, errors.New("Missing desktop server identity")
	}
	d := websocket.Dialer{HandshakeTimeout: 5 * time.Second, NetDialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return local.DialDesktop(ctx, home) }}
	ws, resp, err := d.DialContext(ctx, "ws://byspace.local/ws", http.Header{"Byspace-Server": {serverID}})
	if err != nil && resp != nil {
		resp.Body.Close()
		if resp.StatusCode == 403 {
			return nil, errors.New("Desktop daemon identity mismatch")
		}
	}
	return ws, err
}
