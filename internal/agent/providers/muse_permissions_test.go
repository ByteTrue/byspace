package providers

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/msp"
)

func TestMusePendingPermissionsIncludesApprovalsAndQuestions(t *testing.T) {
	s := &MuseSession{pendingPermissions: map[string]map[string]any{"a": {}}, pendingQuestions: map[string]map[string]any{"q": {}}}
	if got := len(s.PendingPermissions()); got != 2 {
		t.Fatalf("pending=%v", got)
	}
}

func TestMuseApprovalUsesNormalizedPermissionContract(t *testing.T) {
	native := map[string]any{
		"approvalId": "approval-1", "toolName": "shell", "toolInput": map[string]any{"command": "git status"},
		"currentRequirementId": "requirement-2", "availableChoices": []any{
			map[string]any{"choiceId": "once", "decision": "approved", "scope": "once", "label": "Allow once"},
			map[string]any{"choiceId": "always", "decision": "approved", "scope": "always", "label": "Allow all"},
			map[string]any{"choiceId": "deny", "decision": "denied", "scope": "once", "label": "Deny"},
		},
	}
	want := map[string]any{
		"id": "approval-1", "provider": "muse", "kind": "tool", "name": "shell", "title": "shell", "input": map[string]any{"command": "git status"},
		"actions": []any{
			map[string]any{"id": "once", "label": "Allow once", "behavior": "allow", "scope": "once"},
			map[string]any{"id": "always", "label": "Allow all", "behavior": "allow", "scope": "always"},
			map[string]any{"id": "deny", "label": "Deny", "behavior": "deny", "scope": "once"},
		},
		"metadata": map[string]any{"nativeApprovalId": "approval-1", "requirementId": "requirement-2"},
	}
	if got := normalizeMuseApproval(native); !reflect.DeepEqual(got, want) {
		t.Fatalf("normalized approval = %#v, want %#v", got, want)
	}
}

func TestMuseQuestionUsesNormalizedPermissionContract(t *testing.T) {
	native := map[string]any{
		"userInputId": "question-1", "toolName": "ask_user", "questions": []any{
			map[string]any{"id": "q1", "header": "Color", "question": "Pick a color", "options": []any{map[string]any{"label": "Blue"}, map[string]any{"label": "Green"}}, "selection": map[string]any{"mode": "single"}},
			map[string]any{"id": "q2", "header": "Notes", "question": "Anything else?", "options": []any{}, "optional": true, "selection": map[string]any{"mode": "multiple", "allowFreeText": true}},
		},
	}
	got := normalizeMuseQuestion(native)
	if got["id"] != "question-1" || got["provider"] != "muse" || got["kind"] != "question" || got["name"] != "ask_user" {
		t.Fatalf("normalized question identity = %#v", got)
	}
	questions := got["input"].(map[string]any)["questions"].([]any)
	if len(questions) != 2 || questions[0].(map[string]any)["id"] != "q1" || questions[1].(map[string]any)["optional"] != true || questions[1].(map[string]any)["allowFreeText"] != true || questions[1].(map[string]any)["submitOnDismiss"] != true || questions[0].(map[string]any)["submitOnDismiss"] == true {
		t.Fatalf("normalized questions = %#v", questions)
	}
}

type musePermissionRPC struct {
	method string
	params map[string]any
	err    error
}

func (r *musePermissionRPC) Request(_ context.Context, method string, params any) (json.RawMessage, error) {
	r.method = method
	r.params, _ = params.(map[string]any)
	if r.err != nil {
		return nil, r.err
	}
	return json.Marshal(map[string]any{"commandId": r.params["commandId"], "status": "accepted", "terminal": false})
}
func (*musePermissionRPC) Close() error { return nil }

func TestMusePermissionResponseKeepsPendingUntilNativeAccepts(t *testing.T) {
	rpc := &musePermissionRPC{err: errors.New("native response failed")}
	s := &MuseSession{id: "m", conn: rpc, subs: map[int]func(map[string]any){}, pendingPermissions: map[string]map[string]any{
		"a": {"approvalId": "a", "currentRequirementId": "stage-9", "availableChoices": []any{map[string]any{"choiceId": "allow", "decision": "approved", "scope": "once"}}},
	}}
	if err := s.RespondToPermission("a", map[string]any{"behavior": "allow", "metadata": map[string]any{"requirementId": "stage-9"}}); err == nil {
		t.Fatal("native failure was hidden")
	}
	if got := len(s.PendingPermissions()); got != 1 {
		t.Fatalf("failed native response discarded pending request: %d", got)
	}
	if rpc.method != "approval/decide" || rpc.params["requirementId"] != "stage-9" {
		t.Fatalf("native response lost stage identity: %#v", rpc.params)
	}
}

func TestMusePermissionResponseEscalatesAllowAndResolvesOnce(t *testing.T) {
	rpc := &musePermissionRPC{}
	s := &MuseSession{id: "m", conn: rpc, subs: map[int]func(map[string]any){}, pendingPermissions: map[string]map[string]any{
		"a": {"approvalId": "a", "currentRequirementId": "stage-10", "availableChoices": []any{
			map[string]any{"choiceId": "once", "decision": "approved", "scope": "once"}, map[string]any{"choiceId": "all", "decision": "approved", "scope": "always"},
		}},
	}}
	resolved := 0
	var resolution any
	s.OnEvent(func(event map[string]any) {
		if event["type"] == "permission_resolved" && event["requestId"] == "a" {
			resolved++
			resolution = event["resolution"]
		}
	})
	if err := s.RespondToPermission("a", map[string]any{"behavior": "allow", "metadata": map[string]any{"requirementId": "stage-10"}}); err != nil {
		t.Fatal(err)
	}
	if len(s.PendingPermissions()) != 1 || resolved != 0 {
		t.Fatal("admission prematurely resolved approval")
	}
	s.handleNotification("approval/resolved", map[string]any{"approvalId": "a"})
	if rpc.params["choiceId"] != "all" || rpc.params["requirementId"] != "stage-10" || len(s.PendingPermissions()) != 0 || resolved != 1 {
		t.Fatalf("params=%#v pending=%v resolved=%d", rpc.params, s.PendingPermissions(), resolved)
	}
	if !reflect.DeepEqual(resolution, map[string]any{"behavior": "allow", "metadata": map[string]any{"requirementId": "stage-10"}}) {
		t.Fatalf("permission resolution = %#v", resolution)
	}
	s.handleNotification("approval/resolved", map[string]any{"approvalId": "a"})
	if resolved != 1 {
		t.Fatalf("duplicate resolved events: %d", resolved)
	}
}

func TestMuseQuestionAnswerValidationAndFailureRecovery(t *testing.T) {
	rpc := &musePermissionRPC{}
	question := map[string]any{"userInputId": "q", "questions": []any{map[string]any{"id": "color", "header": "Color", "question": "Pick", "options": []any{map[string]any{"label": "Blue"}}, "selection": map[string]any{"mode": "single"}}}}
	s := &MuseSession{id: "m", conn: rpc, subs: map[int]func(map[string]any){}, pendingQuestions: map[string]map[string]any{"q": question}}
	if err := s.RespondToPermission("q", map[string]any{"behavior": "allow", "updatedInput": map[string]any{"answers": map[string]any{"Color": "Red"}}}); err == nil {
		t.Fatal("unoffered answer accepted")
	}
	if len(s.PendingPermissions()) != 1 {
		t.Fatal("invalid answer discarded pending question")
	}
	rpc.err = &msp.ResponseError{Code: -32057, Message: "native answer rejected", Data: map[string]any{"kind": "userInputAnswerInvalid"}}
	if err := s.RespondToPermission("q", map[string]any{"behavior": "allow", "updatedInput": map[string]any{"answers": map[string]any{"Color": "Blue"}}}); err == nil {
		t.Fatal("native answer failure hidden")
	}
	if len(s.PendingPermissions()) != 1 {
		t.Fatal("failed answer discarded pending question")
	}
	rpc.err = nil
	if err := s.RespondToPermission("q", map[string]any{"behavior": "allow", "updatedInput": map[string]any{"answers": map[string]any{"color": "Blue"}}}); err != nil {
		t.Fatal(err)
	}
	if len(s.PendingPermissions()) != 1 {
		t.Fatal("admission prematurely resolved question")
	}
	s.handleNotification("userInput/settled", map[string]any{"userInputId": "q"})
	want := map[string]any{"commandId": rpc.params["commandId"], "sessionId": "m", "userInputId": "q", "answers": []map[string]any{{"questionId": "color", "selectedLabel": "Blue"}}}
	if rpc.method != "userInput/answer" || !reflect.DeepEqual(rpc.params, want) || len(s.PendingPermissions()) != 0 {
		t.Fatalf("browser question ID response: method=%s params=%#v pending=%v", rpc.method, rpc.params, s.PendingPermissions())
	}
}
