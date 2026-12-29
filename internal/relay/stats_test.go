package relay

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestServerStatsTracksConnectionsAndBytes(t *testing.T) {
	processed := make(chan struct{}, 1)
	srv := NewServer(Options{ObserveFrame: func(conn Connection) {
		if conn.Role() == "client" {
			processed <- struct{}{}
		}
	}})
	httpSrv := httptest.NewServer(srv)
	defer httpSrv.Close()
	metricsSrv := httptest.NewServer(srv.StatsHandler())
	defer metricsSrv.Close()

	wsBase := "ws" + strings.TrimPrefix(httpSrv.URL, "http") + "/ws?serverId=srv-stats&v=2"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	serverWS, _, err := websocket.Dial(ctx, wsBase+"&role=server", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer serverWS.CloseNow()
	clientWS, _, err := websocket.Dial(ctx, wsBase+"&role=client", nil)
	if err != nil {
		t.Fatal(err)
	}

	defer clientWS.CloseNow()

	// Drain the server control frame emitted on client connect so bytesOut is observed.
	if _, _, err := serverWS.Read(ctx); err != nil {
		t.Fatal(err)
	}

	const payload = "ping-stats"
	if err := clientWS.Write(ctx, websocket.MessageText, []byte(payload)); err != nil {
		t.Fatal(err)
	}
	// The relay reports frame receipt after updating the input counters.
	select {
	case <-processed:
	case <-ctx.Done():
		t.Fatalf("relay did not process the client frame: %v", ctx.Err())
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, metricsSrv.URL+"/metrics", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var stats StatsSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&stats); err != nil {
		t.Fatal(err)
	}
	if stats.ActiveConns != 2 || stats.ActiveRooms != 1 {
		t.Fatalf("active counts = %+v, want conns=2 rooms=1", stats)
	}
	if stats.FramesIn < 1 || stats.BytesIn < int64(len(payload)) || stats.BytesOut < 1 {
		t.Fatalf("traffic counters = %+v, want framesIn>=1 bytesIn>=%d bytesOut>=1", stats, len(payload))
	}

	_ = clientWS.Close(websocket.StatusNormalClosure, "")
	_ = serverWS.Close(websocket.StatusNormalClosure, "")
	deadline := time.Now().Add(2 * time.Second)
	for srv.Stats().ActiveConns != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := srv.Stats().ActiveConns; got != 0 {
		t.Fatalf("activeConns after close = %d, want 0", got)
	}
}
