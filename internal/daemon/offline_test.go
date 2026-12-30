package daemon

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil"
)

func TestMain(m *testing.M) {
	testutil.Offline()
	// Re-executed fixtures already receive a test-owned environment. They
	// can be killed or call os.Exit, so only the parent owns cleanup.
	if testutil.HelperInvocation(
		"TestDaemonProcessStandIn",
		"TestDaemonStopIgnoringTermStandIn",
		"TestLoginRegistrationStandingInProcess",
		"TestPIDLockRaceStandIn",
	) {
		os.Exit(m.Run())
	}
	restore := testutil.IsolateProcessEnv()
	code := m.Run()
	restore()
	os.Exit(code)
}

func TestHealthChecksRecordedDestination(t *testing.T) {
	// A malformed literal has no routable destination even without the policy.
	addr := "192.0.2.1%invalid:443"
	if err := verifyPublishedListener(PIDLockInfo{ServerID: "local", Listen: &addr}); !errors.Is(err, testutil.ErrOffline) {
		t.Fatalf("listener bypassed offline boundary: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"serverId":"local"}`) }))
	defer srv.Close()
	addr = srv.Listener.Addr().String()
	if err := verifyPublishedListener(PIDLockInfo{ServerID: "local", Listen: &addr}); err != nil {
		t.Fatal(err)
	}
}
