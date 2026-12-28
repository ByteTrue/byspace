package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

func TestDaemonReloadReportsInvalidTrustedProxies(t *testing.T) {
	t.Setenv("BYSPACE_TRUSTED_PROXIES", "")
	d := startLifecycleDaemon(t, "0.21.2")
	if err := d.record(os.Getpid()); err != nil {
		t.Fatal(err)
	}
	if err := store.New(d.home).SaveDaemonConfig(map[string]any{"trustedProxies": 42}); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"daemon", "reload"}, &out, &errOut); code == 0 {
		t.Fatal("reload accepted numeric trustedProxies")
	}
	if !strings.Contains(errOut.String(), "trustedProxies") {
		t.Fatalf("reload diagnostic %q", errOut.String())
	}
}
