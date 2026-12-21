package providers

import (
	"context"
	"reflect"
	"testing"
	"time"
)

func TestHermesRetainsFullTerminalCommand(t *testing.T) {
	session, _ := optionalACPSession(t, "hermes", "")
	if err := session.Prompt(t.Context(), "terminal", nil); err != nil {
		t.Fatal(err)
	}
	if err := session.WaitForFinish(t.Context()); err != nil {
		t.Fatal(err)
	}
	item := optionalACPTool(t, session, "terminal")
	detail, _ := item.Detail.(map[string]any)
	if detail["command"] != "git status && git diff && pwd" || detail["output"] != "terminal result" {
		t.Fatalf("terminal = %+v", item)
	}
}

func TestHermesCatalogPrefersPolicyAndAddsFullAccess(t *testing.T) {
	config, _ := optionalACPConfig(t, "hermes", "")
	catalog, err := FetchACPProviderCatalog(t.Context(), "hermes", config, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, mode := range catalog.Modes {
		ids = append(ids, mode.ID)
	}
	if !reflect.DeepEqual(ids, []string{"ask", "workspace_session", "session", "full-access"}) {
		t.Fatalf("modes = %+v", catalog.Modes)
	}
	if mode := catalog.Modes[3]; mode.ColorTier != "dangerous" || !mode.IsUnattended {
		t.Fatalf("full access = %+v", mode)
	}
}

func TestHermesRestoresSavedModeThroughNativePolicy(t *testing.T) {
	for _, test := range []struct{ name, saved, native, handle string }{
		{"new full access", "full-access", "ask", ""},
		{"resumed full access", "full-access", "ask", "fixture-session"},
		{"legacy default", "default", "ask", ""},
		{"legacy resumed edits", "accept_edits", "workspace_session", "fixture-session"},
	} {
		t.Run(test.name, func(t *testing.T) {
			config, capture := optionalACPConfig(t, "hermes", "")
			session, err := StartProviderSession(LaunchConfig{Provider: "hermes", ProviderConfig: config, Cwd: t.TempDir(), ModeID: test.saved, SessionHandle: test.handle})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			found := false
			for _, request := range optionalACPRequests(t, capture) {
				if request["method"] != "session/set_config_option" {
					continue
				}
				params := request["params"].(map[string]any)
				if params["value"] != test.native || params["configId"] != "edit_approval_policy" {
					t.Fatalf("native policy = %+v", params)
				}
				found = true
			}
			if !found {
				t.Fatal("saved mode was not applied")
			}
		})
	}
}

func TestHermesFullAccessUsesNativeAskAndLeavingRestoresPrompts(t *testing.T) {
	managed, capture := optionalACPSession(t, "hermes", "permission")
	session := managed.(*ACPSession)
	if err := session.SetMode(t.Context(), "full-access"); err != nil {
		t.Fatal(err)
	}
	if err := session.Prompt(t.Context(), "approved", nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := session.WaitForFinish(ctx); err != nil {
		t.Fatal(err)
	}
	if len(session.PendingPermissions()) != 0 {
		t.Fatal("full access left a pending tool approval")
	}
	if err := session.SetMode(t.Context(), "accept_edits"); err != nil {
		t.Fatal(err)
	}
	if err := session.Prompt(t.Context(), "ask", nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(3 * time.Second)
	for len(session.PendingPermissions()) == 0 {
		select {
		case <-deadline:
			t.Fatal("leaving full access did not restore approvals")
		case <-time.After(10 * time.Millisecond):
		}
	}
	permission := session.PendingPermissions()[0]
	if err := session.RespondToPermission(permission["id"].(string), map[string]any{"behavior": "allow", "optionId": "yes"}); err != nil {
		t.Fatal(err)
	}
	if err := session.WaitForFinish(ctx); err != nil {
		t.Fatal(err)
	}
	var values []any
	for _, request := range optionalACPRequests(t, capture) {
		if request["method"] == "session/set_mode" {
			t.Fatalf("used deprecated session mode: %+v", request)
		}
		if request["method"] == "session/set_config_option" {
			params := request["params"].(map[string]any)
			if params["configId"] != "edit_approval_policy" {
				t.Fatalf("wrong selector: %+v", params)
			}
			values = append(values, params["value"])
		}
	}
	if !reflect.DeepEqual(values, []any{"ask", "workspace_session"}) {
		t.Fatalf("native modes = %v", values)
	}
}
