package cli

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/server"
)

func TestRunDaemonSetPasswordUsesLiveRPC(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BYSPACE_HOME", home)
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_PASSWORD", "")
	srv, err := server.New(isolatedCLIServerOptions(t, server.Options{HomeDir: home, Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ownerLn, err := server.StartOwnerListener(home)
	if err != nil {
		t.Fatal(err)
	}
	httpSrv := &http.Server{Handler: srv, ConnContext: server.OwnerConnContext}
	go func() { _ = httpSrv.Serve(ownerLn) }()
	t.Cleanup(func() {
		_ = httpSrv.Close()
		_ = ownerLn.Close()
	})
	addr := ownerLn.Endpoint()

	var out bytes.Buffer
	if err := runDaemonSetPassword(
		[]string{"--addr", addr},
		strings.NewReader("live-password-123\nlive-password-123\n"),
		&out,
	); err != nil {
		t.Fatalf("set password: %v", err)
	}
	if !server.VerifyDaemonPassword(srv.Store().DaemonPasswordHash(), "live-password-123") {
		t.Fatal("password set through the CLI did not persist")
	}
	if strings.Contains(out.String(), "restart") {
		t.Fatalf("live password update still asked for a restart: %q", out.String())
	}

	// Mismatched confirmation never reaches the daemon.
	err = runDaemonSetPassword(
		[]string{"--addr", addr},
		strings.NewReader("mismatch-one\nmismatch-two\n"),
		&out,
	)
	if err == nil || !strings.Contains(err.Error(), "do not match") {
		t.Fatalf("mismatched prompt err = %v", err)
	}

	// The home's local credential lets a second CLI invocation clear without re-entering a password.
	out.Reset()
	if err := runDaemonSetPassword(
		[]string{"--addr", addr, "--clear"},
		strings.NewReader(""),
		&out,
	); err != nil {
		t.Fatalf("clear password: %v", err)
	}
	if srv.Store().DaemonPasswordHash() != "" {
		t.Fatal("password was not cleared through the CLI")
	}
}
