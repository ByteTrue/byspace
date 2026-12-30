package providers_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/testutil/codexfixture"
)

func TestCodexListingControlledPeerFillsScopedWorkspaceCwd(t *testing.T) {
	peer := codexfixture.New(t, "", []map[string]any{
		{"id": "missing-cwd", "modelProvider": "byspace:work-codex"},
	})
	rows, err := providers.ListCodexSessions(context.Background(), providers.LaunchConfig{
		Provider: "work-codex", CommandOverride: peer.Command[0], ProviderConfig: peer.Config("work-codex"),
		Cwd: peer.Home, Env: []string{"CODEX_HOME=" + peer.Home},
	}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ProviderHandleID != "missing-cwd" || rows[0].Cwd != peer.Home {
		t.Fatalf("controlled peer scoped row = %+v, want cwd %q", rows, peer.Home)
	}
	for _, request := range peer.Requests(t) {
		if request["method"] != "thread/list" {
			continue
		}
		params, _ := request["params"].(map[string]any)
		if params["cwd"] != peer.Home {
			t.Fatalf("thread/list request cwd = %#v, want %q", params["cwd"], peer.Home)
		}
		return
	}
	t.Fatal("controlled peer did not receive thread/list")
}

func TestCodexDerivedIdentityListing(t *testing.T) {
	peer := codexfixture.New(t, "", []map[string]any{
		{"id": "owned", "modelProvider": "byspace:work-codex"},
		{"id": "legacy", "modelProvider": "work-codex"},
		{"id": "other", "modelProvider": "byspace:other"},
		{"id": "builtin", "modelProvider": "openai"},
		{"id": "unknown"},
		{"id": "child", "modelProvider": "byspace:work-codex", "source": "subagent"},
	})
	t.Setenv("WORK_CODEX_COMMAND", peer.Command[0])
	cfg := providers.LaunchConfig{Provider: "work-codex", ProviderConfig: peer.Config("work-codex"), Cwd: peer.Home, Env: append(make([]string, 0), "CODEX_HOME="+peer.Home)}
	rows, err := providers.ListCodexSessions(context.Background(), cfg, 10)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0)
	for _, row := range rows {
		ids = append(ids, row.ProviderHandleID)
		if row.Provider != cfg.Provider || row.ProviderLabel != "Fixture work-codex" {
			t.Fatalf("lost provider identity: %#v", row)
		}
	}
	if !reflect.DeepEqual(ids, append(make([]string, 0), "owned", "legacy")) {
		t.Fatalf("claimed other threads: %#v", rows)
	}
	for _, req := range peer.Requests(t) {
		if req["method"] == "thread/list" {
			filters := req["params"].(map[string]any)["modelProviders"]
			if !reflect.DeepEqual(filters, []any{"byspace:work-codex", "work-codex"}) {
				t.Fatalf("missing native provider filter: %#v", filters)
			}
			return
		}
	}
	t.Fatal("missing native list")
}

func TestCodexDerivedIdentityRenameCannotClaimDisplayNamesake(t *testing.T) {
	peer := codexfixture.New(t, "", []map[string]any{
		{"id": "own", "modelProvider": "byspace:work-codex"},
		{"id": "foreign", "modelProvider": "byspace:renamed"},
		{"id": "foreign-legacy", "modelProvider": "renamed"},
	})
	config := peer.Config("work-codex")
	config["label"] = "renamed"
	rows, err := providers.ListCodexSessions(t.Context(), providers.LaunchConfig{Provider: "work-codex", ProviderConfig: config, Cwd: peer.Home, Env: []string{"CODEX_HOME=" + peer.Home}}, 10)
	if err != nil || len(rows) != 1 || rows[0].ProviderHandleID != "own" || rows[0].Provider != "work-codex" || rows[0].ProviderLabel != "renamed" {
		t.Fatal("a display rename retargeted history")
	}
}
