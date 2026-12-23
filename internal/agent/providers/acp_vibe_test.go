package providers

import (
	"context"
	"os"
	"reflect"
	"testing"
	"time"
)

func TestVibeWaitsForInitialCommandsAndDistinguishesSkills(t *testing.T) {
	config, capture := optionalACPConfig(t, "mistral-vibe", "gated-commands")
	type opened struct {
		session ManagedSession
		err     error
	}
	done := make(chan opened, 1)
	received := false
	cwd := t.TempDir()
	t.Cleanup(func() {
		_ = os.WriteFile(capture+".release", nil, 0o600)
		if !received {
			select {
			case result := <-done:
				if result.session != nil {
					_ = result.session.Close()
				}
			case <-time.After(15 * time.Second):
				t.Error("Vibe startup did not settle during cleanup")
			}
		}
	})
	go func() {
		session, err := StartProviderSession(LaunchConfig{Provider: "mistral-vibe", ProviderConfig: config, Cwd: cwd})
		done <- opened{session, err}
	}()
	// The peer marks session/new, then withholds its initial inventory. Do not mistake
	// process launch latency for a wait on inventory.
	deadline := time.After(5 * time.Second)
	for {
		if _, err := os.Stat(capture + ".opened"); err == nil {
			break
		}
		select {
		case <-deadline:
			t.Fatal("fixture did not open")
		case <-time.After(10 * time.Millisecond):
		}
	}
	select {
	case result := <-done:
		received = true
		if result.session != nil {
			_ = result.session.Close()
		}
		t.Fatalf("session became ready before its command inventory: %v", result.err)
	case <-time.After(1600 * time.Millisecond):
	}
	if err := os.WriteFile(capture+".release", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	result := <-done
	received = true
	if result.err != nil {
		t.Fatal(result.err)
	}
	defer result.session.Close()
	commands, err := result.session.GetCommands(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(commands) != 2 || commands[0].Kind != "command" || commands[1].Kind != "skill" {
		t.Fatalf("commands = %+v", commands)
	}
}

func TestVibeCatalogUsesPerModelThinkingAndNativePermissionTiers(t *testing.T) {
	config, capture := optionalACPConfig(t, "mistral-vibe", "")
	catalog, err := FetchACPProviderCatalog(t.Context(), "mistral-vibe", config, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var levels [][]string
	for _, model := range catalog.Models {
		ids := []string{}
		for _, option := range model.ThinkingOptions {
			ids = append(ids, option.ID)
		}
		levels = append(levels, ids)
	}
	if !reflect.DeepEqual(levels, [][]string{{"low", "high", "max"}, {"off", "high"}, {}}) {
		t.Fatalf("thinking = %v", levels)
	}
	if catalog.Models[1].DefaultThinkingOptionID != "" || catalog.Models[2].DefaultThinkingOptionID != "" {
		t.Fatalf("inherited unsupported default: %+v", catalog.Models)
	}
	for index, tier := range []string{"safe", "moderate", "moderate", "dangerous"} {
		if catalog.Modes[index].ColorTier != tier || catalog.Modes[index].PermissionTier != tier {
			t.Fatalf("mode = %+v, want color and permission tier %q", catalog.Modes[index], tier)
		}
	}
	if !catalog.Modes[3].IsUnattended {
		t.Fatal("auto-approve should be marked unattended")
	}
	for _, request := range optionalACPRequests(t, capture) {
		if request["method"] == "session/set_config_option" {
			t.Fatalf("discovery cycled models: %+v", request)
		}
	}
}

func TestVibeShellAccumulatesDeltasAndPrefersFinalTranscript(t *testing.T) {
	for _, scenario := range []string{"stream-only", "complete-output"} {
		t.Run(scenario, func(t *testing.T) {
			session, _ := optionalACPSession(t, "mistral-vibe", scenario)
			if err := session.Prompt(t.Context(), "shell", nil); err != nil {
				t.Fatal(err)
			}
			if err := session.WaitForFinish(t.Context()); err != nil {
				t.Fatal(err)
			}
			item := optionalACPTool(t, session, "shell")
			detail, _ := item.Detail.(map[string]any)
			expected := "line1\nline2\n"
			if scenario == "complete-output" {
				expected = "final stdout\nfinal stderr"
			}
			if detail["output"] != expected {
				t.Fatalf("shell = %+v", item)
			}
		})
	}
}

func TestVibeLiveThinkingRejectsOtherModelsLevels(t *testing.T) {
	managed, _ := optionalACPSession(t, "mistral-vibe", "")
	session := managed.(*ACPSession)
	if _, err := session.SetModel(t.Context(), "mistral-vibe", "devstral-small"); err != nil {
		t.Fatal(err)
	}
	if err := session.SetThinkingLevel(t.Context(), "max"); err == nil {
		t.Fatal("accepted a thinking level belonging to another model")
	}
	if err := session.SetThinkingLevel(t.Context(), "off"); err != nil {
		t.Fatal(err)
	}
	if _, err := session.SetModel(t.Context(), "mistral-vibe", "plain"); err != nil {
		t.Fatal(err)
	}
	if session.Capabilities().CanSelectThinking {
		t.Fatal("plain model advertises thinking")
	}
}

func TestVibePermissionPreservesToolDetailsAndExactChoice(t *testing.T) {
	session, capture := optionalACPSession(t, "mistral-vibe", "permission")
	if err := session.Prompt(t.Context(), "shell", nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	for len(session.PendingPermissions()) == 0 {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	request := session.PendingPermissions()[0]
	detail, _ := request["detail"].(map[string]any)
	if detail["command"] != "printf lines" || detail["output"] != "line1\nline2\n" {
		t.Fatalf("permission lost details: %+v", request)
	}
	if err := session.RespondToPermission(request["id"].(string), map[string]any{"behavior": "allow", "selectedActionId": "always"}); err != nil {
		t.Fatal(err)
	}
	if err := session.WaitForFinish(ctx); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, response := range optionalACPRequests(t, capture) {
		if response["id"] != "permission" {
			continue
		}
		result := response["result"].(map[string]any)
		outcome := result["outcome"].(map[string]any)
		if outcome["optionId"] != "always" {
			t.Fatalf("wrong choice = %+v", response)
		}
		found = true
	}
	if !found {
		t.Fatal("native approval response missing")
	}
}
