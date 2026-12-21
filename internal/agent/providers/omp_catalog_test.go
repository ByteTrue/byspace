package providers

import (
	"context"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"time"
)

func TestMapOMPAvailableModels(t *testing.T) {
	s := &OMPManagedSession{providerID: "byomp"}
	s.transport = &ompTestTransport{response: map[string]any{"models": []any{
		map[string]any{"provider": "anthropic", "id": "sonnet", "name": "Claude Sonnet", "reasoning": true, "contextWindow": float64(200000), "thinking": map[string]any{"efforts": []any{"low", "high"}, "defaultLevel": "high"}},
		map[string]any{"provider": "openai", "id": "gpt", "name": "GPT", "reasoning": false},
	}}}
	models, err := s.GetAvailableModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0].ID != "anthropic/sonnet" || models[0].Provider != "byomp" || models[0].ContextWindowMaxTokens != 200000 {
		t.Fatalf("models = %+v", models)
	}
	if models[0].DefaultThinkingOptionID != "high" || len(models[0].ThinkingOptions) != 3 {
		t.Fatalf("thinking options = %+v", models[0])
	}
	if len(models[1].ThinkingOptions) != 0 {
		t.Fatalf("non-reasoning model has thinking options: %+v", models[1])
	}
}

type ompTestTransport struct {
	response map[string]any
	requests chan map[string]any
	sends    chan map[string]any
}

func (*ompTestTransport) OnEvent(func(map[string]any)) func() { return func() {} }
func (*ompTestTransport) Done() <-chan struct{}               { return make(chan struct{}) }
func (*ompTestTransport) Err() error                          { return nil }
func (*ompTestTransport) Close() error                        { return nil }
func (t *ompTestTransport) Send(message map[string]any) error {
	if t.sends != nil {
		t.sends <- message
	}
	return nil
}
func (t *ompTestTransport) Request(_ context.Context, request map[string]any) (map[string]any, error) {
	if t.requests != nil {
		t.requests <- request
	}
	return t.response, nil
}

func TestOMPStateMapsNativeModelAndCounters(t *testing.T) {
	transport := &ompTestTransport{response: map[string]any{"sessionId": "session-7", "model": map[string]any{"provider": "anthropic", "id": "sonnet", "name": "Claude Sonnet"}, "thinkingLevel": "high", "isStreaming": true, "isCompacting": true, "sessionName": "work", "messageCount": float64(9), "queuedMessageCount": float64(2)}}
	s := &OMPManagedSession{transport: transport, providerID: "byomp", model: "anthropic/sonnet", status: "idle", thinking: "medium"}
	state, err := s.GetState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if state.SessionID != "session-7" || state.Model.Provider != "anthropic" || state.Model.ID != "sonnet" || state.ThinkingLevel != "high" || !state.IsStreaming || !state.IsCompacting || state.MessageCount != 9 || state.PendingMessageCount != 2 {
		t.Fatalf("state = %+v", state)
	}
}

func TestOMPCommandsIncludeRequiredArgumentHint(t *testing.T) {
	transport := &ompTestTransport{response: map[string]any{"commands": []any{map[string]any{"name": "review", "description": "Review changes", "source": "extension", "input": map[string]any{"hint": "[path]"}}}}}
	s := &OMPManagedSession{transport: transport}
	commands, err := s.GetCommands(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(commands) != 1 || commands[0].Name != "review" || commands[0].ArgumentHint != "[path]" || commands[0].Source != "extension" {
		t.Fatalf("commands = %+v", commands)
	}
}

func TestOMPDenyPermissionSendsNativeDenyValue(t *testing.T) {
	transport := &ompTestTransport{sends: make(chan map[string]any, 1)}
	s := &OMPManagedSession{transport: transport, pendingPermissions: map[string]map[string]any{}}
	request, ok := mapOMPUIRequest(map[string]any{"id": "approval-deny", "method": "select", "title": "Allow tool: bash", "options": []any{"Approve Once", "Deny"}})
	if !ok {
		t.Fatal("tool approval was not mapped")
	}
	if request["method"] != "select" {
		t.Fatalf("method missing from mapped request: %#v", request)
	}
	s.pendingPermissions["approval-deny"] = request
	if err := s.RespondToPermission("approval-deny", map[string]any{"behavior": "deny", "selectedActionId": "option-1"}); err != nil {
		t.Fatal(err)
	}
	wire := <-transport.sends
	if wire["value"] != "Deny" || wire["cancelled"] != nil {
		t.Fatalf("deny response = %#v", wire)
	}
}

func TestOMPUnknownUIRequestIsNotMappedAsPermission(t *testing.T) {
	if _, ok := mapOMPUIRequest(map[string]any{"id": "status-1", "method": "setStatus", "message": "working"}); ok {
		t.Fatal("setStatus became a pending permission")
	}
	if _, ok := mapOMPUIRequest(map[string]any{"id": "notify-1", "method": "notify", "message": "done"}); ok {
		t.Fatal("notify became a pending permission")
	}
}

func TestOMPQuestionRequestsMapAnswersToNativeResponses(t *testing.T) {
	transport := &ompTestTransport{sends: make(chan map[string]any, 2)}
	s := &OMPManagedSession{transport: transport, pendingPermissions: map[string]map[string]any{}}
	request, ok := mapOMPUIRequest(map[string]any{"id": "q1", "method": "select", "title": "Choose", "options": []any{"A", "B"}})
	if !ok || request["kind"] != "question" {
		t.Fatalf("request=%#v", request)
	}
	s.pendingPermissions["q1"] = request
	if err := s.RespondToPermission("q1", map[string]any{"behavior": "allow", "updatedInput": map[string]any{"answers": map[string]any{"Response": "B"}}}); err != nil {
		t.Fatal(err)
	}
	wire := <-transport.sends
	if wire["value"] != "B" {
		t.Fatalf("wire=%#v", wire)
	}
	confirm, _ := mapOMPUIRequest(map[string]any{"id": "q2", "method": "confirm", "title": "Proceed?"})
	s.pendingPermissions["q2"] = confirm
	if err := s.RespondToPermission("q2", map[string]any{"behavior": "allow", "updatedInput": map[string]any{"answers": map[string]any{"Response": "No"}}}); err != nil {
		t.Fatal(err)
	}
	wire = <-transport.sends
	if wire["confirmed"] != false {
		t.Fatalf("confirm wire=%#v", wire)
	}
}

func TestOMPNotifyBecomesTimelineNotification(t *testing.T) {
	s := &OMPManagedSession{finish: closedSignal(), subs: map[int]func(map[string]any){}}
	s.handleEvent(map[string]any{"type": "extension_ui_request", "id": "n1", "method": "notify", "message": "Background work finished", "notifyType": "warning"})
	entries := s.Timeline()
	if len(entries) != 1 || entries[0].Item.Type != "notification" || entries[0].Item.Level != "warning" || entries[0].Item.Message != "Background work finished" {
		t.Fatalf("timeline=%+v", entries)
	}
}

func TestOMPUnsupportedFormIsCancelledWithoutPendingPermission(t *testing.T) {
	transport := &ompTestTransport{sends: make(chan map[string]any, 1)}
	s := &OMPManagedSession{transport: transport, pendingPermissions: map[string]map[string]any{}, finish: closedSignal(), subs: map[int]func(map[string]any){}}
	s.handleEvent(map[string]any{"type": "extension_ui_request", "id": "form-1", "method": "form", "html": `<form><button>Continue</button></form>`})
	wire := <-transport.sends
	if wire["type"] != "extension_ui_response" || wire["id"] != "form-1" || wire["cancelled"] != true {
		t.Fatalf("unsupported form response = %#v", wire)
	}
	if pending := s.PendingPermissions(); len(pending) != 0 {
		t.Fatalf("unsupported form left pending permissions: %#v", pending)
	}
}

func TestOMPCompleteAndUserMessagesUseStreamTimelineEvents(t *testing.T) {
	s := &OMPManagedSession{finish: closedSignal(), subs: map[int]func(map[string]any){}, timeline: []sdk.TimelineEntry{}, frames: sdk.NewStreamFrames(nil), toolIndex: map[string]int{}, toolArgs: map[string]any{}, activeTextIdx: -1, activeThinkIdx: -1}
	s.handleEvent(map[string]any{"type": "message_end", "message": map[string]any{"role": "user", "content": "hello"}})
	if len(s.Timeline()) != 1 {
		t.Fatal("user message missing")
	}
	// The callback contract uses byspace_stream_timeline for persisted rows as well as deltas.
	var got map[string]any
	subs := map[int]func(map[string]any){0: func(event map[string]any) { got = event }}
	s.mu.Lock()
	s.subs = subs
	s.mu.Unlock()
	s.handleEvent(map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "responseId": "r1", "content": []any{map[string]any{"type": "text", "text": "answer"}}}})
	if got == nil || got["type"] != "byspace_stream_timeline" {
		t.Fatalf("event=%#v", got)
	}
}

func TestOMPFastModeUsesNativeRPC(t *testing.T) {
	transport := &ompTestTransport{requests: make(chan map[string]any, 1)}
	s := &OMPManagedSession{transport: transport}
	s.SetFeatureValues(map[string]any{"fast_mode": true})
	select {
	case request := <-transport.requests:
		if request["type"] != "set_fast_mode" || request["enabled"] != true {
			t.Fatalf("request = %#v", request)
		}
	case <-time.After(time.Second):
		t.Fatal("fast mode RPC not sent")
	}
}

func TestOMPUsageReadsNativeSessionStats(t *testing.T) {
	transport := &ompTestTransport{response: map[string]any{"tokens": map[string]any{"input": float64(120), "output": float64(30), "cacheRead": float64(40)}, "cost": float64(0.02), "contextUsage": map[string]any{"tokens": float64(150), "contextWindow": float64(1000)}}}
	s := &OMPManagedSession{transport: transport}
	usage := s.Usage(context.Background())
	if usage == nil || usage.InputTokens != 120 || usage.OutputTokens != 30 || usage.CachedInputTokens != 40 || usage.TotalCostUSD != 0.02 || usage.ContextWindowUsedTokens == nil || *usage.ContextWindowUsedTokens != 150 {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestOMPProviderSpecIsOptInNativeProtocol(t *testing.T) {
	spec := GetProviderSpec("omp")
	if spec.Protocol != "omp-rpc" || spec.DefaultModeID != "full" || len(spec.Modes) != 3 {
		t.Fatalf("OMP spec = %+v", spec)
	}
	if spec.DefaultArgs[len(spec.DefaultArgs)-1] != "rpc" {
		t.Fatalf("OMP launch args = %+v", spec.DefaultArgs)
	}
	if strings.Contains(strings.Join(spec.DefaultArgs, " "), "--acp") {
		t.Fatalf("OMP spec masquerades as ACP: %+v", spec)
	}
}

func TestOMPLaunchArgsIncludeApprovalModeByProviderMode(t *testing.T) {
	for mode, want := range map[string]string{"full": "yolo", "write": "write", "ask": "always-ask"} {
		args, err := ompApprovalArgs(mode)
		resolved := ""
		if len(args) == 2 {
			resolved = args[1]
		}
		if err != nil || resolved != want {
			t.Fatalf("mode %s = %q, %v", mode, resolved, err)
		}
	}
}
