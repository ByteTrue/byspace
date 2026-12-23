package server

import (
	"path/filepath"
	"testing"
)

// newTunnelTestServer builds an isolated server for provider fixture isolation tests.
func newTunnelTestServer(t *testing.T, tunnelsEnabled bool) *Server {
	t.Helper()
	return newTunnelTestServerWithPi(t, tunnelsEnabled, writeFaithfulFakePi(t))
}

// The create-path tests need a scripted Pi; pure fixture tests can pass no command.
func newTunnelTestServerWithPi(t *testing.T, tunnelsEnabled bool, piCommand string) *Server {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	deviceDir := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(deviceDir, "home"), Version: "test", PiCommand: piCommand}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if tunnelsEnabled {
		srv.store.SaveDaemonConfig(map[string]any{"tunnel": map[string]any{"enabled": true}})
	}
	return srv
}
