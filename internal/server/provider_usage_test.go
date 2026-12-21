package server

import (
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"testing"
)

func TestAccountUsageErrorRetainsLastSuccessfulReport(t *testing.T) {
	previous := providers.AccountUsage{Provider: "muse", DisplayName: "Muse Code", Status: "available", Windows: []providers.AccountUsageWindow{{ID: "weekly", Label: "Weekly"}}}
	got := accountUsageError("muse", errProviderUsageTest{}, previous)
	if got.Status != "error" || got.LastSuccessful == nil || len(got.LastSuccessful.Windows) != 1 {
		t.Fatalf("error report = %#v", got)
	}
	if got.LastSuccessful.Status != "available" {
		t.Fatalf("last successful status = %q", got.LastSuccessful.Status)
	}
}

type errProviderUsageTest struct{}

func (errProviderUsageTest) Error() string { return "provider unavailable" }
