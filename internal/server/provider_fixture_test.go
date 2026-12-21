package server

import (
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
)

func TestOrdinaryFixturesDoNotServeHostOpenCode(t *testing.T) {
	assertNoServe := providerfixture.InstallSentinels(t)
	for name, construct := range map[string]func(*testing.T, string) *Server{
		"default":  newTestServer,
		"isolated": newIsolatedTestServer,
	} {
		t.Run(name, func(t *testing.T) {
			srv := construct(t, t.TempDir())
			// Exercise both host and previously unseen project reads, not just startup.
			srv.providerCatalogOrBuild("")
			srv.providerCatalogOrBuild(t.TempDir())
			srv.providerCatalogBuildWg.Wait()
			if err := srv.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
	assertNoServe()
}
