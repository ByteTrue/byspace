package server

import (
	"context"
	"os"
	"sync"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
)

func TestHostUsageFamilyChangeInvalidatesCachedAndInFlightReports(t *testing.T) {
	for _, change := range []struct{ provider, base string }{
		{"omp", "acp"}, {"omp", "muse"}, {"muse", "acp"}, {"muse", "omp"},
	} {
		for _, inFlight := range []bool{false, true} {
			name := change.provider + "-to-" + change.base
			if inFlight {
				name += "-in-flight"
			}
			t.Run(name, func(t *testing.T) {
				srv := newIsolatedTestServer(t, t.TempDir())
				// The command/environment stay identical: only the protocol base changes.
				entry := map[string]any{"command": []any{os.Args[0], "-test.run=^TestDeniedUsageFixture$", "--"}}
				if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{change.provider: entry}}); err != nil {
					t.Fatal(err)
				}
				started, release := make(chan struct{}), make(chan struct{})
				releaseOnce := sync.OnceFunc(func() { close(release) })
				defer releaseOnce()
				calls := 0
				srv.fetchAccountUsageReports = func(context.Context, providers.LaunchConfig) ([]providers.AccountUsage, error) {
					calls++
					close(started)
					<-release
					return []providers.AccountUsage{{Status: "available", AccountID: "old-native-account", Windows: []providers.AccountUsageWindow{}}}, nil
				}
				read := func(sink *recordingSink, refresh bool) {
					srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{
						"type": "provider.usage.list.request", "sourceId": change.provider, "refresh": refresh,
					}))
				}
				initial := &recordingSink{}
				done := make(chan struct{})
				go func() { defer close(done); read(initial, true) }()
				<-started
				if !inFlight {
					releaseOnce()
					<-done
					if report := responsePayload(t, initial)["providers"].([]any)[0].(map[string]any); report["accountId"] != "old-native-account" {
						t.Fatalf("native quota was not cached: %+v", report)
					}
				}
				if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{change.provider: map[string]any{"extends": change.base}}}); err != nil {
					t.Fatal(err)
				}
				if inFlight {
					releaseOnce()
					<-done
				}
				cached := &recordingSink{}
				read(cached, false)
				sinks := []*recordingSink{cached}
				if inFlight {
					sinks = append(sinks, initial)
				}
				for _, sink := range sinks {
					report := responsePayload(t, sink)["providers"].([]any)[0].(map[string]any)
					if report["status"] != "not_fetched" || report["accountId"] != nil || report["lastSuccessful"] != nil {
						t.Fatalf("old native quota crossed the protocol change: %+v", report)
					}
				}
				if calls != 1 {
					t.Fatalf("protocol change or cached read launched another usage request: %d", calls)
				}
			})
		}
	}
}
