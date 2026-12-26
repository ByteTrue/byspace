package providers

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// Payloads follow pinned a657c855's kiro-acp-agent.ts and acp-agent.test.ts:4039.
// Exercise the actual notification dispatcher and command listing, not just the mapper.
func kiroCommandsNotification(t *testing.T, s *ACPSession, params string) {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal([]byte(params), &payload); err != nil {
		t.Fatal(err)
	}
	s.handleNotificationOrRequest("_kiro.dev/commands/available", nil, map[string]any{"params": payload})
}

func assertKiroCommands(t *testing.T, s *ACPSession, want []sdk.SlashCommand) {
	t.Helper()
	got, err := s.GetCommands(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %#v, want %#v", got, want)
	}
}

func TestKiroCommandsEmptyInventoryReplacesCommandsAndSkills(t *testing.T) {
	s := &ACPSession{provider: "kiro", sessionID: "session-1"}
	kiroCommandsNotification(t, s, `{
		"sessionId": "session-1",
		"commands": [{"name": "/agent", "description": "Select or list available agents", "meta": {"hint": "swap <name>"}}],
		"prompts": [{"name": "agent-sync-doctor", "description": "Hand off Claude or Codex state across Macs", "serverName": "skill:config", "meta": {"hint": "<path>"}}],
		"tools": [{"name": "code", "description": "Code intelligence", "source": "built-in"}]
	}`)
	assertKiroCommands(t, s, []sdk.SlashCommand{
		{Name: "agent", Description: "Select or list available agents", ArgumentHint: "swap <name>", Kind: "command", Source: "acp"},
		{Name: "agent-sync-doctor", Description: "Hand off Claude or Codex state across Macs", ArgumentHint: "<path>", Kind: "skill", Source: "acp"},
	})

	kiroCommandsNotification(t, s, `{"sessionId":"session-1","commands":[],"prompts":[]}`)
	assertKiroCommands(t, s, []sdk.SlashCommand{})
}

// Session scoping matches the pinned acp-agent.test.ts:4085 regression.
func TestKiroCommandsIgnoreOtherSessionInventories(t *testing.T) {
	for _, tt := range []struct {
		name    string
		payload string
	}{
		{"populated", `{"sessionId":"other-session","commands":[{"name":"/foreign"}],"prompts":[]}`},
		{"empty", `{"sessionId":"other-session","commands":[],"prompts":[]}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := &ACPSession{provider: "kiro", sessionID: "session-1"}
			kiroCommandsNotification(t, s, `{"sessionId":"session-1","commands":[{"name":"/agent"}],"prompts":[]}`)
			want := []sdk.SlashCommand{{Name: "agent", Kind: "command", Source: "acp"}}
			assertKiroCommands(t, s, want)

			kiroCommandsNotification(t, s, tt.payload)
			assertKiroCommands(t, s, want)
		})
	}
}

func TestKiroCommandsAcceptInventoryBeforeSessionResponse(t *testing.T) {
	for _, tt := range []struct{ name, sessionID string }{
		{"before response", ""},
		{"after response", "session-1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &ACPSession{provider: "kiro", sessionID: tt.sessionID}
				kiroCommandsNotification(t, s, `{"sessionId":"session-1","commands":[{"name":"/agent"}],"prompts":[]}`)
				// session/new can resolve after the inventory notification.
				s.sessionID = "session-1"
				assertKiroCommands(t, s, []sdk.SlashCommand{{Name: "agent", Kind: "command", Source: "acp"}})
				kiroCommandsNotification(t, s, `{"sessionId":"other-session","commands":[],"prompts":[]}`)
				assertKiroCommands(t, s, []sdk.SlashCommand{{Name: "agent", Kind: "command", Source: "acp"}})
			})
		})
	}
}

func TestKiroCommandsUnscopedInventoriesRemainCompatible(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &ACPSession{provider: "kiro", sessionID: "session-1"}
		kiroCommandsNotification(t, s, `{"commands":[{"name":"/agent"}],"prompts":[]}`)
		assertKiroCommands(t, s, []sdk.SlashCommand{{Name: "agent", Kind: "command", Source: "acp"}})

		kiroCommandsNotification(t, s, `{"commands":[],"prompts":[{"name":"review","serverName":"skill:review","meta":{"hint":"<path>"}}]}`)
		assertKiroCommands(t, s, []sdk.SlashCommand{{Name: "review", Kind: "skill", ArgumentHint: "<path>", Source: "acp"}})

		kiroCommandsNotification(t, s, `{"commands":[],"prompts":[]}`)
		assertKiroCommands(t, s, []sdk.SlashCommand{})
	})
}

func TestKiroCommandsStartupWaitIgnoresOtherSessionsAndSettlesOnEmptyInventory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &ACPSession{provider: "kiro", preset: "kiro", sessionID: "session-1"}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		listed := make(chan []sdk.SlashCommand, 1)
		go func() {
			commands, err := s.GetCommands(ctx)
			if err != nil {
				t.Error(err)
			}
			listed <- commands
		}()
		synctest.Wait()

		for _, tt := range []struct{ payload string }{
			{`{"sessionId":"other-session","commands":[{"name":"/foreign"}],"prompts":[]}`},
			{`{"sessionId":"other-session","commands":[],"prompts":[]}`},
		} {
			kiroCommandsNotification(t, s, tt.payload)
			// Advance beyond the quiet window without reaching Kiro's startup timeout.
			time.Sleep(time.Second)
			synctest.Wait()
			select {
			case commands := <-listed:
				t.Fatalf("other session settled startup listing with %#v", commands)
			default:
			}
		}

		kiroCommandsNotification(t, s, `{"sessionId":"session-1","commands":[],"prompts":[]}`)
		// Listing polls for readiness; it must not wait out the 600ms quiet window.
		time.Sleep(100 * time.Millisecond)
		synctest.Wait()
		select {
		case commands := <-listed:
			if !reflect.DeepEqual(commands, []sdk.SlashCommand{}) {
				t.Fatalf("commands = %#v, want empty inventory", commands)
			}
		default:
			t.Fatal("matching empty inventory did not settle startup listing")
		}
	})
}
