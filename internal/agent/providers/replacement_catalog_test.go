package providers

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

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
	for _, base := range []string{"pi", "acp"} {
		for _, failure := range []bool{false, true} {
			name := base + "/ready"
			if failure {
				name = base + "/error"
			}
			t.Run(name, func(t *testing.T) {
				const id = "dynamic-profile"
				cfg := map[string]any{
					"extends": base,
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

func TestReplacementCatalogWithStaticModesSkipsDiscovery(t *testing.T) {
	for _, base := range []string{"claude", "codex", "opencode", "omp"} {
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
				if !reflect.DeepEqual(entry["modes"], GetProviderSpec(base).Modes) {
					t.Fatalf("static modes changed: %#v", entry["modes"])
				}
			})
		}
	}
}
