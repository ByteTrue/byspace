package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

// A controlled WebSocket peer, not a daemon or provider CLI. It closes after the
// specified replies so a client waiting for terminal settlement fails promptly.
func startPermitPeer(t *testing.T, replies func(map[string]any) []mockChiefResponse) (string, <-chan map[string]any) {
	t.Helper()
	t.Setenv("BYSPACE_HOME", t.TempDir())
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", "")
	t.Setenv("BYSPACE_PASSWORD", "")
	requests := make(chan map[string]any, 1)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		ctx := r.Context()
		if _, _, err := conn.Read(ctx); err != nil {
			t.Error(err)
			return
		}
		send := func(frame mockChiefResponse) bool {
			raw, err := json.Marshal(map[string]any{"type": "session", "message": map[string]any{"type": frame.MessageType, "payload": frame.Payload}})
			if err != nil {
				t.Error(err)
				return false
			}
			if err := conn.Write(ctx, websocket.MessageText, raw); err != nil {
				t.Error(err)
				return false
			}
			return true
		}
		if !send(mockChiefResponse{MessageType: "status", Payload: map[string]any{"status": "server_info", "serverId": "permit-peer"}}) {
			return
		}
		_, raw, err := conn.Read(ctx)
		if err != nil {
			t.Error(err)
			return
		}
		var envelope struct {
			Message map[string]any `json:"message"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			t.Error(err)
			return
		}
		requests <- envelope.Message
		for _, frame := range replies(envelope.Message) {
			if !send(frame) {
				return
			}
		}
		_ = conn.Close(websocket.StatusNormalClosure, "all replies sent")
	}))
	t.Cleanup(peer.Close)
	return strings.TrimPrefix(peer.URL, "http://"), requests
}

func TestPermitReturnsOnAdmissionWithoutTerminalSettlement(t *testing.T) {
	for _, verb := range []string{"allow", "deny"} {
		t.Run(verb, func(t *testing.T) {
			addr, requests := startPermitPeer(t, func(req map[string]any) []mockChiefResponse {
				return []mockChiefResponse{{MessageType: "agent.permission.respond.response", Payload: map[string]any{"agentId": req["agentId"], "requestId": req["requestId"]}}}
			})
			var output bytes.Buffer
			if err := runPermitGroupCmd([]string{verb, "--addr", addr, "agent", "approval"}, &output); err != nil {
				t.Fatalf("admitted response failed: %v", err)
			}
			if output.String() != verb+" approval accepted\n" {
				t.Fatalf("output=%q", output.String())
			}
			req := <-requests
			if req["type"] != "agent.permission.respond.request" || req["agentId"] != "agent" || req["requestId"] != "approval" {
				t.Fatalf("request=%v", req)
			}
		})
	}
}

func TestPermitPassesExpectedRequirementWithoutLookingUpNewStage(t *testing.T) {
	for _, verb := range []string{"allow", "deny"} {
		t.Run(verb, func(t *testing.T) {
			addr, requests := startPermitPeer(t, func(req map[string]any) []mockChiefResponse {
				return []mockChiefResponse{{MessageType: "agent.permission.respond.response", Payload: map[string]any{"agentId": req["agentId"], "requestId": req["requestId"]}}}
			})
			var output bytes.Buffer
			requirement := `{"approvalId":"approval","sourceIndex":1}`
			if err := runPermitGroupCmd([]string{verb, "--addr", addr, "--requirement", requirement, "agent", "approval"}, &output); err != nil {
				t.Fatal(err)
			}
			req := <-requests
			if req["type"] != "agent.permission.respond.request" {
				t.Fatalf("silently looked up a different stage: %v", req)
			}
			response := req["response"].(map[string]any)
			want := map[string]any{"requirementId": map[string]any{"approvalId": "approval", "sourceIndex": float64(1)}}
			if !reflect.DeepEqual(response["metadata"], want) {
				t.Fatalf("metadata=%v", response["metadata"])
			}
		})
	}
}

func TestPermitListsRequirementFromAgentSnapshot(t *testing.T) {
	permission := map[string]any{"id": "approval", "metadata": map[string]any{"requirementId": map[string]any{"approvalId": "approval", "sourceIndex": float64(1)}}}
	addr, _ := startPermitPeer(t, func(req map[string]any) []mockChiefResponse {
		return []mockChiefResponse{{MessageType: "fetch_agents_response", Payload: map[string]any{"entries": []any{map[string]any{"agent": map[string]any{"id": "agent", "pendingPermissions": []any{permission}}}}}}}
	})
	var output bytes.Buffer
	if err := runPermitGroupCmd([]string{"ls", "--addr", addr, "--agent", "agent"}, &output); err != nil {
		t.Fatal(err)
	}
	prefix := "Agent agent:\n"
	if !strings.HasPrefix(output.String(), prefix) {
		t.Fatalf("missing pending approval: %q", output.String())
	}
	var listed []map[string]any
	if err := json.Unmarshal([]byte(strings.TrimPrefix(output.String(), prefix)), &listed); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(listed, []map[string]any{permission}) {
		t.Fatalf("listed=%v", listed)
	}
}

func TestPermitAdmissionCorrelatesRepliesAndErrors(t *testing.T) {
	addr, _ := startPermitPeer(t, func(req map[string]any) []mockChiefResponse {
		return []mockChiefResponse{
			{MessageType: "rpc_error", Payload: map[string]any{"requestId": "other", "requestType": "agent.permission.respond.request", "error": "unrelated"}},
			{MessageType: "rpc_error", Payload: map[string]any{"requestId": "approval", "requestType": "other.request", "error": "different operation"}},
			{MessageType: "rpc_error", Payload: map[string]any{"requestId": "approval", "agentId": "other", "error": "other agent"}},
			{MessageType: "agent.permission.respond.response", Payload: map[string]any{"requestId": "approval", "agentId": "other"}},
			{MessageType: "agent.permission.respond.response", Payload: map[string]any{"requestId": "other", "agentId": "agent"}},
			{MessageType: "agent.permission.respond.response", Payload: map[string]any{"requestId": "approval", "agentId": "agent"}},
		}
	})
	var output bytes.Buffer
	if err := runPermitGroupCmd([]string{"allow", "--addr", addr, "agent", "approval"}, &output); err != nil {
		t.Fatal(err)
	}
	if output.String() != "allow approval accepted\n" {
		t.Fatalf("output=%q", output.String())
	}
}

func TestPermitReportsCorrelatedRejectionNotTerminalBroadcast(t *testing.T) {
	addr, _ := startPermitPeer(t, func(req map[string]any) []mockChiefResponse {
		return []mockChiefResponse{
			{MessageType: "agent_permission_resolved", Payload: map[string]any{"requestId": "approval", "agentId": "agent"}},
			{MessageType: "rpc_error", Payload: map[string]any{"requestId": "approval", "requestType": "agent.permission.respond.request", "error": "requirement changed"}},
		}
	})
	var output bytes.Buffer
	err := runPermitGroupCmd([]string{"deny", "--addr", addr, "agent", "approval"}, &output)
	if err == nil || err.Error() != "requirement changed" || output.Len() != 0 {
		t.Fatalf("err=%v output=%q", err, output.String())
	}
}

func TestPermitRejectsMalformedRequirementBeforeConnecting(t *testing.T) {
	for _, requirement := range []string{"null", "{}", "[]", "invalid"} {
		t.Run(requirement, func(t *testing.T) {
			addr, requests := startPermitPeer(t, func(map[string]any) []mockChiefResponse { t.Error("invalid requirement reached peer"); return nil })
			var output bytes.Buffer
			err := runPermitGroupCmd([]string{"allow", "--addr", addr, "--requirement", requirement, "agent", "approval"}, &output)
			if err == nil || !strings.Contains(err.Error(), "--requirement") || output.Len() != 0 {
				t.Fatalf("err=%v output=%q", err, output.String())
			}
			if len(requests) != 0 {
				t.Fatal("invalid requirement sent a request")
			}
		})
	}
}
