package server

import (
	"context"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func availabilityInvocations(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), "version\n")
}
func waitAvailabilityLaunch(t *testing.T, path string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for availabilityInvocations(t, path) == 0 {
		select {
		case <-deadline:
			t.Fatal("version fixture did not start")
		case <-time.After(time.Millisecond):
		}
	}
}
func configureAvailability(t *testing.T, srv *Server, configs map[string]any) {
	t.Helper()
	entries := providersFromConfig(srv.store.LoadDaemonConfig())
	for id, cfg := range configs {
		entries[id] = cfg
	}
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": entries}); err != nil {
		t.Fatal(err)
	}
}

func TestPublicProviderAvailabilityRefreshIsTargeted(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	first, firstLog, _, _ := availabilityFixture(t)
	second, secondLog, _, _ := availabilityFixture(t)
	configureAvailability(t, srv, map[string]any{"first": first, "second": second})
	availabilityRPC(t, srv, t.Context(), "provider.availability.list.request", nil)
	// A disabled target lets this exercise the real refresh RPC without asking for
	// model discovery. Restoring the identical launch tests invalidation, not key drift.
	disabled := map[string]any{}
	for key, value := range first {
		disabled[key] = value
	}
	disabled["enabled"] = false
	configureAvailability(t, srv, map[string]any{"first": disabled})
	availabilityRPC(t, srv, t.Context(), "provider.snapshot.refresh.request", map[string]any{"providers": []string{"first"}, "cwd": t.TempDir()})
	configureAvailability(t, srv, map[string]any{"first": first})
	availabilityRPC(t, srv, t.Context(), "provider.availability.list.request", nil)
	if availabilityInvocations(t, firstLog) != 2 || availabilityInvocations(t, secondLog) != 1 {
		t.Fatal("targeted refresh did not preserve the unrelated availability cache")
	}
}

func TestPublicProviderAvailabilityInvalidationRetiresRunningLaunch(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	old, log, mode, _ := availabilityFixture(t)
	if err := os.WriteFile(mode, []byte("block"), 0600); err != nil {
		t.Fatal(err)
	}
	configureAvailability(t, srv, map[string]any{"fixture": old})
	done := make(chan map[string]any, 1)
	go func() { done <- availabilityRPC(t, srv, t.Context(), "provider.availability.list.request", nil) }()
	waitAvailabilityLaunch(t, log)
	availabilityRPC(t, srv, t.Context(), "daemon.config.set.request", map[string]any{"config": map[string]any{"providers": map[string]any{"fixture": map[string]any{"enabled": false}}}})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("configuration change did not cancel the old launch")
	}
	rows := availabilityRows(t, availabilityRPC(t, srv, t.Context(), "provider.availability.list.request", nil))
	if rows["fixture"]["available"] != false {
		t.Fatalf("retired launch reported ready: %#v", rows)
	}
	replacement, newLog, _, _ := availabilityFixture(t)
	configureAvailability(t, srv, map[string]any{"fixture": replacement})
	rows = availabilityRows(t, availabilityRPC(t, srv, t.Context(), "provider.availability.list.request", nil))
	if rows["fixture"]["available"] != true || availabilityInvocations(t, newLog) != 1 {
		t.Fatalf("retired result polluted replacement: %#v", rows)
	}
}

func TestPublicProviderAvailabilityTimesOutAndCloses(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	config, log, mode, _ := availabilityFixture(t)
	if err := os.WriteFile(mode, []byte("block"), 0600); err != nil {
		t.Fatal(err)
	}
	configureAvailability(t, srv, map[string]any{"fixture": config})
	srv.providerAvailability.timeout = 2 * time.Second
	rows := availabilityRows(t, availabilityRPC(t, srv, t.Context(), "provider.availability.list.request", nil))
	if rows["fixture"]["available"] != false || rows["fixture"]["error"] == nil || !strings.Contains(rows["fixture"]["error"].(string), "deadline exceeded") || availabilityInvocations(t, log) != 1 {
		t.Fatalf("hung launcher did not settle: %#v", rows)
	}
	// Expire the failure, then prove Close joins and cancels the next owned process.
	srv.invalidateProviderAvailability([]string{"fixture"})
	srv.providerAvailability.timeout = time.Minute
	done := make(chan map[string]any, 1)
	go func() { done <- availabilityRPC(t, srv, t.Context(), "provider.availability.list.request", nil) }()
	deadline := time.After(5 * time.Second)
	for availabilityInvocations(t, log) < 2 {
		select {
		case <-deadline:
			t.Fatal("second launcher did not start")
		case <-time.After(time.Millisecond):
		}
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Close left an availability request running")
	}
}

func TestPublicProviderAvailabilityIsScopedToDaemonAndEffectiveCommand(t *testing.T) {
	first := newCoordinatedCatalogServer(t)
	second := newCoordinatedCatalogServer(t)
	config, log, _, _ := availabilityFixture(t)
	for _, srv := range []*Server{first, second} {
		configureAvailability(t, srv, map[string]any{"fixture": config, "remote": map[string]any{"extends": "opencode", "command": []any{"https://example.invalid"}}})
		rows := availabilityRows(t, availabilityRPC(t, srv, t.Context(), "provider.availability.list.request", nil))
		if rows["remote"]["available"] != false || rows["remote"]["error"] == nil {
			t.Fatalf("unverified endpoint reported ready: %#v", rows)
		}
	}
	if availabilityInvocations(t, log) != 2 {
		t.Fatal("availability cache leaked between daemons")
	}
	t.Setenv("FIXTURE_COMMAND", t.TempDir()+"/absent")
	rows := availabilityRows(t, availabilityRPC(t, first, t.Context(), "provider.availability.list.request", nil))
	if rows["fixture"]["available"] != false {
		t.Fatalf("environment command did not override configured launch: %#v", rows)
	}
}
func TestPublicProviderAvailabilityCachesSuccessAndFailure(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	good, goodLog, _, _ := availabilityFixture(t)
	bad, badLog, mode, _ := availabilityFixture(t)
	if err := os.WriteFile(mode, []byte("fail"), 0600); err != nil {
		t.Fatal(err)
	}
	configureAvailability(t, srv, map[string]any{"good": good, "bad": bad})
	var elapsed atomic.Int64
	srv.providerAvailability.now = func() time.Time { return time.Unix(elapsed.Load(), 0) }
	list := func() map[string]map[string]any {
		return availabilityRows(t, availabilityRPC(t, srv, t.Context(), "provider.availability.list.request", nil))
	}
	rows := list()
	if rows["good"]["available"] != true || rows["bad"]["available"] != false || rows["bad"]["error"] == nil {
		t.Fatalf("failure/success: %#v", rows)
	}
	if err := os.WriteFile(mode, nil, 0600); err != nil {
		t.Fatal(err)
	}
	list()
	if availabilityInvocations(t, goodLog) != 1 || availabilityInvocations(t, badLog) != 1 {
		t.Fatal("fresh result not cached")
	}
	elapsed.Store(11)
	if rows = list(); rows["bad"]["available"] != true {
		t.Fatalf("failure did not expire: %#v", rows)
	}
	if availabilityInvocations(t, goodLog) != 1 || availabilityInvocations(t, badLog) != 2 {
		t.Fatal("error TTL expired a successful provider")
	}
	elapsed.Store(61)
	list()
	if availabilityInvocations(t, goodLog) != 2 || availabilityInvocations(t, badLog) != 2 {
		t.Fatal("success TTL not measured from completion")
	}
}

func TestPublicProviderAvailabilityJoinsAndCancelsWaiter(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	config, log, mode, release := availabilityFixture(t)
	if err := os.WriteFile(mode, []byte("block"), 0600); err != nil {
		t.Fatal(err)
	}
	configureAvailability(t, srv, map[string]any{"fixture": config})
	joined := make(chan struct{}, 1)
	srv.providerAvailability.joined = func() {
		select {
		case joined <- struct{}{}:
		default:
		}
	}
	owner := make(chan map[string]any, 1)
	go func() { owner <- availabilityRPC(t, srv, t.Context(), "provider.availability.list.request", nil) }()
	waitAvailabilityLaunch(t, log)
	ctx, cancel := context.WithCancel(t.Context())
	// A disconnected waiter has no transport for a reply. Check both that the
	// handler returns and that it never attempts a write on that transport.
	sink := &recordingSink{}
	raw := request(t, map[string]any{"type": "provider.availability.list.request", "requestId": "waiter"})
	waiter := make(chan struct{})
	go func() {
		defer close(waiter)
		srv.handleSessionMessage(ctx, sink, raw)
	}()
	select {
	case <-joined:
	case <-time.After(5 * time.Second):
		t.Fatal("waiter did not join")
	}
	// Canceling the request must not terminate the shared version process.
	cancel()
	select {
	case <-waiter:
		if messages := decodeRecordedMessages(t, sink); len(messages) != 0 {
			t.Fatalf("canceled waiter wrote a response: %v", messages)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled waiter blocked")
	}
	if err := os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case payload := <-owner:
		if availabilityRows(t, payload)["fixture"]["available"] != true {
			t.Fatalf("owner lost result: %#v", payload)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("owner blocked")
	}
	if availabilityInvocations(t, log) != 1 {
		t.Fatal("concurrent requests duplicated version probe")
	}
}
