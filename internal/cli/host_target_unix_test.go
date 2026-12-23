//go:build !windows

package cli

import (
	"context"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/server"
)

func TestCLIDialsSSHHostTarget(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", "")
	t.Setenv("BYSPACE_PASSWORD", "ssh-cli-secret")
	dest, err := server.New(isolatedCLIServerOptions(t, server.Options{HomeDir: t.TempDir(), Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dest.Close() })
	ts := httptest.NewServer(dest)
	t.Cleanup(ts.Close)
	t.Setenv("BYSPACE_PASSWORD", "")

	binDir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nexport BYSPACE_FAKE_SSH_HELPER=1\nexec \"" + exe + "\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(binDir, "ssh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	addr := strings.TrimPrefix(ts.URL, "http://")
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, "ssh://deploy@127.0.0.1:2222?daemonPort="+port+"&password=ssh-cli-secret")
	if err != nil {
		t.Fatalf("dial ssh target: %v", err)
	}
	info := serverInfoFor(ws)
	_ = ws.CloseNow()
	if info == nil || info["serverId"] != dest.ServerID() {
		t.Fatalf("ssh target server_info = %#v", info)
	}
}
