package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
)

func credentialFixture(t *testing.T) (*Server, providerCredential, frameSink, frameSink, string) {
	t.Helper()
	check := providerfixture.InstallSentinels(t)
	t.Cleanup(check)
	srv := newCoordinatedCatalogServer(t)
	cwd, entry := catalogSelectedLauncherConfig(t, "acp")
	if err := srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"work": entry, "peer": entry}}); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	dialOpenSession(t, t.Context(), url, "credential-owner")
	dialSessionWithPermissions(t, t.Context(), url, "credential-reader", []string{"daemon.read"})
	return srv, providerCredential{server: srv, id: "work", base: "acp", env: "BYSPACE_FIXTURE_KEY", required: true}, connectionSinkForClientID(t, srv, "credential-owner"), connectionSinkForClientID(t, srv, "credential-reader"), cwd
}

func assertCredentialAbsent(t *testing.T, view any, values ...string) {
	t.Helper()
	data, err := json.Marshal(view)
	if err != nil {
		t.Fatal("cannot encode view")
	}
	for _, v := range values {
		if bytes.Contains(data, []byte(v)) {
			t.Fatal("protected input reached public data")
		}
	}
}

func TestProviderCredentialOwnerAndReader(t *testing.T) {
	srv, field, owner, reader, _ := credentialFixture(t)
	ctx := t.Context()
	var changed []string
	field.invalidate = func(id string) { changed = append(changed, id) }
	initial, err := field.read(ctx, reader)
	if err != nil || initial.Present {
		t.Fatal("reader missing presence")
	}
	first, second := rand.Text(), rand.Text()
	change := credentialChange{field: "apiKey", expected: initial, value: &first}
	if _, err := field.change(ctx, reader, change); err == nil {
		t.Fatal("read-only client wrote")
	}
	saved, err := field.change(ctx, owner, change)
	if err != nil || !saved.Present {
		t.Fatal("write not acknowledged")
	}
	assertCredentialAbsent(t, saved, first)
	if got, err := field.read(ctx, reader); err != nil || got != saved {
		t.Fatal("clients diverged")
	}
	change.value = &second
	if _, err := field.change(ctx, owner, change); err == nil {
		t.Fatal("accepted stale replacement")
	}
	change.expected = saved
	replaced, err := field.change(ctx, owner, change)
	if err != nil || !replaced.Present || saved.Revision == replaced.Revision {
		t.Fatal("replacement not acknowledged")
	}
	assertCredentialAbsent(t, replaced, first, second)
	if _, err := field.change(ctx, owner, credentialChange{field: "other", expected: replaced, value: &first}); err == nil {
		t.Fatal("undeclared field accepted")
	}
	captured := withRequestSessionContext(ctx, srv.sessionContextForSink(owner))
	srv.SetSinkPermissions(owner, []string{"daemon.read"})
	if _, err := field.change(captured, owner, credentialChange{field: "apiKey", expected: replaced, clear: true}); err == nil {
		t.Fatal("revoked request succeeded")
	}
	if len(changed) != 2 || changed[0] != "work" || changed[1] != "work" {
		t.Fatal("affected the wrong cache entries")
	}
}

// The fixture checks the process input in memory. Only the operation name
// reaches the capture file. The controlled catalog peer owns ACP negotiation.
func TestProviderCredentialProcess(t *testing.T) {
	path := os.Getenv("BYSPACE_CREDENTIAL_CAPTURE")
	if path == "" {
		return
	}
	kind := "launch"
	if slices.Contains(os.Args, "--version") {
		kind = "probe"
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(22)
	}
	_, err = f.WriteString(kind + "\n")
	if f.Close() != nil || err != nil || os.Getenv("BYSPACE_FIXTURE_KEY") != strings.Repeat("fixture", 4) {
		os.Exit(23)
	}
	TestCatalogSelectedLauncherHelper(t)
}

func TestProviderCredentialRequiredAtProcessBoundary(t *testing.T) {
	srv, field, owner, reader, cwd := credentialFixture(t)
	field.invalidate = func(string) {}
	capture := filepath.Join(t.TempDir(), "operations")
	command := []any{os.Args[0], "-test.run=^TestProviderCredentialProcess$", "--", "catalog-profile"}
	field.argv = []string{os.Args[0], "-test.run=^TestProviderCredentialProcess$", "--", "catalog-profile"}
	if err := srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"work": map[string]any{"command": command, "env": map[string]any{"BYSPACE_CREDENTIAL_CAPTURE": capture}}}}); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	state, err := field.read(ctx, reader)
	if err != nil {
		t.Fatal(err)
	}
	srv.declareProviderCredential(field.id, field.base, field.env, true, field.argv)
	run := func(start bool) error {
		cfg := srv.providerLaunchConfig(field.id, srv.providerConfigFor(field.id), cwd)
		return srv.runProviderProcess(cfg, func(launch providers.LaunchConfig) error {
			if !start {
				return providers.CheckLaunchAvailability(ctx, launch)
			}
			session, err := providers.StartProviderSession(launch)
			if err != nil {
				return err
			}
			defer session.Close()
			got, err := session.GetState(ctx)
			if err != nil || got.SessionID != "selected-acp" {
				return errors.New("missing controlled session")
			}
			return nil
		})
	}
	if run(false) == nil || run(true) == nil {
		t.Fatal("missing required setting permitted execution")
	}
	if _, err := os.Stat(capture); !os.IsNotExist(err) {
		t.Fatal("spawned before setup")
	}
	key := strings.Repeat("fixture", 4)
	state, err = field.change(ctx, owner, credentialChange{field: "apiKey", expected: state, value: &key})
	if err != nil {
		t.Fatal(err)
	}
	if run(false) != nil || run(true) != nil {
		t.Fatal("configured process did not receive its setting")
	}
	catalog := srv.probeCatalog(ctx, field.id, srv.providerConfigFor(field.id), cwd)
	if catalog.Error != "" || len(catalog.Models) != 1 || catalog.Models[0].ID != "selected-acp-model" {
		t.Fatal("catalog probe lost the protected launch environment")
	}
	prior := state
	state, err = field.change(ctx, owner, credentialChange{field: "apiKey", expected: state, clear: true})
	if err != nil || state.Present || run(false) == nil || run(true) == nil {
		t.Fatal("clear did not block execution")
	}
	if err := field.withProcess(prior, cwd, func(providers.LaunchConfig) error { t.Fatal("stale setting reached process"); return nil }); err == nil {
		t.Fatal("stale operation accepted")
	}
	if data, err := os.ReadFile(capture); err != nil || string(data) != "probe\nlaunch\nlaunch\n" {
		t.Fatal("unexpected operation count")
	}
	field.required = false
	if err := field.withProcess(state, cwd, func(launch providers.LaunchConfig) error {
		if envValue(launch.Env, field.env) != "" {
			t.Fatal("optional setup restored key")
		}
		return nil
	}); err != nil {
		t.Fatal("optional setup refused")
	}
}

func TestProviderCredentialProjectionNeverMutatesDaemonConfig(t *testing.T) {
	srv, field, _, _, _ := credentialFixture(t)
	value := rand.Text()
	patch := map[string]any{"providers": map[string]any{"work": map[string]any{
		"env":              map[string]any{field.env: value, "KEEP": "yes"},
		"instanceSettings": map[string]any{"apiKey": value, "color": "blue"},
	}}}
	if err := srv.store.SaveDaemonConfig(patch); err != nil {
		t.Fatal(err)
	}
	view, err := srv.loadDaemonConfigView()
	if err != nil {
		t.Fatal(err)
	}
	projected, protected := field.publicConfig(view)
	assertCredentialAbsent(t, projected, value)
	if !protected {
		t.Fatal("ordinary write did not recognize declared fields")
	}
	entry := projected["providers"].(map[string]any)["work"].(map[string]any)
	if entry["env"].(map[string]any)["KEEP"] != "yes" || entry["instanceSettings"].(map[string]any)["color"] != "blue" {
		t.Fatal("unrelated setting removed")
	}
	if view["providers"].(map[string]any)["work"].(map[string]any)["env"].(map[string]any)[field.env] != value {
		t.Fatal("redaction mutated launch config")
	}
	clean := map[string]any{"providers": map[string]any{"work": map[string]any{"label": "rename"}}}
	if _, protected := field.publicConfig(clean); protected {
		t.Fatal("rename blocked")
	}
	if err := srv.store.SaveDaemonConfig(clean); err != nil {
		t.Fatal(err)
	}
	report, _, err := srv.reloadConfigReport()
	if err != nil {
		t.Fatal(err)
	}
	assertCredentialAbsent(t, report, value)
	after, err := srv.loadDaemonConfigView()
	if err != nil {
		t.Fatal(err)
	}
	safe, _ := field.publicConfig(after)
	assertCredentialAbsent(t, safe, value)
	if envValue(srv.providerLaunchConfig("work", srv.providerConfigFor("work"), "").Env, field.env) != value {
		t.Fatal("ordinary settings lost after reload")
	}
}

func TestProviderCredentialOrdinaryConfigResponses(t *testing.T) {
	srv, field, owner, reader, _ := credentialFixture(t)
	srv.declareProviderCredential(field.id, field.base, field.env, true, []string{os.Args[0], "-test.run=^TestCatalogSelectedLauncherHelper$", "--", "catalog-profile"})
	field = srv.providerCredentials[field.id]
	ctx, ws := dialUpdateSession(t, srv)
	before, err := field.read(ctx, reader)
	if err != nil {
		t.Fatal(err)
	}
	value := rand.Text()
	after, err := field.change(ctx, owner, credentialChange{field: "apiKey", expected: before, value: &value})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name     string
		config   map[string]any
		rejected bool
	}{
		{"get", nil, false},
		{"rename", map[string]any{"providers": map[string]any{"work": map[string]any{"label": "Renamed"}}}, false},
		{"invalid", map[string]any{"providers": map[string]any{"work": map[string]any{"command": []any{"fixture", ""}}}}, true},
		{"again", nil, false},
	} {
		op := "daemon.config.get"
		req := map[string]any{"requestId": test.name}
		if test.config != nil {
			op = "daemon.config.set"
			req["config"] = test.config
		}
		req["type"] = op + ".request"
		sendSessionFrame(t, ctx, ws, req)
		response := readUntilSessionType(t, ctx, ws, op+".response", "")
		assertCredentialAbsent(t, response, value)
		message, _ := response["error"].(string)
		if (message != "") != test.rejected || (!test.rejected && response["config"] == nil) {
			t.Fatalf("unexpected %s outcome", test.name)
		}
		report, _, err := srv.reloadConfigReport()
		if err != nil {
			t.Fatal("reload failed")
		}
		assertCredentialAbsent(t, report, value)
		if got, err := field.read(ctx, reader); err != nil || got != after {
			t.Fatal("ordinary config changed private setting")
		}
	}
}

func TestProviderCredentialRPCAndRosterConflict(t *testing.T) {
	srv, field, _, _, _ := credentialFixture(t)
	srv.declareProviderCredential(field.id, field.base, field.env, true, []string{os.Args[0], "-test.run=^TestCatalogSelectedLauncherHelper$", "--", "catalog-profile"})
	legacy, private := rand.Text(), rand.Text()
	if err := srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"work": map[string]any{"env": map[string]any{field.env: legacy}}}}); err != nil {
		t.Fatal("seed")
	}
	ctx, ws := dialUpdateSession(t, srv)
	call := func(id string, config map[string]any, extra map[string]any, reject bool) map[string]any {
		t.Helper()
		op := "daemon.config.get"
		if config != nil {
			op = "daemon.config.set"
			extra["config"] = config
		}
		extra["requestId"] = id
		extra["type"] = op + ".request"
		sendSessionFrame(t, ctx, ws, extra)
		reply := readUntilSessionType(t, ctx, ws, op+".response", "")
		assertCredentialAbsent(t, reply, legacy, private)
		if (reply["error"] != nil) != reject {
			t.Fatalf("unexpected %s result", id)
		}
		return reply["config"].(map[string]any)
	}
	empty := func() map[string]any { return map[string]any{} }
	view := call("read", nil, empty(), false)
	state := view["providerCredentials"].(map[string]any)["work"].(map[string]any)
	delete(state, "required")
	state["kind"] = "set"
	state["field"] = "apiKey"
	state["value"] = private
	op := func() map[string]any { return map[string]any{"providerCredential": state} }
	saved := call("set", empty(), op(), false)
	present := saved["providerCredentials"].(map[string]any)["work"].(map[string]any)
	if present["present"] != true || present["revision"] == state["revision"] {
		t.Fatal("state not acknowledged")
	}
	call("stale", empty(), op(), true)
	call("ordinary", map[string]any{"providers": map[string]any{"work": map[string]any{"env": map[string]any{field.env: private}}}}, empty(), true)
	call("other", map[string]any{"agentProfiles": []any{map[string]any{"id": "other", "name": "peer", "provider": "work"}}}, empty(), false)
	call("stale-roster", map[string]any{"agentProfiles": []any{}}, map[string]any{"previousAgentProfiles": []any{}}, true)
	edit := map[string]any{"providerEdit": map[string]any{"serverId": srv.serverID, "provider": "work", "revision": view["providerRevision"], "kind": "rename", "id": "work"}}
	patch := map[string]any{"providers": map[string]any{"work": map[string]any{"label": "private fixture"}}}
	call("rename", patch, edit, false)
	call("stale-edit", patch, edit, true)
	if envValue(srv.providerLaunchConfig("work", srv.providerConfigFor("work"), "").Env, field.env) != legacy {
		t.Fatal("legacy config changed")
	}
}

func TestProviderCredentialRejectsAmbiguousObjects(t *testing.T) {
	for _, body := range []string{`{"a":false,"a":true}`, `{"a":null}`, `{"A":false}`, `{"a":true,"other":true}`} {
		if _, err := exactObject([]byte(body), "a"); err == nil {
			t.Fatal("accepted malformed field")
		}
	}
}

func TestProviderCredentialReplacementRetiresOnlyItsOwnProbe(t *testing.T) {
	srv, field, writer, _, _ := credentialFixture(t)
	srv.declareProviderCredential(field.id, field.base, field.env, true, []string{os.Args[0], "-test.run=^TestCatalogSelectedLauncherHelper$", "--", "catalog-profile"})
	field = srv.providerCredentials[field.id]
	initial, err := field.read(t.Context(), writer)
	if err != nil {
		t.Fatal("read")
	}
	value := rand.Text()
	saved, err := field.change(t.Context(), writer, credentialChange{field: "apiKey", expected: initial, value: &value})
	if err != nil {
		t.Fatal("set")
	}
	srv.storeProviderCatalog("", catalogFromEntries(append(fixtureProviderCatalog("work", "outdated").entries, fixtureProviderCatalog("peer", "keep").entries...)))
	entered, release := make(chan struct{}), make(chan struct{})
	srv.providerCatalogBuilder = func(ctx context.Context, _ map[string]any, _ string, _ []string) *providerCatalog {
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return fixtureProviderCatalog("work", "late")
	}
	completed := make(chan bool, 1)
	go func() {
		_, ok := srv.rebuildProviderCatalogFor(t.Context(), srv.store.LoadDaemonConfig(), "", []string{"work"})
		completed <- ok
	}()
	awaitCatalogSignal(t, entered)
	next := rand.Text()
	replaced, err := field.change(t.Context(), writer, credentialChange{field: "apiKey", expected: saved, value: &next})
	close(release)
	published := <-completed
	if err != nil || replaced.Revision == saved.Revision || published {
		t.Fatal("late result survived replacement")
	}
	got := catalogValues(srv.cachedProviderCatalog(""))
	if value, visible := got["work"]; !visible || value != "" || len(got) != 2 || got["peer"] != "keep" {
		t.Fatal("wrong observations retained")
	}
}

func TestProviderCredentialCacheRestoresOnlySavedMetadata(t *testing.T) {
	home := t.TempDir()
	writer := newProviderCatalogCacheServer(home)
	_, entry := catalogSelectedLauncherConfig(t, "acp")
	if err := writer.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"work": entry, "peer": entry}}); err != nil {
		t.Fatal(err)
	}
	writer.declareProviderCredential("work", "acp", "BYSPACE_FIXTURE_KEY", true, []string{os.Args[0]})
	prior := catalogFromEntries(append(fixtureProviderCatalog("work", "obsolete-observation").entries, fixtureProviderCatalog("peer", "keep").entries...))
	if !writer.commitProviderCatalog("", 1, prior) {
		t.Fatal("cache commit rejected")
	}
	data, err := os.ReadFile(providerCatalogCachePath(home))
	if err != nil || bytes.Contains(data, []byte("obsolete-observation")) {
		t.Fatal("private observations on disk")
	}
	reader := newProviderCatalogCacheServer(home)
	reader.declareProviderCredential("work", "acp", "BYSPACE_FIXTURE_KEY", true, []string{os.Args[0]})
	cached := reader.cachedProviderCatalog("")
	if cached == nil {
		t.Fatal("missing cache")
	}
	got := catalogValues(cached)
	if value, visible := got["work"]; !visible || value != "" || got["peer"] != "keep" {
		t.Fatal("invalid restored metadata")
	}
}
