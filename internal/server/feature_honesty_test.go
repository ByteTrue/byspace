package server

import "testing"

// A feature flag is a promise. server_info.features.x === true makes the client render the
// entry point for x and call its RPCs; declaring a capability the daemon cannot serve puts a
// button in front of the user that answers "not implemented" or returns an empty list.
//
// Only runtime-state gates remain (app and daemon ship together, so always-on
// capabilities are unconditional). This test keeps the surviving gates honest.
func TestDeclaredFeaturesAreImplemented(t *testing.T) {
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir(), Version: "test", PiCommand: writeFaithfulFakePi(t)}))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	payload := srv.buildServerInfoPayload()
	rawFeatures, ok := payload["features"].(map[string]any)
	if !ok {
		t.Fatal("server_info has no features map")
	}

	for _, name := range []string{"webPush"} {
		if _, ok := rawFeatures[name].(bool); !ok {
			t.Fatalf("%s must stay a runtime-state boolean", name)
		}
	}
	if _, present := rawFeatures["agentRoleNames"]; present {
		t.Fatal("removed agent role catalog must not be advertised")
	}
}
