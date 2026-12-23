package providers

import (
	"context"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestOMPAvailableCommandsUpdateRefreshesCache(t *testing.T) {
	s := &OMPManagedSession{commands: []sdk.SlashCommand{}, finish: closedSignal(), subs: map[int]func(map[string]any){}}
	events := make(chan map[string]any, 1)
	s.OnEvent(func(event map[string]any) { events <- event })
	s.handleEvent(map[string]any{"type": "available_commands_update", "commands": []any{map[string]any{"name": "deploy", "description": "Deploy app", "source": "extension", "input": map[string]any{"hint": "[env]"}}}})
	commands, err := s.GetCommands(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(commands) != 1 || commands[0].Name != "deploy" || commands[0].ArgumentHint != "[env]" {
		t.Fatalf("commands=%+v", commands)
	}
	select {
	case event := <-events:
		if event["type"] != "commands_updated" {
			t.Fatalf("event=%#v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("commands update not emitted")
	}
}
