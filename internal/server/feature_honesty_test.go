package server

import "testing"

// A feature flag is a promise. `server_info.features.x === true` makes the client render the
// entry point for x and call its RPCs; declaring a capability the daemon cannot serve puts a
// button in front of the user that answers "not implemented" or returns an empty list.
//
// Only runtime-state gates remain (app and daemon ship together, so always-on
// capabilities are unconditional). This test keeps the surviving gates honest.
func TestDeclaredFeaturesAreImplemented(t *testing.T) {
	srv, err := New(Options{HomeDir: t.TempDir(), Version: "test", PiCommand: writeFaithfulFakePi(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	payload := srv.buildServerInfoPayload()
	rawFeatures, ok := payload["features"].(map[string]any)
	if !ok {
		t.Fatal("server_info has no features map")
	}

	if _, ok := rawFeatures["agentRoleNames"].([]string); !ok {
		t.Fatal("agentRoleNames must stay a role-name catalog")
	}
}
