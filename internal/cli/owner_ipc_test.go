package cli

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/server"
)

func TestCLIReachesPasswordProtectedDaemonOverOwnerIPC(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_PASSWORD", "{{SECRET_drq36fpy}}")
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", "")
	t.Setenv("BYSPACE_HOST", "")
	t.Setenv("BYSPACE_LISTEN", "")
	homeDir := t.TempDir()
	t.Setenv("BYSPACE_HOME", homeDir)
	srv, err := server.New(isolatedCLIServerOptions(t, server.Options{HomeDir: homeDir, Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ownerLn, err := server.StartOwnerListener(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	httpSrv := &http.Server{Handler: srv, ConnContext: server.OwnerConnContext}
	go func() { _ = httpSrv.Serve(ownerLn) }()
	t.Cleanup(func() {
		_ = httpSrv.Close()
		_ = ownerLn.Close()
	})
	discardListen := "127.0.0.1:1"
	if err := daemon.WritePIDLock(homeDir, daemon.PIDLockInfo{
		PID:           999_999,
		Listen:        &discardListen,
		OwnerEndpoint: ownerLn.Endpoint(),
		ServerID:      srv.ServerID(),
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { daemon.RemovePID(homeDir, 0) })

	if status, err := probeRecordedDaemon("", homeDir); err != nil || status.ServerID != srv.ServerID() {
		t.Fatalf("health over owner IPC = %+v, %v", status, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, "")
	if err != nil {
		t.Fatalf("dialDaemonWS over owner IPC: %v", err)
	}
	defer ws.CloseNow()
	info := serverInfoFor(ws)
	if info == nil || info["passwordConfigured"] != true || info["localCredentialAuth"] != true {
		t.Fatalf("owner IPC server_info = %#v", info)
	}
}
