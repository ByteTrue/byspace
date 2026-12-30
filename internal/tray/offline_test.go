package tray

import (
	"errors"
	"os"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil"
)

func TestMain(m *testing.M) {
	testutil.Offline()
	restore := testutil.IsolateProcessEnv()
	code := m.Run()
	restore()
	os.Exit(code)
}

func TestTrayDaemonRefusesExternal(t *testing.T) {
	client := daemonConnection{addr: func() string { return "192.0.2.1:99999" }}
	if _, err := client.dial(t.Context()); !errors.Is(err, testutil.ErrOffline) {
		t.Fatalf("tray bypassed offline boundary: %v", err)
	}
}
