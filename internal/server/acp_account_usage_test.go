package server

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

// This peer speaks only documented ACP. It has no credentials, network, vendor
// executable, or account API. Cost and context are intentionally session data.
func TestACPAccountUsagePeer(t *testing.T) {
	if os.Getenv("BYSPACE_ACP_ACCOUNT_PEER") != "1" {
		return
	}
	capture, err := os.OpenFile(os.Getenv("BYSPACE_ACP_ACCOUNT_CAPTURE"), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		os.Exit(2)
	}
	defer capture.Close()
	decoder, encoder := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	log := json.NewEncoder(capture)
	for {
		var request map[string]any
		if err := decoder.Decode(&request); err != nil {
			if err == io.EOF {
				os.Exit(0)
			}
			os.Exit(2)
		}
		if err := log.Encode(request["method"]); err != nil {
			os.Exit(2)
		}
		var result any
		switch request["method"] {
		case "initialize":
			result = map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{}}
		case "session/new":
			result = map[string]any{"sessionId": "usage-fixture"}
		case "session/prompt":
			if err := encoder.Encode(map[string]any{
				"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
					"sessionId": "usage-fixture", "update": map[string]any{
						"sessionUpdate": "usage_update", "used": 2500, "size": 100000,
						"cost": map[string]any{"amount": 0.045, "currency": "USD"},
					},
				},
			}); err != nil {
				os.Exit(2)
			}
			result = map[string]any{"stopReason": "end_turn"}
		default:
			// Undocumented SDK/account RPCs must not be sent to this ACP peer.
			os.Exit(3)
		}
		if err := encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": request["id"], "result": result}); err != nil {
			os.Exit(2)
		}
	}
}

func TestACPAccountUsageBoundariesThroughAttachedPeers(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := []string{executable, "-test.run=^TestACPAccountUsagePeer$", "--"}
	for _, arg := range command {
		if strings.TrimSpace(arg) == "" {
			t.Fatal("blank fixture argument")
		}
	}
	if info, err := os.Stat(executable); err != nil || !filepath.IsAbs(executable) || !info.Mode().IsRegular() {
		t.Fatalf("fixture executable must be an existing absolute regular file: %q: %v", executable, err)
	}

	for _, provider := range []string{"copilot", "cursor"} {
		t.Run(provider, func(t *testing.T) {
			home := t.TempDir()
			capture := filepath.Join(home, "requests.jsonl")
			if err := os.WriteFile(capture, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if info, err := os.Stat(capture); err != nil || !filepath.IsAbs(capture) || !info.Mode().IsRegular() {
				t.Fatalf("fixture capture must exist before construction: %v", err)
			}
			srv := newIsolatedTestServer(t, home)
			config := map[string]any{"extends": "acp", "command": command}
			if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{provider: config}}); err != nil {
				t.Fatal(err)
			}
			session, err := providers.StartProviderSession(providers.LaunchConfig{
				Provider: provider, ProviderConfig: config, Cwd: home,
				Env: []string{"BYSPACE_ACP_ACCOUNT_PEER=1", "BYSPACE_ACP_ACCOUNT_CAPTURE=" + capture, "HOME=" + home, "USERPROFILE=" + home},
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = session.Close() })
			srv.mu.Lock()
			srv.agents["attached-"+provider] = &managedAgent{record: store.AgentRecord{ID: "attached-" + provider, Provider: provider}, session: session}
			srv.mu.Unlock()
			if err := session.Prompt(t.Context(), "synthetic local turn", nil); err != nil {
				t.Fatal(err)
			}
			if err := session.WaitForFinish(t.Context()); err != nil {
				t.Fatal(err)
			}
			usage := session.Usage(t.Context())
			if usage == nil || usage.ContextWindowUsedTokens == nil || usage.ContextWindowMaxTokens == nil || *usage.ContextWindowUsedTokens != 2500 || *usage.ContextWindowMaxTokens != 100000 {
				t.Fatalf("documented session context was lost: %+v", usage)
			}
			if _, ok := session.(providers.AccountUsageObserver); ok {
				t.Fatal("ACP session context/cost must not implement an account quota reader")
			}
			before, err := os.ReadFile(capture)
			if err != nil {
				t.Fatal(err)
			}
			if string(before) != "\"initialize\"\n\"session/new\"\n\"session/prompt\"\n" {
				t.Fatalf("controlled ACP exchange = %s", before)
			}
			// Neither listing, explicit refresh, nor a changed launch/account scope
			// authorizes a second CLI, SDK RPC, or reuse of session cost as a balance.
			for _, changed := range []bool{false, true} {
				if changed {
					config["env"] = map[string]string{"SYNTHETIC_ACCOUNT_SCOPE": "different-account"}
					if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{provider: config}}); err != nil {
						t.Fatal(err)
					}
				}
				for _, refresh := range []bool{false, true} {
					sink := &recordingSink{}
					srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{
						"type": "provider.usage.list.request", "sourceId": provider, "refresh": refresh, "requestId": "account-boundary",
					}))
					payload := responsePayload(t, sink)
					want := []any{map[string]any{
						"id": provider + ":", "sourceId": provider, "hostId": srv.ServerID(), "refresh": "unsupported",
						"providerId": provider, "displayName": usageDisplayName(provider), "status": "unsupported", "planLabel": nil, "windows": []any{},
					}}
					if payload["requestId"] != "account-boundary" || !reflect.DeepEqual(payload["providers"], want) {
						t.Fatalf("account boundary response = %#v, want %#v", payload, want)
					}
				}
			}
			after, err := os.ReadFile(capture)
			if err != nil || string(before) != string(after) {
				t.Fatalf("quota reads must not send RPCs to ACP: before %s, after %s: %v", before, after, err)
			}
		})
	}
}
