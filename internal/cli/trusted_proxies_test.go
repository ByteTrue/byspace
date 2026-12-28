package cli

import (
	"bytes"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/server"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestDaemonReloadReportsInvalidTrustedProxies(t *testing.T) {
	t.Setenv("BYSPACE_TRUSTED_PROXIES", "")
	t.Setenv("BYSPACE_PASSWORD", "")
	t.Setenv("BYSPACE_RELAY_ENDPOINT", "")
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	home := daemonHome(t)
	t.Setenv("BYSPACE_HOME", home)
	srv, err := server.New(isolatedCLIServerOptions(t, server.Options{HomeDir: home, Version: "0.21.2"}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	host := httptest.NewServer(srv)
	defer host.Close()
	addr := strings.TrimPrefix(host.URL, "http://")
	t.Setenv("BYSPACE_HOST", addr)
	if err := store.New(home).SaveDaemonConfig(map[string]any{"trustedProxies": 42}); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"daemon", "reload", "--addr", addr}, &out, &errOut); code == 0 {
		t.Fatal("reload accepted numeric trustedProxies")
	}
	if !strings.Contains(errOut.String(), "trustedProxies") {
		t.Fatalf("reload diagnostic %q", errOut.String())
	}
}
