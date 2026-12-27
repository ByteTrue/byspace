package server

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
)

func TestProviderCommandConfigRPCRejectsMalformedAndPreservesSavedConfig(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	path := filepath.Join(srv.homeDir, "config.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, ws := dialUpdateSession(t, srv)
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "daemon.config.set.request", "requestId": "invalid-command-301",
		"config": map[string]any{"providers": map[string]any{
			"fixture-301": map[string]any{"extends": "acp", "command": []any{"synthetic-301", "private-argument", ""}},
		}},
	})
	response := readUntilSessionType(t, ctx, ws, "daemon.config.set.response", "")
	message, _ := response["error"].(string)
	if !strings.Contains(message, "providers.fixture-301.command[2]") || strings.Contains(message, "private-argument") {
		t.Fatalf("config error = %q", message)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatalf("rejected config changed the file: %v", err)
	}
}

func TestPersistedInvalidFileBackedProviderListingReportsErrors(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	srv.piSessionDir = t.TempDir()
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"pi":     map[string]any{"command": []any{"synthetic-301", ""}},
		"claude": map[string]any{"command": []any{"synthetic-301", ""}},
	}}); err != nil {
		t.Fatal(err)
	}
	response := availabilityRPC(t, srv, t.Context(), "provider.session.list_recent.request", map[string]any{"providers": []string{"pi", "claude"}, "cwd": t.TempDir()})
	if errors, _ := response["providerErrors"].([]any); len(errors) != 2 {
		t.Fatalf("file-backed listing omitted config failures: %#v", response)
	}
}

func TestPersistedInvalidCatalogBatchesFailLocally(t *testing.T) {
	noAmbient := providerfixture.InstallSentinels(t)
	srv := newCoordinatedCatalogServer(t)
	defer func() { _ = srv.Close(); noAmbient() }()
	invalid := map[string]any{
		"extends": "codex",
		"command": []any{"synthetic-301", "private-argument", ""},
		"models":  []any{map[string]any{"id": "fixed", "label": "Fixed"}},
	}
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{
		"providers": map[string]any{"fixture-301": invalid},
	}); err != nil {
		t.Fatal(err)
	}
	cfg := srv.store.LoadDaemonConfig()
	for _, cwd := range []string{"", t.TempDir()} {
		catalog, committed := srv.rebuildProviderCatalogFor(t.Context(), cfg, cwd, []string{"fixture-301"})
		if !committed || catalog == nil {
			t.Fatalf("invalid config failed to produce its local catalog error: committed=%v catalog=%#v", committed, catalog)
		}
		found := false
		for _, entry := range catalog.entries {
			if entry["provider"] != "fixture-301" {
				continue
			}
			found = true
			message, _ := entry["error"].(string)
			if entry["status"] != "error" || !strings.Contains(message, "providers.fixture-301.command[2]") || strings.Contains(message, "private") {
				t.Fatalf("catalog batch concealed invalid command: %#v", entry)
			}
		}
		if !found {
			t.Fatal("catalog batch omitted invalid provider")
		}
	}
}

func TestPersistedInvalidProviderCommandFailsClosedAcrossConsumers(t *testing.T) {
	noAmbient := providerfixture.InstallSentinels(t)
	srv := newCoordinatedCatalogServer(t)
	defer func() { _ = srv.Close(); noAmbient() }()
	peer, peerLog, _, _ := availabilityFixture(t)
	invalid := map[string]any{"extends": "acp", "command": []any{"synthetic-301", "private-argument", ""}}
	// The store is deliberately lower-level than config RPC validation: this is a
	// file accepted by an earlier build, not a new write through the public API.
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"fixture-301": invalid, "peer-301": peer,
	}}); err != nil {
		t.Fatal(err)
	}
	before := srv.providerConfigFor("fixture-301")
	for _, kind := range []string{"provider.availability.list.request", "daemon.get_status.request"} {
		rows := availabilityRows(t, availabilityRPC(t, srv, t.Context(), kind, nil))
		message, _ := rows["fixture-301"]["error"].(string)
		if rows["fixture-301"]["available"] != false || !strings.Contains(message, "command[2]") {
			t.Fatalf("%s invalid provider = %#v", kind, rows["fixture-301"])
		}
		if rows["peer-301"]["available"] != true {
			t.Fatalf("%s blocked valid peer = %#v", kind, rows["peer-301"])
		}
	}
	catalog := srv.discoveredProviderCatalog(t.Context(), "fixture-301", t.TempDir())
	if !strings.Contains(catalog.Error, "command[2]") {
		t.Fatalf("catalog = %#v", catalog)
	}
	if _, err := srv.listNativeProviderSessions(t.Context(), "fixture-301", t.TempDir(), 5); err == nil || !strings.Contains(err.Error(), "command[2]") {
		t.Fatalf("listing error = %v", err)
	}
	response := availabilityRPC(t, srv, t.Context(), "provider.session.list_recent.request", map[string]any{"providers": []string{"fixture-301"}, "cwd": t.TempDir()})
	if errors, _ := response["providerErrors"].([]any); len(errors) != 1 {
		t.Fatalf("listing omitted targeted failure: %#v", response)
	}
	draft := availabilityRPC(t, srv, t.Context(), "agent.commands.list.request", map[string]any{"draftConfig": map[string]any{"provider": "fixture-301", "model": "default", "cwd": t.TempDir()}})
	if message, _ := draft["error"].(string); !strings.Contains(message, "command[2]") {
		t.Fatalf("draft did not report the invalid command: %#v", draft)
	}
	importSink := &recordingSink{}
	srv.handleImportAgent(t.Context(), importSink, request(t, map[string]any{"providerId": "fixture-301", "providerHandleId": "synthetic-session-301"}))
	importResponse := responsePayload(t, importSink)
	if message, _ := importResponse["error"].(string); !strings.Contains(message, "command[2]") {
		t.Fatalf("import did not report the invalid command: %#v", importResponse)
	}
	if !reflect.DeepEqual(before, srv.providerConfigFor("fixture-301")) {
		t.Fatal("consumer discarded the invalid config instead of preserving it for repair")
	}
	if availabilityInvocations(t, peerLog) != 1 {
		t.Fatal("valid peer availability did not use its own cached launcher")
	}
	_, _, _, err := providers.ProviderCommandForLaunch(providers.LaunchConfig{Provider: "fixture-301", ProviderConfig: before})
	if err == nil {
		t.Fatal("persisted invalid command resolved to a launcher")
	}
}
