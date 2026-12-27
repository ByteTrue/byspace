package providers

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func acpModelSelectorConfig(t *testing.T, failure string) map[string]any {
	t.Helper()
	script, err := filepath.Abs("testdata/acp-model-selector.cjs")
	if err != nil {
		t.Fatal(err)
	}
	if failure == "" {
		failure = "ok"
	}
	launcher, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	launcher, err = filepath.Abs(launcher)
	if err != nil {
		t.Fatal(err)
	}
	command := []any{launcher, script, failure}
	for _, argument := range command {
		if strings.TrimSpace(argument.(string)) == "" {
			t.Fatal("blank fixture argument")
		}
	}
	for _, file := range []string{launcher, script} {
		if info, err := os.Stat(file); err != nil || info.IsDir() || !filepath.IsAbs(file) {
			t.Fatalf("invalid fixture file %q: %v", file, err)
		}
	}
	home := t.TempDir()
	return map[string]any{"extends": "acp", "command": command, "env": map[string]any{"HOME": home, "USERPROFILE": home}}
}

func TestACPModelSelectorCatalogNonFirstDefault(t *testing.T) {
	for _, provider := range []string{"agy", "antigravity"} {
		for _, scenario := range []string{"default-middle", "default-last", "default-no-effort"} {
			t.Run(provider+"/"+scenario, func(t *testing.T) {
				catalog, err := FetchACPProviderCatalog(t.Context(), provider, acpModelSelectorConfig(t, scenario), t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				wantDefault := map[string]string{"default-middle": "claude-opus-5-5", "default-last": "custom-high", "default-no-effort": "gemini-pro-orchestrator-neon"}[scenario]
				wantIDs := []string{"gemini-4-neon", "gemini-4-carbon", "gemini-pro-orchestrator-neon", "claude-opus-5-5", "custom", "custom-high"}
				wantLevels := [][]string{{"low", "medium", "high", "xhigh"}, {"low", "medium", "high"}, {}, {"low", "medium", "high"}, {"low", "high"}, {"medium"}}
				wantDefaults := []string{"high", "high", "", "medium", "low", "medium"}
				if len(catalog.Models) != len(wantIDs) {
					t.Fatalf("canonical inventory = %+v", catalog.Models)
				}
				for i, model := range catalog.Models {
					levels := []string{}
					for _, option := range model.ThinkingOptions {
						levels = append(levels, option.ID)
					}
					if model.ID != wantIDs[i] || model.IsDefault != (model.ID == wantDefault) || !reflect.DeepEqual(levels, wantLevels[i]) || model.DefaultThinkingOptionID != wantDefaults[i] {
						t.Fatalf("%s: model = %+v, thinking = %v; want %s/%v/%s (opening %s)", scenario, model, levels, wantIDs[i], wantLevels[i], wantDefaults[i], wantDefault)
					}
				}
			})
		}
	}
}

func TestACPModelSelectorKimiSingleModelIsReadOnly(t *testing.T) {
	config := acpModelSelectorConfig(t, "single-model")
	mutations := filepath.Join(t.TempDir(), "mutations")
	config["env"].(map[string]any)["SELECTOR_PROBE_READY"] = mutations
	catalog, err := FetchACPProviderCatalog(t.Context(), "kimi", config, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mutations); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("single-model discovery sent a mutating request: %v", err)
	}
	if len(catalog.Models) != 1 {
		t.Fatalf("single-model catalog = %+v", catalog.Models)
	}
	model := catalog.Models[0]
	var levels []string
	for _, option := range model.ThinkingOptions {
		levels = append(levels, option.ID)
	}
	if model.ID != "gemini-4-carbon" || !model.IsDefault || model.DefaultThinkingOptionID != "high" || !reflect.DeepEqual(levels, []string{"low", "medium", "high"}) {
		t.Fatalf("opening options were not preserved: %+v", model)
	}
}

func TestACPModelSelectorKimiIsolatesRejectedModels(t *testing.T) {
	for _, scenario := range []string{"kimi-reject-sibling", "kimi-reject-opening", "unacknowledged", "unchanged"} {
		t.Run(scenario, func(t *testing.T) {
			catalog, err := FetchACPProviderCatalog(t.Context(), "kimi", acpModelSelectorConfig(t, scenario), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			wantIDs := []string{"gemini-4-neon", "gemini-4-carbon", "gemini-pro-orchestrator-neon", "claude-opus-5-5", "custom", "custom-high"}
			wantLevels := [][]string{{"low", "medium", "high", "xhigh"}, {}, {}, {"low", "medium", "high"}, {"low", "high"}, {"medium"}}
			wantDefaults := []string{"high", "", "", "medium", "low", "medium"}
			opening := "gemini-4-neon"
			if scenario == "kimi-reject-opening" {
				opening = "gemini-4-carbon"
				wantLevels[1] = []string{"low", "medium", "high"}
				wantDefaults[1] = "high"
			}
			if len(catalog.Models) != len(wantIDs) {
				t.Fatalf("models = %+v", catalog.Models)
			}
			for i, model := range catalog.Models {
				levels := []string{}
				for _, option := range model.ThinkingOptions {
					levels = append(levels, option.ID)
				}
				if model.ID != wantIDs[i] || model.IsDefault != (model.ID == opening) || !reflect.DeepEqual(levels, wantLevels[i]) || model.DefaultThinkingOptionID != wantDefaults[i] {
					t.Fatalf("model = %+v, thinking = %v; want %s/%v/%s", model, levels, wantIDs[i], wantLevels[i], wantDefaults[i])
				}
			}
		})
	}
}

func TestACPModelSelectorKimiPropagatesInterruption(t *testing.T) {
	for _, interruption := range []string{"cancel", "deadline"} {
		t.Run(interruption, func(t *testing.T) {
			config := acpModelSelectorConfig(t, "stall")
			ready := filepath.Join(t.TempDir(), "probe-ready")
			config["env"].(map[string]any)["SELECTOR_PROBE_READY"] = ready
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			result := make(chan error, 1)
			go func() {
				_, err := FetchACPProviderCatalog(ctx, "kimi", config, t.TempDir())
				result <- err
			}()
			// Do not mistake a startup timeout for an interrupted model probe.
			for {
				if _, err := os.Stat(ready); err == nil {
					break
				}
				select {
				case err := <-result:
					t.Fatalf("fixture did not reach the model probe: %v", err)
				case <-time.After(10 * time.Millisecond):
				}
			}
			want := context.DeadlineExceeded
			if interruption == "cancel" {
				want = context.Canceled
				cancel()
			}
			if err := <-result; !errors.Is(err, want) {
				t.Fatalf("interrupted probe = %v, want %v", err, want)
			}
		})
	}
}

func TestACPModelSelectorCatalogRequiresConfirmedRestore(t *testing.T) {
	for _, provider := range []string{"agy", "antigravity"} {
		for _, scenario := range []string{"restore-reject", "restore-unacknowledged", "restore-unchanged"} {
			t.Run(provider+"/"+scenario, func(t *testing.T) {
				_, err := FetchACPProviderCatalog(t.Context(), provider, acpModelSelectorConfig(t, scenario), t.TempDir())
				if err == nil || !strings.Contains(err.Error(), "restore opening model") {
					t.Fatalf("unconfirmed restore was accepted: %v", err)
				}
			})
		}
	}
}

func TestACPModelSelectorCatalogPrefersCanonicalInventory(t *testing.T) {
	for _, provider := range []string{"agy", "antigravity", "generic-acp"} {
		t.Run(provider, func(t *testing.T) {
			catalog, err := FetchACPProviderCatalog(t.Context(), provider, acpModelSelectorConfig(t, ""), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, model := range catalog.Models {
				ids = append(ids, model.ID)
			}
			want := []string{"gemini-4-neon", "gemini-4-carbon", "gemini-pro-orchestrator-neon", "claude-opus-5-5", "custom", "custom-high"}
			if !reflect.DeepEqual(ids, want) {
				t.Fatalf("model picker = %v, want canonical inventory %v", ids, want)
			}
			if catalog.Models[0].Label != "Gemini 4 Neon" || !catalog.Models[0].IsDefault || catalog.Models[1].IsDefault {
				t.Fatalf("canonical labels/defaults = %+v", catalog.Models)
			}
		})
	}
}

func TestACPModelSelectorPrefersModelIDInSharedCategory(t *testing.T) {
	config := acpModelSelectorConfig(t, "shared-category")
	catalog, err := FetchACPProviderCatalog(t.Context(), "antigravity", config, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Models) != 6 || catalog.Models[0].ID != "gemini-4-neon" {
		t.Fatalf("shared-category model picker = %+v", catalog.Models)
	}
	session, err := StartProviderSession(LaunchConfig{Provider: "antigravity", ProviderConfig: config, Cwd: t.TempDir(), Model: "claude-opus-5-5"})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	requireACPSelectorState(t, session, "claude-opus-5-5", "medium")
}

func TestACPModelSelectorCatalogUsesEachModelsThinking(t *testing.T) {
	for _, provider := range []string{"agy", "antigravity"} {
		t.Run(provider, func(t *testing.T) {
			catalog, err := FetchACPProviderCatalog(t.Context(), provider, acpModelSelectorConfig(t, "ok"), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			wantLevels := [][]string{{"low", "medium", "high", "xhigh"}, {"low", "medium", "high"}, {}, {"low", "medium", "high"}, {"low", "high"}, {"medium"}}
			wantDefaults := []string{"high", "high", "", "medium", "low", "medium"}
			for i, model := range catalog.Models {
				ids := []string{}
				for _, option := range model.ThinkingOptions {
					ids = append(ids, option.ID)
				}
				if !reflect.DeepEqual(ids, wantLevels[i]) || model.DefaultThinkingOptionID != wantDefaults[i] {
					t.Fatalf("%s thinking = %v/%s", model.ID, ids, model.DefaultThinkingOptionID)
				}
			}
		})
	}
}

func TestACPModelSelectorCatalogReportsUnsuccessfulSwitch(t *testing.T) {
	for _, failure := range []string{"reject", "unacknowledged", "unchanged"} {
		t.Run(failure, func(t *testing.T) {
			catalog, err := FetchACPProviderCatalog(t.Context(), "antigravity", acpModelSelectorConfig(t, failure), t.TempDir())
			if err == nil || len(catalog.Models) == 0 || catalog.Models[0].ID != "gemini-4-neon" {
				t.Fatalf("failed switch catalog = %+v, err=%v; want error and preserved advertised models", catalog, err)
			}
		})
	}
}

func TestACPModelSelectorLaunchAndLegacySelection(t *testing.T) {
	for _, provider := range []string{"agy", "antigravity"} {
		for _, tc := range []struct{ requested, model, thinking string }{
			{"gemini-4-carbon", "gemini-4-carbon", "high"},
			{"gemini-pro-orchestrator-neon", "gemini-pro-orchestrator-neon", ""},
			{"claude-opus-5-5-low", "claude-opus-5-5", "low"},
			{"claude-opus-5-5-xhigh", "claude-opus-5-5", "medium"},
			{"custom-high", "custom-high", "medium"},
		} {
			t.Run(provider+"/"+tc.requested, func(t *testing.T) {
				session, err := StartProviderSession(LaunchConfig{Provider: provider, ProviderConfig: acpModelSelectorConfig(t, "ok"), Cwd: t.TempDir(), Model: tc.requested})
				if err != nil {
					t.Fatal(err)
				}
				defer session.Close()
				requireACPSelectorState(t, session, tc.model, tc.thinking)
			})
		}
	}
}

func TestACPModelSelectorResumedSelection(t *testing.T) {
	for _, provider := range []string{"agy", "antigravity"} {
		for _, tc := range []struct{ requested, model, thinking string }{
			{"claude-opus-5-5-low", "claude-opus-5-5", "low"},
			{"custom-high", "custom-high", "medium"},
			{"gemini-pro-orchestrator-neon", "gemini-pro-orchestrator-neon", ""},
		} {
			t.Run(provider+"/"+tc.requested, func(t *testing.T) {
				session, err := StartProviderSession(LaunchConfig{Provider: provider, ProviderConfig: acpModelSelectorConfig(t, "ok"), Cwd: t.TempDir(), SessionHandle: "selector-session", Model: tc.requested})
				if err != nil {
					t.Fatal(err)
				}
				defer session.Close()
				requireACPSelectorState(t, session, tc.model, tc.thinking)
			})
		}
	}
}

func TestACPModelSelectorLiveSelection(t *testing.T) {
	for _, provider := range []string{"agy", "antigravity", "generic-acp"} {
		t.Run(provider, func(t *testing.T) {
			session, err := StartProviderSession(LaunchConfig{Provider: provider, ProviderConfig: acpModelSelectorConfig(t, "ok"), Cwd: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			requireACPSelectorState(t, session, "gemini-4-neon", "high")
			for _, tc := range []struct{ model, thinking string }{{"claude-opus-5-5", "medium"}, {"gemini-pro-orchestrator-neon", ""}, {"custom-high", "medium"}} {
				selected, err := session.SetModel(t.Context(), provider, tc.model)
				if err != nil {
					t.Fatal(err)
				}
				if selected.ID != tc.model {
					t.Fatalf("selected model = %+v", selected)
				}
				requireACPSelectorState(t, session, tc.model, tc.thinking)
			}
			if provider == "generic-acp" {
				if _, err := session.SetModel(t.Context(), provider, "claude-opus-5-5-low"); err == nil {
					t.Fatal("generic ACP accepted Antigravity legacy syntax")
				}
			} else {
				if _, err := session.SetModel(t.Context(), provider, "claude-opus-5-5-low"); err != nil {
					t.Fatal(err)
				}
				requireACPSelectorState(t, session, "claude-opus-5-5", "low")
			}
			if _, err := session.SetModel(t.Context(), provider, "missing-low"); err == nil {
				t.Fatal("accepted missing legacy base")
			}
			if _, err := session.SetModel(t.Context(), provider, "gemini-4-carbon-max"); err == nil {
				t.Fatal("accepted non-reference suffix")
			}
		})
	}
}

func TestACPModelSelectorConformanceUsesCanonicalInventory(t *testing.T) {
	report := RunACPConformance(t.Context(), "antigravity", acpModelSelectorConfig(t, "ok"))
	if !report.Passed() {
		t.Fatalf("canonical selector conformance: %+v", report.Results)
	}
	requireACPConformanceStatus(t, report, "model", ACPCheckPass)
	requireACPConformanceStatus(t, report, "thinking", ACPCheckPass)
}

func TestACPModelSelectorNativeOnlyCompatibility(t *testing.T) {
	for _, provider := range []string{"agy", "antigravity", "generic-acp"} {
		t.Run(provider, func(t *testing.T) {
			config := acpModelSelectorConfig(t, "native-only")
			catalog, err := FetchACPProviderCatalog(t.Context(), provider, config, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if len(catalog.Models) != 2 || catalog.Models[1].ID != "custom-high" || !catalog.Models[1].IsDefault {
				t.Fatalf("native-only catalog = %+v", catalog.Models)
			}
			session, err := StartProviderSession(LaunchConfig{Provider: provider, ProviderConfig: config, Cwd: t.TempDir(), Model: "custom-high"})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			requireACPSelectorState(t, session, "custom-high", "")
			if _, err := session.SetModel(t.Context(), provider, "custom"); err != nil {
				t.Fatal(err)
			}
			requireACPSelectorState(t, session, "custom", "")
			if CapabilitiesFor(provider, session).CanSelectThinking {
				t.Fatal("native-only provider advertised thinking")
			}
		})
	}
}

func TestACPModelSelectorRejectsUnconfirmedLaunchAndLiveSelection(t *testing.T) {
	for _, failure := range []string{"reject", "unacknowledged", "unchanged"} {
		t.Run(failure, func(t *testing.T) {
			config := acpModelSelectorConfig(t, failure)
			session, err := StartProviderSession(LaunchConfig{Provider: "agy", ProviderConfig: config, Cwd: t.TempDir(), Model: "gemini-4-carbon"})
			if err == nil {
				_ = session.Close()
				t.Fatal("unconfirmed launch succeeded")
			}
			session, err = StartProviderSession(LaunchConfig{Provider: "agy", ProviderConfig: config, Cwd: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			if _, err := session.SetModel(t.Context(), "agy", "gemini-4-carbon"); err == nil {
				t.Fatal("unconfirmed live model switch succeeded")
			}
			requireACPSelectorState(t, session, "gemini-4-neon", "high")
		})
	}
}

func requireACPSelectorState(t *testing.T, session ManagedSession, model, thinking string) {
	t.Helper()
	state, err := session.GetState(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if state.Model == nil || state.Model.ID != model || state.ThinkingLevel != thinking {
		t.Fatalf("state = %+v, model = %+v; want %s/%s", state, state.Model, model, thinking)
	}
}
