package server

import "testing"

func clearAdmissionOverrides(t *testing.T) {
	t.Helper()
	t.Setenv("BYSPACE_PASSWORD", "")
	t.Setenv("BYSPACE_RELAY_ENDPOINT", "")
	t.Setenv("BYSPACE_TRUSTED_PROXIES", "")
}

func TestPasswordGrantsFollowLiveAccountEdits(t *testing.T) {
	clearAdmissionOverrides(t)
	srv, ctx, wsURL := openAuthorizationTestServer(t)
	owner := dialOpenSession(t, ctx, wsURL, "grant-owner")
	both := []string{"daemon.manage", "access.manage"}
	accountID, _, _, manager := createAccessTestAccountAndDevice(t, ctx, owner, wsURL, "manager", both)
	update := func(id string, permissions []string) {
		t.Helper()
		sendSessionFrame(t, ctx, owner, map[string]any{
			"type": "access.account.update.request", "requestId": id,
			"accountId": accountID, "permissions": permissions,
		})
		readSessionPayloadForRequest(t, ctx, owner, "access.account.update.response", id)
	}
	setPassword := func(id string) {
		t.Helper()
		sendSessionFrame(t, ctx, manager, map[string]any{
			"type": "daemon.auth.password.set.request", "requestId": id, "password": "fixture-only-password",
		})
	}

	for _, tc := range []struct {
		id     string
		grants []string
	}{
		{"daemon-only", []string{"daemon.manage"}},
		{"access-only", []string{"access.manage"}},
		{"neither", []string{"daemon.read"}},
	} {
		update("grant-"+tc.id, tc.grants)
		setPassword(tc.id)
		kind, denied := readSessionResponseForTestRequest(t, ctx, manager, tc.id)
		accessDenied := kind == "rpc_error" && denied["code"] == "access_denied" &&
			denied["requestType"] == "daemon.auth.password.set.request" && denied["error"] == "Permission denied"
		if !accessDenied {
			t.Fatalf("%s: unexpected %s response: %v", tc.id, kind, denied)
		}
		if srv.Store().DaemonPasswordHash() != "" {
			t.Fatalf("%s persisted a password", tc.id)
		}
	}
	update("restore", both)
	setPassword("both")
	changed := readSessionPayloadForRequest(t, ctx, manager, "daemon.auth.password.set.response", "both")
	configured := changed["passwordConfigured"] == true && srv.Store().DaemonPasswordHash() != ""
	if !configured {
		t.Fatal("restoring both grants did not enable a password change on the same connection")
	}
}
