package server

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestMissingProviderNeverSelectsPi(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
		t.Error("missing selection reached launch")
		return nil, errors.New("unexpected launch")
	}
	for _, kind := range []string{"provider.models.list.request", "provider.modes.list.request", "provider.features.list.request", "provider.diagnostic.get.request"} {
		t.Run(kind, func(t *testing.T) {
			payload := availabilityRPC(t, srv, t.Context(), kind, map[string]any{"provider": "  "})
			message, _ := payload["error"].(string)
			if kind == "provider.diagnostic.get.request" {
				message, _ = payload["diagnostic"].(string)
			}
			if payload["provider"] != "" || !strings.Contains(message, "provider id is required") {
				t.Fatalf("missing selection = %#v", payload)
			}
		})
	}
	for _, kind := range []string{"agent.import.request", "agent.resume.request", "agent.create.request"} {
		t.Run(kind, func(t *testing.T) {
			sink := &recordingSink{}
			srv.handleSessionMessage(t.Context(), sink, []byte(`{"type":"`+kind+`","requestId":"empty","providerHandleId":"session","config":{"provider":"  "}}`))
			responseType := kind[:len(kind)-len(".request")] + ".response"
			status := lastSessionPayload[struct{ Status, Error string }](t, sink, responseType)
			if status.Status != "agent_create_failed" || !strings.Contains(status.Error, "provider id is required") {
				t.Fatalf("missing selection = %+v", status)
			}
		})
	}
	if records, err := srv.store.ListAgents(); err != nil || len(records) != 0 {
		t.Fatalf("rejected selection persisted agents: %v, %v", records, err)
	}
}

func TestSessionProviderResolvesConfiguredAndKnownNativeBases(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	_, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"agy":                 map[string]any{"extends": "acp", "label": "Antigravity", "command": []any{"agy", "acp"}},
		"work-agy":            map[string]any{"extends": "agy", "label": "Work Antigravity"},
		"team-agy":            map[string]any{"extends": "work-agy", "label": "Team Antigravity"},
		"antigravity-default": map[string]any{"extends": "antigravity", "label": "Antigravity Default", "command": []any{"agy", "acp"}},
		"copilot":             map[string]any{"extends": "acp", "label": "Copilot", "command": []any{"copilot", "--acp"}},
		"work-copilot":        map[string]any{"extends": "copilot", "label": "Work Copilot"},
		"work-omp":            map[string]any{"extends": "omp", "label": "Work OMP"},
		"work-muse":           map[string]any{"extends": "muse", "label": "Work Muse"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id       string
		protocol sdk.Protocol
		label    string
		binary   string
	}{
		{"work-agy", "acp", "Work Antigravity", "agy"},
		{"team-agy", "acp", "Team Antigravity", "agy"},
		{"antigravity-default", "acp", "Antigravity Default", "agy"},
		{"work-copilot", "acp", "Work Copilot", "copilot"},
		{"work-omp", "omp-rpc", "Work OMP", "omp"},
		{"work-muse", "msp", "Work Muse", "muse"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			spec, err := srv.sessionProvider(tc.id)
			if err != nil {
				t.Fatal(err)
			}
			if spec.Protocol != tc.protocol || spec.Label != tc.label || spec.Binary != tc.binary {
				t.Fatalf("spec = %+v, want protocol=%s label=%s binary=%s", spec, tc.protocol, tc.label, tc.binary)
			}
		})
	}
	ids := srv.sessionProviderIDs()
	for _, id := range []string{"work-agy", "team-agy", "work-copilot", "work-omp", "work-muse"} {
		found := false
		for _, candidate := range ids {
			if candidate == id {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("sessionProviderIDs missing %s: %v", id, ids)
		}
	}
}

func TestSessionProviderRejectsUnknownDisabledAndInvalidBases(t *testing.T) {
	for _, tc := range []struct {
		name      string
		providers map[string]any
		id        string
		wantError string
	}{
		{
			name:      "unknown base",
			providers: map[string]any{"bad": map[string]any{"extends": "ghost", "command": []any{"x", "acp"}}},
			id:        "bad",
			wantError: "unknown base",
		},
		{
			name: "disabled optional base",
			providers: map[string]any{
				"copilot":      map[string]any{"extends": "acp", "command": []any{"copilot", "--acp"}, "enabled": false},
				"work-copilot": map[string]any{"extends": "copilot", "command": []any{"copilot", "--acp"}},
			},
			id:        "work-copilot",
			wantError: "disabled base",
		},
		{
			name: "commandless ACP base",
			providers: map[string]any{
				"copilot":      map[string]any{"extends": "acp"},
				"work-copilot": map[string]any{"extends": "copilot", "command": []any{"copilot", "--acp"}},
			},
			id:        "work-copilot",
			wantError: "invalid base",
		},
		{
			name: "cyclic bases",
			providers: map[string]any{
				"a": map[string]any{"extends": "b", "command": []any{"a", "acp"}},
				"b": map[string]any{"extends": "a", "command": []any{"b", "acp"}},
			},
			id:        "a",
			wantError: "cyclic",
		},
		{
			name:      "disabled derived provider",
			providers: map[string]any{"work-pi": map[string]any{"extends": "pi", "enabled": false}},
			id:        "work-pi",
			wantError: "disabled",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": tc.providers}); err != nil {
				t.Fatal(err)
			}
			if _, err := srv.sessionProvider(tc.id); err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("sessionProvider(%s) error = %v, want %q", tc.id, err, tc.wantError)
			}
			if _, err := srv.installationLaunch(tc.id); err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Errorf("installationLaunch(%s) error = %v, want %q", tc.id, err, tc.wantError)
			}
			for _, direct := range []bool{true, false} {
				var config createAgentConfig
				selection := &launchSelection{Provider: &tc.id}
				if direct {
					config.Provider = &tc.id
					selection = nil
				}
				if err := srv.prepareAgentLaunch(t.Context(), &config, "", selection, t.TempDir(), "", ""); err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Errorf("prepareAgentLaunch(%s, direct=%t) error = %v, want %q", tc.id, direct, err, tc.wantError)
				}
			}
		})
	}
}

func TestSetDaemonConfigRejectsInvalidProviderResolutionBeforePersisting(t *testing.T) {
	for _, tc := range []struct {
		name      string
		providers map[string]any
		wantError string
	}{
		{
			name: "malformed native command",
			providers: map[string]any{
				"work-pi": map[string]any{"extends": "pi", "command": 42},
			},
			wantError: "command",
		},
		{
			name: "cyclic extends",
			providers: map[string]any{
				"provider-a": map[string]any{"extends": "provider-b", "command": []any{"a", "acp"}},
				"provider-b": map[string]any{"extends": "provider-a", "command": []any{"b", "acp"}},
			},
			wantError: "cyclic",
		},
		{
			name: "unknown base",
			providers: map[string]any{
				"provider-a": map[string]any{"extends": "ghost", "command": []any{"a", "acp"}},
			},
			wantError: "unknown base",
		},
		{
			name: "disabled optional base",
			providers: map[string]any{
				"copilot":      map[string]any{"extends": "acp", "command": []any{"copilot", "acp"}, "enabled": false},
				"work-copilot": map[string]any{"extends": "copilot"},
			},
			wantError: "disabled base",
		},
		{
			name:      "disabled entry with unknown base",
			providers: map[string]any{"bad": map[string]any{"extends": "ghost", "enabled": false}},
			wantError: "unknown base",
		}, {
			name: "commandless ACP",
			providers: map[string]any{
				"copilot": map[string]any{"extends": "acp"},
			},
			wantError: "configured command",
		},
		{
			name: "baseUrl is not a launch command",
			providers: map[string]any{
				"local-agent": map[string]any{"baseUrl": "http://127.0.0.1:8080"},
			},
			wantError: "configured command",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			response := availabilityRPC(t, srv, t.Context(), "daemon.config.set.request", map[string]any{
				"config": map[string]any{"providers": tc.providers},
			})
			if got, _ := response["error"].(string); !strings.Contains(got, tc.wantError) {
				t.Fatalf("config response error = %v, want %q", response["error"], tc.wantError)
			}
			failure, _ := response["providerError"].(map[string]any)
			id, _ := failure["provider"].(string)
			reason, _ := failure["reason"].(string)
			if failure["code"] != "invalid_provider_config" || tc.providers[id] == nil || !strings.Contains(reason, tc.wantError) {
				t.Fatalf("providerError = %v, want the offending provider and %q", failure, tc.wantError)
			}
			saved, _ := srv.store.LoadDaemonConfig()["providers"].(map[string]any)
			for id := range tc.providers {
				if _, exists := saved[id]; exists {
					t.Fatalf("invalid provider %q was persisted: %#v", id, saved[id])
				}
			}
		})
	}
}

func TestSetDaemonConfigAllowsOrdinaryACPProviderWithoutChiefSelection(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	response := availabilityRPC(t, srv, t.Context(), "daemon.config.set.request", map[string]any{
		"config": map[string]any{"providers": map[string]any{
			"workspace-acp": map[string]any{"extends": "acp", "label": "Workspace ACP", "command": []any{"agent", "acp"}},
		}},
	})
	if response["error"] != nil {
		t.Fatalf("ordinary ACP provider was rejected: %v", response["error"])
	}
}

func TestDerivedPiBackedHistoryPolicy(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	_, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"work-pi": map[string]any{"extends": "pi", "label": "Work Pi"},
		"team-pi": map[string]any{"extends": "work-pi", "label": "Team Pi"},
		"acp-pi":  map[string]any{"extends": "acp", "label": "ACP Pi", "command": []any{"fake", "acp"}},
		"bad-pi":  map[string]any{"extends": "ghost", "label": "Bad Pi", "command": []any{"fake", "acp"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		provider string
		want     bool
	}{
		{"", false}, {"pi", true}, {"work-pi", true}, {"team-pi", true},
		{"acp-pi", false}, {"bad-pi", false}, {"claude", false}, {"missing", false},
	} {
		if got := srv.providerIsPiBacked(tc.provider); got != tc.want {
			t.Fatalf("providerIsPiBacked(%q) = %t, want %t", tc.provider, got, tc.want)
		}
	}
	forbidProviderLaunch(t, srv)
	sessionFile := writePersistedPiSession(t)
	for _, provider := range []string{"work-pi", "team-pi"} {
		t.Run(provider, func(t *testing.T) {
			rec := storedAgent(t, srv, "agent_"+provider, provider, sessionFile)
			read, err := srv.historyForRead(rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !read.readable || len(read.rows) != 2 {
				t.Fatalf("history = %+v, want two persisted rows", read)
			}
		})
	}
	t.Run("explicit ACP override has no disk history", func(t *testing.T) {
		rec := storedAgent(t, srv, "agent_acp_pi", "acp-pi", sessionFile)
		read, err := srv.historyForRead(rec.ID)
		if err != nil {
			t.Fatal(err)
		}
		if read.readable || len(read.rows) != 0 {
			t.Fatalf("history = %+v, want unreadable empty history", read)
		}
	})
}

func TestDerivedPiExternalModificationPolicy(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"work-pi": map[string]any{"extends": "pi"},
		"acp-pi":  map[string]any{"extends": "acp", "command": []any{"fake", "acp"}},
	}}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		provider string
		want     bool
	}{
		{"work-pi", true},
		{"acp-pi", false},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			mp := &managedAgent{record: store.AgentRecord{ID: "agent_ext", Provider: tc.provider, Persistence: &store.AgentPersistenceHandle{Provider: tc.provider, SessionID: path, NativeHandle: path}}}
			srv.markPiSessionBaseline(mp)
			if err := os.WriteFile(path, []byte("{\"appended\":true}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := srv.piSessionExternallyModified(mp); got != tc.want {
				t.Fatalf("piSessionExternallyModified = %t, want %t", got, tc.want)
			}
			// Restore the baseline file for the next subtest.
			if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		})
	}
}
