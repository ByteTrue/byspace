package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

func TestWaitSessionRespSurfacesStatusError(t *testing.T) {
	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		return mockChiefResponse{
			MessageType: "status",
			Payload: map[string]any{
				"status":    "error",
				"error":     "Permission denied for " + req["type"].(string),
				"requestId": req["requestId"],
			},
		}
	})
	t.Setenv("BYSPACE_HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, mock.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := sendSessionReq(ctx, ws, map[string]any{
		"type":      "list_available_providers_request",
		"requestId": "req_provider",
	}); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	_, err = waitSessionResp(ctx, ws, "list_available_providers_response", "")
	if err == nil || !strings.Contains(err.Error(), "Permission denied for list_available_providers_request") {
		t.Fatalf("waitSessionResp error = %v, want the daemon's permission denial", err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("waitSessionResp took %s after a status error, want immediate", elapsed)
	}
}

func TestReportUpdateStatusDegradesImmediatelyWhenDenied(t *testing.T) {
	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		return mockChiefResponse{
			MessageType: "status",
			Payload: map[string]any{
				"status":    "error",
				"error":     "Permission denied for " + req["type"].(string),
				"requestId": req["requestId"],
			},
		}
	})
	t.Setenv("BYSPACE_HOME", t.TempDir())
	var out bytes.Buffer
	started := time.Now()
	reportUpdateStatus(&out, mock.addr)
	text := out.String()
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("reportUpdateStatus took %s when denied, want an immediate degraded section\n%s", elapsed, text)
	}
	if !strings.Contains(text, "update: unavailable") || !strings.Contains(text, "Permission denied for daemon.update.get_state.request") {
		t.Fatalf("reportUpdateStatus output = %q, want unavailable with the permission denial", text)
	}
}
