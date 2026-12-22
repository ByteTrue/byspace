package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ByteTrue/byspace/internal/agent/msp"
	"maps"
	"reflect"
	"regexp"
	"testing"
	"time"
)

var museUUIDv7 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

type museAdmissionRPC struct {
	requests []map[string]any
	respond  func(string, map[string]any) (json.RawMessage, error)
}

func (r *museAdmissionRPC) Request(_ context.Context, method string, raw any) (json.RawMessage, error) {
	params := raw.(map[string]any)
	if !museUUIDv7.MatchString(museString(params["commandId"])) {
		return nil, fmt.Errorf("%s requires UUIDv7 commandId", method)
	}
	r.requests = append(r.requests, maps.Clone(params))
	if r.respond != nil {
		return r.respond(method, params)
	}
	return json.Marshal(map[string]any{"commandId": params["commandId"], "status": "accepted", "userInputId": params["userInputId"], "approvalId": params["approvalId"], "terminal": false})
}
func (*museAdmissionRPC) Close() error { return nil }

func TestMusePermissionCommandAdmissionDoesNotSettle(t *testing.T) {
	for _, behavior := range []string{"allow", "deny"} {
		t.Run(behavior, func(t *testing.T) {
			rpc := &museAdmissionRPC{}
			s := &MuseSession{id: "m", conn: rpc, pendingQuestions: map[string]map[string]any{"q": {"userInputId": "q", "questions": []any{map[string]any{"id": "route", "header": "Route", "options": []any{map[string]any{"label": "Blue"}}, "selection": map[string]any{"mode": "single"}}}}}}
			response := map[string]any{"behavior": behavior, "updatedInput": map[string]any{"answers": map[string]any{"route": "Blue"}}}
			if err := s.RespondToPermission("q", response); err != nil {
				t.Fatal(err)
			}
			if len(s.PendingPermissions()) != 1 {
				t.Fatal("admission closed a prompt without native settlement")
			}
			if err := s.RespondToPermission("q", response); err == nil {
				t.Fatal("duplicate admitted response was sent again")
			}
			if len(rpc.requests) != 1 {
				t.Fatalf("native requests = %d", len(rpc.requests))
			}
			s.processMuseNotification("userInput/settled", map[string]any{"userInputId": "q"})
			if len(s.PendingPermissions()) != 0 {
				t.Fatal("native settlement retained prompt")
			}
		})
	}
}

func TestMuseApprovalUpdateSurvivesAdmissionRace(t *testing.T) {
	for _, beforeACK := range []bool{true, false} {
		t.Run(fmt.Sprint(beforeACK), func(t *testing.T) {
			rpc := &museAdmissionRPC{}
			stage := func(index int) map[string]any {
				return map[string]any{"approvalId": "a", "currentRequirementId": map[string]any{"approvalId": "a", "sourceIndex": index}, "availableChoices": []any{map[string]any{"choiceId": "allow", "decision": "approved"}}}
			}
			first, second := stage(0), stage(1)
			s := &MuseSession{id: "m", conn: rpc, subs: map[int]func(map[string]any){}, pendingPermissions: map[string]map[string]any{"a": first}}
			resolved := 0
			s.OnEvent(func(e map[string]any) {
				if e["type"] == "permission_resolved" {
					resolved++
				}
			})
			response := map[string]any{"behavior": "allow", "metadata": map[string]any{"requirementId": first["currentRequirementId"]}}
			rpc.respond = func(_ string, params map[string]any) (json.RawMessage, error) {
				if len(rpc.requests) == 1 {
					if err := s.RespondToPermission("a", response); err == nil {
						t.Fatal("duplicate in-flight response accepted")
					}
					if beforeACK {
						s.processMuseNotification("approval/updated", second)
					}
				}
				return json.Marshal(map[string]any{"commandId": params["commandId"], "status": "accepted", "terminal": false})
			}
			if err := s.RespondToPermission("a", response); err != nil {
				t.Fatal(err)
			}
			if !beforeACK {
				s.processMuseNotification("approval/updated", second)
			}
			if resolved != 0 || len(s.PendingPermissions()) != 1 || !reflect.DeepEqual(s.pendingPermissions["a"], second) {
				t.Fatal("ACK lost the next approval requirement")
			}
			if err := s.RespondToPermission("a", response); err == nil {
				t.Fatal("stale requirement accepted")
			}
			if len(rpc.requests) != 1 {
				t.Fatal("stale/duplicate decision reached peer")
			}
			response = map[string]any{"behavior": "allow", "metadata": map[string]any{"requirementId": second["currentRequirementId"]}}
			if err := s.RespondToPermission("a", response); err != nil {
				t.Fatal(err)
			}
			if rpc.requests[0]["commandId"] == rpc.requests[1]["commandId"] {
				t.Fatal("distinct stages reused command ID")
			}
			if !reflect.DeepEqual(rpc.requests[1]["requirementId"], second["currentRequirementId"]) {
				t.Fatal("next decision lost requirement identity")
			}
			s.processMuseNotification("approval/resolved", map[string]any{"approvalId": "a"})
			s.processMuseNotification("approval/resolved", map[string]any{"approvalId": "a"})
			if resolved != 1 || len(s.PendingPermissions()) != 0 {
				t.Fatal("terminal settlement was not idempotent")
			}
		})
	}
}

func TestMuseCommandRetriesOnlyExplicitTransientIntake(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		attempts int
	}{
		{"overloaded", &msp.ResponseError{Data: map[string]any{"kind": "overloaded"}}, 3},
		{"backpressured", &msp.ResponseError{Data: map[string]any{"kind": "backpressured"}}, 3},
		{"ambiguous RPC", &msp.ResponseError{Code: -32000, Message: "busy overload rate limit"}, 1},
		{"invalid answer", &msp.ResponseError{Code: -32057, Data: map[string]any{"kind": "userInputAnswerInvalid"}}, 1},
		{"stale", &msp.ResponseError{Code: -32053}, 1},
		{"timeout", context.DeadlineExceeded, 1},
		{"exit", errors.New("MSP process exited"), 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rpc := &museAdmissionRPC{respond: func(string, map[string]any) (json.RawMessage, error) { return nil, tc.err }}
			_, err := museCommand(context.Background(), rpc, "approval/decide", map[string]any{"sessionId": "m"})
			if err != tc.err || len(rpc.requests) != tc.attempts {
				t.Fatalf("err=%v requests=%d", err, len(rpc.requests))
			}
			for _, params := range rpc.requests {
				if params["commandId"] != rpc.requests[0]["commandId"] {
					t.Fatal("retry changed identity")
				}
			}
		})
	}
}

func TestMuseRejectedAnswerCanBeRetriedExplicitly(t *testing.T) {
	rpc := &museAdmissionRPC{}
	s := &MuseSession{id: "m", conn: rpc, pendingQuestions: map[string]map[string]any{"q": {"userInputId": "q", "questions": []any{map[string]any{"id": "r", "header": "R", "options": []any{map[string]any{"label": "Blue"}}, "selection": map[string]any{"mode": "single"}}}}}}
	rejection := &msp.ResponseError{Code: -32057, Message: "Answer rejected", Data: map[string]any{"kind": "userInputAnswerInvalid"}}
	rpc.respond = func(string, map[string]any) (json.RawMessage, error) { return nil, rejection }
	response := map[string]any{"behavior": "allow", "updatedInput": map[string]any{"answers": map[string]any{"r": "Blue"}}}
	if err := s.RespondToPermission("q", response); err != rejection {
		t.Fatalf("rejection=%v", err)
	}
	if len(rpc.requests) != 1 || len(s.PendingPermissions()) != 1 {
		t.Fatal("rejection retried or hid prompt")
	}
	rpc.respond = nil
	if err := s.RespondToPermission("q", response); err != nil {
		t.Fatal(err)
	}
	if len(rpc.requests) != 2 || rpc.requests[0]["commandId"] == rpc.requests[1]["commandId"] {
		t.Fatal("explicit new attempt identity incorrect")
	}
}

func TestMuseApprovalRequiresExplicitExpectedRequirement(t *testing.T) {
	for _, response := range []map[string]any{
		{"behavior": "allow"},
		{"behavior": "deny"},
		{"behavior": "allow", "metadata": map[string]any{}},
		{"behavior": "deny", "metadata": map[string]any{"requirementId": nil}},
	} {
		rpc := &museAdmissionRPC{}
		s := &MuseSession{id: "m", conn: rpc, subs: map[int]func(map[string]any){}, pendingPermissions: map[string]map[string]any{}}
		s.processMuseNotification("approval/requested", map[string]any{"approvalId": "a", "currentRequirementId": map[string]any{"approvalId": "a", "sourceIndex": 0}, "availableChoices": []any{map[string]any{"choiceId": "allow", "decision": "approved"}}})
		s.processMuseNotification("approval/updated", map[string]any{"approvalId": "a", "currentRequirementId": map[string]any{"approvalId": "a", "sourceIndex": 1}, "availableChoices": []any{map[string]any{"choiceId": "allow", "decision": "approved"}, map[string]any{"choiceId": "deny", "decision": "denied"}}})
		if err := s.RespondToPermission("a", response); err == nil {
			t.Fatalf("metadata-less decision silently answered stage 1: %v", response)
		}
		if len(rpc.requests) != 0 {
			t.Fatal("unbound decision reached peer")
		}
		if len(s.PendingPermissions()) != 1 {
			t.Fatal("unbound decision removed pending approval")
		}
	}
}

type museDeadlineRPC struct {
	deadline time.Time
	bounded  bool
}

func (r *museDeadlineRPC) Request(ctx context.Context, _ string, _ any) (json.RawMessage, error) {
	r.deadline, r.bounded = ctx.Deadline()
	return nil, context.DeadlineExceeded
}
func (*museDeadlineRPC) Close() error { return nil }

func TestMusePermissionAdmissionHasDeadline(t *testing.T) {
	rpc := &museDeadlineRPC{}
	s := &MuseSession{id: "m", conn: rpc, pendingQuestions: map[string]map[string]any{"q": {"userInputId": "q"}}}
	before := time.Now()
	err := s.RespondToPermission("q", map[string]any{"behavior": "deny"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error=%v", err)
	}
	if !rpc.bounded || !rpc.deadline.After(before) || rpc.deadline.After(before.Add(6*time.Second)) {
		t.Fatalf("permission RPC has no bounded admission deadline: %v", rpc.deadline)
	}
}

func TestMuseUnconfirmedPermissionRetryRetainsCommandIdentity(t *testing.T) {
	rpc := &museAdmissionRPC{}
	rpc.respond = func(string, map[string]any) (json.RawMessage, error) { return nil, context.DeadlineExceeded }
	s := &MuseSession{id: "m", conn: rpc, pendingQuestions: map[string]map[string]any{"q": {"userInputId": "q"}}}
	response := map[string]any{"behavior": "deny", "message": "not now"}
	if err := s.RespondToPermission("q", response); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error=%v", err)
	}
	rpc.respond = nil
	if err := s.RespondToPermission("q", response); err != nil {
		t.Fatal(err)
	}
	if len(rpc.requests) != 2 || !reflect.DeepEqual(rpc.requests[0], rpc.requests[1]) {
		t.Fatalf("ambiguous retry changed native command: %v", rpc.requests)
	}
}

func TestMuseUnconfirmedPermissionCannotChangeResponse(t *testing.T) {
	rpc := &museAdmissionRPC{respond: func(string, map[string]any) (json.RawMessage, error) { return nil, context.DeadlineExceeded }}
	s := &MuseSession{id: "m", conn: rpc, pendingQuestions: map[string]map[string]any{"q": {"userInputId": "q"}}}
	if err := s.RespondToPermission("q", map[string]any{"behavior": "deny", "message": "first"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error=%v", err)
	}
	rpc.respond = nil
	if err := s.RespondToPermission("q", map[string]any{"behavior": "deny", "message": "different"}); err == nil {
		t.Fatal("uncertain command silently replaced by another response")
	}
	if len(rpc.requests) != 1 {
		t.Fatalf("changed response reached peer: %v", rpc.requests)
	}
}

func TestMuseUnconfirmedCommandSnapshotsCallerResponse(t *testing.T) {
	rpc := &museAdmissionRPC{respond: func(string, map[string]any) (json.RawMessage, error) { return nil, context.DeadlineExceeded }}
	s := &MuseSession{id: "m", conn: rpc, pendingQuestions: map[string]map[string]any{"q": {"userInputId": "q"}}}
	response := map[string]any{"behavior": "deny", "message": "first"}
	if err := s.RespondToPermission("q", response); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	response["message"] = "changed"
	rpc.respond = nil
	if err := s.RespondToPermission("q", response); err == nil {
		t.Fatal("mutating the caller map replaced an unconfirmed decision")
	}
	if len(rpc.requests) != 1 {
		t.Fatal("changed response reached native peer")
	}
}

func TestMuseOldAdmissionFailureCannotReleaseNextStageClaim(t *testing.T) {
	for _, oldError := range []error{context.DeadlineExceeded, &msp.ResponseError{Code: -32053, Message: "stale requirement"}} {
		t.Run(oldError.Error(), func(t *testing.T) {
			rpc := &museAdmissionRPC{}
			stage := func(index int) map[string]any {
				return map[string]any{"approvalId": "a", "currentRequirementId": map[string]any{"approvalId": "a", "sourceIndex": index}, "availableChoices": []any{map[string]any{"choiceId": "allow", "decision": "approved"}}}
			}
			first, second := stage(0), stage(1)
			response := func(approval map[string]any) map[string]any {
				return map[string]any{"behavior": "allow", "metadata": map[string]any{"requirementId": approval["currentRequirementId"]}}
			}
			s := &MuseSession{id: "m", conn: rpc, subs: map[int]func(map[string]any){}, pendingPermissions: map[string]map[string]any{"a": first}}
			rpc.respond = func(_ string, params map[string]any) (json.RawMessage, error) {
				if len(rpc.requests) == 1 {
					s.processMuseNotification("approval/updated", second)
					if err := s.RespondToPermission("a", response(second)); err != nil {
						t.Fatal(err)
					}
					return nil, oldError
				}
				return json.Marshal(map[string]any{"commandId": params["commandId"], "status": "accepted"})
			}
			if err := s.RespondToPermission("a", response(first)); err != oldError {
				t.Fatalf("old result=%v", err)
			}
			if err := s.RespondToPermission("a", response(second)); err == nil {
				t.Fatal("old failure released admitted next-stage claim")
			}
			if len(rpc.requests) != 2 || rpc.requests[0]["commandId"] == rpc.requests[1]["commandId"] {
				t.Fatalf("stage commands=%v", rpc.requests)
			}
		})
	}
}
