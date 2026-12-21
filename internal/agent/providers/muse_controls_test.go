package providers

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

type museControlRPC struct {
	calls []struct {
		method string
		params map[string]any
	}
	err error
}

func (r *museControlRPC) Request(_ context.Context, method string, raw any) (json.RawMessage, error) {
	params, _ := raw.(map[string]any)
	r.calls = append(r.calls, struct {
		method string
		params map[string]any
	}{method, params})
	if r.err != nil {
		return nil, r.err
	}
	return json.RawMessage(`{}`), nil
}
func (*museControlRPC) Close() error { return nil }

func TestMuseLiveControlsUseNativeMethodsAndUpdateOnlyOnAcceptance(t *testing.T) {
	rpc := &museControlRPC{}
	s := &MuseSession{conn: rpc, id: "session-1", model: "old", modelProvider: "meta", modeID: "onRequest", thinking: "low"}
	if _, err := s.SetModel(context.Background(), "meta", "new"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMode(context.Background(), "allowAll"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetThinkingLevel(context.Background(), "high"); err != nil {
		t.Fatal(err)
	}
	if len(rpc.calls) != 3 || rpc.calls[0].method != "session/setModel" || rpc.calls[1].method != "session/setApprovalMode" || rpc.calls[2].method != "session/setReasoningEffort" {
		t.Fatalf("calls=%+v", rpc.calls)
	}
	model, _ := rpc.calls[0].params["model"].(map[string]any)
	if rpc.calls[0].params["commandId"] == "" || model["providerId"] != "meta" || model["modelId"] != "new" {
		t.Fatalf("model params=%+v", rpc.calls[0].params)
	}
	if rpc.calls[1].params["mode"] != "allowAll" || rpc.calls[2].params["reasoningEffort"] != "high" {
		t.Fatalf("calls=%+v", rpc.calls)
	}
	state, err := s.GetState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if state.Model.ID != "new" || state.Model.Provider != "meta" || s.modeID != "allowAll" || state.ThinkingLevel != "high" {
		t.Fatalf("state=%+v", state)
	}
}

func TestMuseRejectedLiveControlsKeepAcceptedState(t *testing.T) {
	rpc := &museControlRPC{}
	s := &MuseSession{conn: rpc, id: "session-1", model: "old", modelProvider: "meta", modeID: "onRequest", thinking: "low"}
	if _, err := s.SetModel(context.Background(), "meta", "new"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMode(context.Background(), "allowAll"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetThinkingLevel(context.Background(), "high"); err != nil {
		t.Fatal(err)
	}
	rpc.err = errors.New("rejected by Muse")
	if _, err := s.SetModel(context.Background(), "meta", "bad"); err == nil {
		t.Fatal("model change succeeded")
	}
	if err := s.SetMode(context.Background(), "bad"); err == nil {
		t.Fatal("mode change succeeded")
	}
	if err := s.SetThinkingLevel(context.Background(), "bad"); err == nil {
		t.Fatal("thinking change succeeded")
	}
	state, _ := s.GetState(context.Background())
	if state.Model.ID != "new" || s.modeID != "allowAll" || state.ThinkingLevel != "high" {
		t.Fatalf("rejected values changed state: %+v", state)
	}
}

func TestMuseCompactCommandUsesNativeCompaction(t *testing.T) {
	rpc := &museControlRPC{}
	s := &MuseSession{conn: rpc, id: "session-1", status: "idle", finish: closedSignal(), subs: map[int]func(map[string]any){}, commands: []sdk.SlashCommand{{Name: "compact"}}}
	if err := s.Prompt(context.Background(), "/compact Keep the API summary", nil); err != nil {
		t.Fatal(err)
	}
	if len(rpc.calls) != 1 || rpc.calls[0].method != "session/compact" || rpc.calls[0].params["sessionId"] != "session-1" || rpc.calls[0].params["instructions"] != nil {
		t.Fatalf("calls=%+v", rpc.calls)
	}
}

func TestMuseStartConfigCarriesSystemPromptAndProviderOptions(t *testing.T) {
	config := museSessionConfig(LaunchConfig{SystemPrompt: "Follow host rules", ProviderOptions: map[string]any{"reasoningEffort": "medium", "custom": true}})
	if !reflect.DeepEqual(config, map[string]any{"mcpServers": map[string]any{}}) {
		t.Fatalf("config=%+v", config)
	}
	args, err := museLaunchArgs(nil, map[string]any{"sandbox": map[string]any{"enabled": true, "network": "proxy-only"}, "trustWorkspace": false})
	if err != nil || !reflect.DeepEqual(args, []string{"--sandbox-network", "proxy-only"}) {
		t.Fatalf("args=%v err=%v", args, err)
	}
	if _, err := museLaunchArgs(nil, map[string]any{"trustWorkspace": "yes"}); err == nil {
		t.Fatal("invalid provider option accepted")
	}
	if _, err := museLaunchArgs(nil, map[string]any{"unknown": true}); err == nil {
		t.Fatal("unknown provider option accepted")
	}
}
