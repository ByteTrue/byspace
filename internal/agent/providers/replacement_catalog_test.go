package providers

import (
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestSnapshotEntriesDistinguishUnknownAndEmptyModes(t *testing.T) {
	for _, id := range []string{"opencode", "team"} {
		t.Run(id, func(t *testing.T) {
			snapshot := func(catalog ProviderCatalog) map[string]any {
				cfg := map[string]any{id: map[string]any{"extends": "opencode"}}
				entries := buildSnapshotEntries(func(string) ProviderCatalog { return catalog }, "", cfg, []string{id}, func(LaunchConfig) bool { return true }, nil)
				return providerSnapshotEntry(t, entries, id)
			}
			if _, exists := snapshot(ProviderCatalog{})["modes"]; exists {
				t.Error("unobserved modes reported as known")
			}
			if modes, ok := snapshot(ProviderCatalog{ModesProvided: true})["modes"].([]ModeDefinition); !ok || modes == nil || len(modes) != 0 {
				t.Errorf("explicit empty modes = %#v", modes)
			}
			got := snapshot(ProviderCatalog{Modes: []ModeDefinition{{ID: "review", Label: "Review"}}, DefaultModeID: "review"})
			if got["defaultModeId"] != "review" {
				t.Errorf("negotiated default = %v", got["defaultModeId"])
			}
		})
	}
}

func TestSnapshotEntriesKeepDisplayMetadataForInvalidBase(t *testing.T) {
	cfg := map[string]any{"team": map[string]any{"extends": "missing", "label": "Team", "description": "Team configuration"}}
	entries := buildSnapshotEntries(nil, "", cfg, []string{"team"}, func(LaunchConfig) bool { t.Fatal("invalid provider reached availability"); return false }, nil)
	entry := providerSnapshotEntry(t, entries, "team")
	if entry["status"] != "error" || entry["label"] != "Team" || entry["description"] != "Team configuration" {
		t.Fatalf("unrecognized invalid entry: %#v", entry)
	}
}

func TestReplacementCatalogKeepsDeclaredACPModesWhenDiscoveryIsUnavailable(t *testing.T) {
	cfg := map[string]any{"agy": map[string]any{"extends": "acp", "command": []any{"agy", "acp"}}}
	entries := buildSnapshotEntries(func(string) ProviderCatalog { return ProviderCatalog{} }, "", cfg, []string{"agy"}, func(LaunchConfig) bool { return true }, nil)
	entry := providerSnapshotEntry(t, entries, "agy")
	want := GetProviderSpec("agy").Modes
	if !reflect.DeepEqual(entry["modes"], want) {
		t.Fatalf("declared ACP modes = %#v, want %#v", entry["modes"], want)
	}
}

func TestReplacementCatalogRejectsMalformedCommandBeforeAvailability(t *testing.T) {
	for _, id := range []string{"claude", "static-profile-301"} {
		t.Run(id, func(t *testing.T) {
			cfg := map[string]any{
				"extends": "claude",
				"command": []any{"synthetic-301", "private-argument", ""},
				"models":  []any{map[string]any{"id": "fixed", "label": "Fixed"}},
			}
			entries := buildSnapshotEntries(func(string) ProviderCatalog {
				t.Fatal("malformed command reached native catalog discovery")
				return ProviderCatalog{}
			}, "", map[string]any{id: cfg}, []string{id}, func(LaunchConfig) bool {
				t.Fatal("malformed command reached executable availability")
				return false
			}, func(map[string]any) []sdk.CatalogModel {
				t.Fatal("malformed command reached Claude settings")
				return nil
			})
			entry := providerSnapshotEntry(t, entries, id)
			message, _ := entry["error"].(string)
			if entry["status"] != "error" || !strings.Contains(message, "providers."+id+".command[2]") || strings.Contains(message, "private") {
				t.Fatalf("static replacement concealed invalid command: %#v", entry)
			}
		})
	}
}

func TestReplacementCatalogWithDynamicModesStillDiscovers(t *testing.T) {
	for _, tc := range []struct{ base, id string }{
		{"pi", "dynamic-profile"},
		{"acp", "dynamic-profile"},
		{"opencode", "opencode"},
		{"opencode", "dynamic-profile"},
		{"acp", "codex"},
		{"acp", "opencode"},
	} {
		for _, failure := range []bool{false, true} {
			name := tc.base + "/" + tc.id + "/ready"
			if failure {
				name = tc.base + "/" + tc.id + "/error"
			}
			t.Run(name, func(t *testing.T) {
				id := tc.id
				cfg := map[string]any{
					"extends": tc.base,
					"models":  []any{map[string]any{"id": "fixed", "label": "Fixed"}},
				}
				calls := 0
				modes := []ModeDefinition{{ID: "native", Label: "Native"}}
				entries := buildSnapshotEntries(func(providerID string) ProviderCatalog {
					calls++
					if providerID != id {
						t.Fatalf("discovered %q instead of the derived provider", providerID)
					}
					if failure {
						return ProviderCatalog{Error: "native catalog failed"}
					}
					return ProviderCatalog{Modes: modes, ModesProvided: true}
				}, "", map[string]any{id: cfg}, []string{id}, func(LaunchConfig) bool {
					return true
				}, func(map[string]any) []sdk.CatalogModel {
					t.Fatal("dynamic provider read Claude settings")
					return nil
				})
				if calls != 1 {
					t.Fatalf("discovery calls = %d, want 1", calls)
				}
				entry := providerSnapshotEntry(t, entries, id)
				if failure {
					if entry["status"] != "error" || entry["error"] != "native catalog failed" || entry["models"] != nil {
						t.Fatalf("discovery failure was concealed: %#v", entry)
					}
					return
				}
				want := []sdk.CatalogModel{{ID: "fixed", Label: "Fixed", Provider: id, IsSelectable: true}}
				if entry["status"] != "ready" || !reflect.DeepEqual(entry["models"], want) || !reflect.DeepEqual(entry["modes"], modes) {
					t.Fatalf("replacement catalog lost native modes or provider identity: %#v", entry)
				}
			})
		}
	}
}

func TestReplacementOpenCodeCatalogKeepsNativeAgentModesAndErrors(t *testing.T) {
	t.Cleanup(ShutdownOpenCodePool)
	for _, id := range []string{"opencode", "opencode-profile-301"} {
		for _, failure := range []bool{false, true} {
			name := id + "/ready"
			if failure {
				name = id + "/error"
			}
			t.Run(name, func(t *testing.T) {
				var agentRequests atomic.Int32
				// Every request stays in this fixture; the URL can never name an executable.
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					switch r.URL.Path {
					case "/session", "/api/model":
						_, _ = io.WriteString(w, `[]`)
					case "/api/provider":
						_, _ = io.WriteString(w, `{"synthetic":{"id":"synthetic"}}`)
					case "/api/agent":
						agentRequests.Add(1)
						if failure {
							http.Error(w, "synthetic mode failure", http.StatusServiceUnavailable)
							return
						}
						_, _ = io.WriteString(w, `[{"id":"native-review","name":"Native Review","mode":"primary"}]`)
					default:
						http.NotFound(w, r)
					}
				}))
				defer server.Close()
				cfg := map[string]any{
					"extends": "opencode",
					"command": []any{server.URL},
					"models":  []any{map[string]any{"id": "fixed", "label": "Fixed"}},
				}
				home := t.TempDir()
				entries := buildSnapshotEntries(func(string) ProviderCatalog {
					return ProbeOpenCodeCatalog(t.Context(), home, server.URL, nil, home, nil)
				}, "", map[string]any{id: cfg}, []string{id}, func(LaunchConfig) bool {
					return true
				}, func(map[string]any) []sdk.CatalogModel {
					t.Fatal("OpenCode read Claude settings")
					return nil
				})
				if agentRequests.Load() != 1 {
					t.Fatalf("/api/agent requests = %d, want 1", agentRequests.Load())
				}
				entry := providerSnapshotEntry(t, entries, id)
				if failure {
					message, _ := entry["error"].(string)
					if entry["status"] != "error" || !strings.Contains(message, "synthetic mode failure") {
						t.Fatalf("replacement catalog concealed native mode error: %#v", entry)
					}
					return
				}
				wantModels := []sdk.CatalogModel{{ID: "fixed", Label: "Fixed", Provider: id, IsSelectable: true}}
				wantModes := []ModeDefinition{{ID: "native-review", Label: "Native Review"}}
				if entry["status"] != "ready" || !reflect.DeepEqual(entry["models"], wantModels) || !reflect.DeepEqual(entry["modes"], wantModes) {
					t.Fatalf("replacement catalog discarded native modes: %#v", entry)
				}
			})
		}
	}
}

func TestReplacementCatalogWithStaticModesSkipsDiscovery(t *testing.T) {
	for _, base := range []string{"claude", "codex", "omp"} {
		for _, derived := range []bool{false, true} {
			id := base
			if derived {
				id = "profile-" + base
			}
			t.Run(id, func(t *testing.T) {
				cfg := map[string]any{
					"extends":          base,
					"models":           []any{map[string]any{"id": "fixed", "label": "Fixed", "provider": "wrong"}},
					"additionalModels": []any{map[string]any{"id": "extra", "label": "Extra"}},
				}
				entries := buildSnapshotEntries(func(string) ProviderCatalog {
					t.Error("replacement models and static modes must not discover a native catalog")
					return ProviderCatalog{Error: "unexpected discovery"}
				}, "", map[string]any{id: cfg}, []string{id}, func(LaunchConfig) bool {
					return true
				}, func(map[string]any) []sdk.CatalogModel {
					t.Error("replacement catalog must not read Claude settings or probe its version")
					return nil
				})
				entry := providerSnapshotEntry(t, entries, id)
				if entry["status"] != "ready" {
					t.Fatalf("replacement catalog unavailable: %#v", entry)
				}
				want := []sdk.CatalogModel{
					{ID: "fixed", Label: "Fixed", Provider: id, IsSelectable: true},
					{ID: "extra", Label: "Extra", Provider: id, IsSelectable: true},
				}
				if !reflect.DeepEqual(entry["models"], want) {
					t.Fatalf("replacement models = %#v, want %#v", entry["models"], want)
				}
				if want := GetProviderSpec(base).DefaultModeID; entry["defaultModeId"] != want {
					t.Errorf("static default = %v, want %v", entry["defaultModeId"], want)
				}
				if !reflect.DeepEqual(entry["modes"], GetProviderSpec(base).Modes) {
					t.Fatalf("static modes changed: %#v", entry["modes"])
				}
			})
		}
	}
}
