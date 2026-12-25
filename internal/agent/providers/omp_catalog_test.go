package providers

import (
	"context"
	"reflect"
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
	transport := &ompTestTransport{response: map[string]any{"sessionId": "session-7", "sessionFile": "session-7.jsonl", "model": map[string]any{"provider": "anthropic", "id": "sonnet", "name": "Claude Sonnet"}, "thinkingLevel": "high", "isStreaming": true, "isCompacting": true, "sessionName": "work", "messageCount": float64(9), "queuedMessageCount": float64(2)}}
	s := &OMPManagedSession{transport: transport, providerID: "byomp", model: "anthropic/sonnet", status: "idle", thinking: "medium"}
	state, err := s.GetState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if state.SessionID != "session-7" || state.SessionFile != "session-7.jsonl" || state.Model.Provider != "anthropic" || state.Model.ID != "sonnet" || state.ThinkingLevel != "high" || !state.IsStreaming || !state.IsCompacting || state.MessageCount != 9 || state.PendingMessageCount != 2 {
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

func TestOMPApprovalMapsToolArgumentsScopesAndDefaultAction(t *testing.T) {
	request, ok := mapOMPUIRequest(map[string]any{
		"id": "approval-1", "method": "select", "title": "Allow tool: bash",
		"toolName": "bash", "toolInput": map[string]any{"command": "git status", "cwd": "/repo"},
		"options": []any{"Approve Once", "Approve for Session", "Deny"},
	})
	if !ok {
		t.Fatal("approval was not mapped")
	}
	if request["kind"] != "tool" || request["name"] != "bash" || !reflect.DeepEqual(request["input"], map[string]any{"command": "git status", "cwd": "/repo"}) {
		t.Fatalf("approval details = %#v", request)
	}
	actions := request["actions"].([]map[string]any)
	metadata := request["metadata"].(map[string]any)
	scopes := metadata["nativeActionScopes"].(map[string]string)
	if len(actions) != 3 || actions[0]["behavior"] != "allow" || scopes["option-0"] != "once" || scopes["option-1"] != "session" || actions[2]["behavior"] != "deny" {
		t.Fatalf("approval actions = %#v scopes=%#v", actions, scopes)
	}
	if metadata["defaultActionId"] != actions[0]["id"] {
		t.Fatalf("default action = %#v, actions = %#v", metadata["defaultActionId"], actions)
	}
	detail, _ := request["detail"].(map[string]any)
	if detail["type"] != "shell" || detail["command"] != "git status" {
		t.Fatalf("tool detail = %#v", detail)
	}
}

func TestOMPOptionalInputCanResolveWithEmptyNativeValue(t *testing.T) {
	transport := &ompTestTransport{sends: make(chan map[string]any, 1)}
	s := &OMPManagedSession{transport: transport, pendingPermissions: map[string]map[string]any{}}
	request, ok := mapOMPUIRequest(map[string]any{"id": "optional", "method": "input", "title": "Optional note", "placeholder": "Optional"})
	if !ok || request["kind"] != "question" {
		t.Fatalf("request = %#v", request)
	}
	if q := request["input"].(map[string]any)["questions"].([]any)[0].(map[string]any); q["submitOnDismiss"] != true {
		t.Fatalf("optional dismissal = %#v", q)
	}
	s.pendingPermissions["optional"] = request
	if err := s.RespondToPermission("optional", map[string]any{"behavior": "allow", "updatedInput": map[string]any{"answers": map[string]any{"Response": ""}}}); err != nil {
		t.Fatal(err)
	}
	if wire := <-transport.sends; wire["value"] != "" || wire["cancelled"] != nil {
		t.Fatalf("wire = %#v", wire)
	}
	required, _ := mapOMPUIRequest(map[string]any{"id": "required", "method": "input", "title": "Required note"})
	s.pendingPermissions["required"] = required
	if err := s.RespondToPermission("required", map[string]any{"behavior": "allow", "updatedInput": map[string]any{"answers": map[string]any{}}}); err != nil {
		t.Fatal(err)
	}
	if wire := <-transport.sends; wire["cancelled"] != true {
		t.Fatalf("required empty wire = %#v", wire)
	}
}

func TestOMPApprovalResponsePreservesSelectedNativeAction(t *testing.T) {
	transport := &ompTestTransport{sends: make(chan map[string]any, 1)}
	s := &OMPManagedSession{transport: transport, pendingPermissions: map[string]map[string]any{}}
	request, ok := mapOMPUIRequest(map[string]any{"id": "approval-map", "method": "select", "title": "Allow tool: read", "options": []any{"Approve Once", "Approve Always", "Deny"}})
	if !ok {
		t.Fatal("approval was not mapped")
	}
	s.pendingPermissions["approval-map"] = request
	if err := s.RespondToPermission("approval-map", map[string]any{"behavior": "allow", "selectedActionId": request["actions"].([]map[string]any)[1]["id"]}); err != nil {
		t.Fatal(err)
	}
	if wire := <-transport.sends; wire["value"] != "Approve Always" {
		t.Fatalf("wire = %#v", wire)
	}
	s.pendingPermissions["approval-map"] = request
	if err := s.RespondToPermission("approval-map", map[string]any{"behavior": "allow"}); err != nil {
		t.Fatal(err)
	}
	if wire := <-transport.sends; wire["value"] != "Approve Once" {
		t.Fatalf("default wire = %#v", wire)
	}
}

func TestOMPPendingPermissionSnapshotMatchesLiveNormalizedRequest(t *testing.T) {
	transport := &ompTestTransport{sends: make(chan map[string]any, 1)}
	s := &OMPManagedSession{transport: transport, pendingPermissions: map[string]map[string]any{}, finish: closedSignal(), subs: map[int]func(map[string]any){}}
	var live map[string]any
	s.subs[0] = func(event map[string]any) {
		if event["type"] == "permission_requested" {
			live, _ = event["request"].(map[string]any)
		}
	}
	s.handleEvent(map[string]any{"type": "extension_ui_request", "id": "snapshot-1", "method": "select", "title": "Allow tool: exec", "toolName": "exec", "toolInput": map[string]any{"cmd": "pwd"}, "options": []any{"Approve Once", "Deny"}})
	pending := s.PendingPermissions()
	if len(pending) != 1 || !reflect.DeepEqual(live, pending[0]) || pending[0]["kind"] != "tool" || pending[0]["input"] == nil {
		t.Fatalf("live=%#v pending=%#v", live, pending)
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
	questions := request["input"].(map[string]any)["questions"].([]any)
	options := questions[0].(map[string]any)["options"].([]map[string]any)
	if len(options) != 2 || options[1]["label"] != "B" {
		t.Fatalf("question options = %#v", options)
	}
	valueRequest, _ := mapOMPUIRequest(map[string]any{"id": "q-value", "method": "select", "title": "Choose", "options": []any{map[string]any{"label": "Friendly", "value": "native-id"}}})
	s.pendingPermissions["q-value"] = valueRequest
	if err := s.RespondToPermission("q-value", map[string]any{"behavior": "allow", "updatedInput": map[string]any{"answers": map[string]any{"Response": "Friendly"}}}); err != nil {
		t.Fatal(err)
	}
	if wire := <-transport.sends; wire["value"] != "native-id" {
		t.Fatalf("native select value = %#v", wire)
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
	if !reflect.DeepEqual(spec.DefaultArgs, []string{"--mode", "rpc-ui"}) {
		t.Fatalf("OMP launch args = %+v, want exactly [--mode rpc-ui]", spec.DefaultArgs)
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
