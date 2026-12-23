package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDaemonDiagnosticsReportIncludesContextAndRedactsSecrets(t *testing.T) {
	homeDir := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: homeDir, Version: "1.2.3", PiCommand: writeFaithfulFakePi(t)}))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	srv.store.SaveDaemonConfig(map[string]any{
		"relay": map[string]any{
			"enabled":        true,
			"endpoint":       "relay.secret.test:443",
			"useTls":         true,
			"publicEndpoint": "relay.secret.test:443",
			"publicUseTls":   true,
		},
	})
	srv.relay.mu.Lock()
	srv.relay.config = relayConfigFromStore(srv.store.LoadDaemonConfig())
	srv.relay.mu.Unlock()
	routeID := "rt-" + strings.Repeat("a", 52)
	preimage := "preimage.v1." + strings.Repeat("A", 43)
	logPath := filepath.Join(homeDir, "daemon.log")
	if err := os.WriteFile(logPath, []byte(strings.Join([]string{
		"first line",
		"relay.secret.test:443 token=super-secret byspace://pairing-secret",
		"https://app.example/#offer=secretOfferPayloadWithInvite",
		"relay://relay.secret.test:443/srv_1?invite=byspace_inv_secret&route=" + routeID,
		"routeSecret=json-route-secret grant.v1." + strings.Repeat("B", 43),
		preimage,
	}, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", "/opt/byspace-test/bin:/usr/bin")
	t.Setenv("SHELL", "/bin/byspace-test-shell")

	report := srv.buildDaemonDiagnosticsReport()
	for _, want := range []string{
		"BySpace diagnostics",
		"Server ID: " + srv.ServerID(),
		"Daemon version: 1.2.3",
		"PATH: /opt/byspace-test/bin:/usr/bin",
		"Shell: SHELL=/bin/byspace-test-shell",
		"Daemon log tail",
		"first line",
		"Relay enabled: true",
	} {
		if !strings.Contains(report, want) {
			t.Fatalf("diagnostic report missing %q:\n%s", want, report)
		}
	}
	for _, secret := range []string{
		"relay.secret.test:443",
		"super-secret",
		"pairing-secret",
		"secretOfferPayloadWithInvite",
		"byspace_inv_secret",
		routeID,
		"json-route-secret",
		preimage,
		"grant.v1." + strings.Repeat("B", 43),
	} {
		if strings.Contains(report, secret) {
			t.Fatalf("diagnostic report leaked %q:\n%s", secret, report)
		}
	}

	features, _ := srv.buildServerInfoPayload()["features"].(map[string]any)
	if features["daemonDiagnostics"] != true {
		t.Fatalf("server_info daemonDiagnostics feature = %#v", features["daemonDiagnostics"])
	}
}
