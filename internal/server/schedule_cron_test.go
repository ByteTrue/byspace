package server

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestScheduleCronValidationOverWebSocket(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	// The fixture starts empty. Stop its clock before creating any schedule.
	srv.schedules.Stop()
	host := httptest.NewServer(srv)
	t.Cleanup(host.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(host.URL, "http")+"/ws", "cron-validation")
	const message = "Invalid cron minute step: use * or a range before /"

	request := map[string]any{
		"type": "schedule.create.request", "requestId": "invalid-create",
		"prompt": "disposable schedule", "runOnCreate": false,
		"cadence": map[string]any{"type": "cron", "expression": "5/10 * * * *"},
		"target": map[string]any{
			"type": "new-agent", "config": map[string]any{"provider": "pi", "cwd": t.TempDir()},
		},
	}
	sendSessionFrame(t, ctx, ws, request)
	if kind, got := readSessionResponseForTestRequest(t, ctx, ws, "invalid-create"); kind != "rpc_error" || got["error"] != message {
		t.Fatalf("invalid create: %s %v", kind, got)
	}

	request["requestId"] = "valid-create"
	const validExpression = "5-25/10 * * * *"
	request["cadence"] = map[string]any{"type": "cron", "expression": validExpression}
	sendSessionFrame(t, ctx, ws, request)
	kind, created := readSessionResponseForTestRequest(t, ctx, ws, "valid-create")
	if kind != "schedule.create.response" {
		t.Fatalf("valid create: %s %v", kind, created)
	}
	record, _ := created["schedule"].(map[string]any)
	id, _ := record["id"].(string)
	if id == "" {
		t.Fatalf("unexpected create response: %v", created)
	}

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "schedule.update.request", "requestId": "invalid-edit", "expectedRevision": record["revision"], "scheduleId": id,
		"cadence": map[string]any{"type": "cron", "expression": "5/10 * * * *"},
	})
	if kind, got := readSessionResponseForTestRequest(t, ctx, ws, "invalid-edit"); kind != "rpc_error" || got["error"] != message {
		t.Fatalf("invalid edit: %s %v", kind, got)
	}
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "schedule.inspect.request", "requestId": "read-after-edit", "scheduleId": id,
	})
	kind, inspected := readSessionResponseForTestRequest(t, ctx, ws, "read-after-edit")
	record, _ = inspected["schedule"].(map[string]any)
	cadence, _ := record["cadence"].(map[string]any)
	if kind != "schedule.inspect.response" || cadence["expression"] != validExpression {
		t.Fatalf("schedule after rejected edit: %s %v", kind, inspected)
	}
}
