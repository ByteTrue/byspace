package cli

import (
	"context"
	"strings"
	"testing"
	"time"
)

func startDeniedPermissionMockChiefDaemon(t *testing.T) *mockChiefDaemon {
	t.Helper()
	return startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		method, _ := req["type"].(string)
		return mockChiefResponse{
			MessageType: "status",
			Payload: map[string]any{
				"status":    "error",
				"error":     "Permission denied for " + method,
				"requestId": req["requestId"],
			},
		}
	})
}

func TestWaitSessionRespSurfacesStatusError(t *testing.T) {
	mock := startDeniedPermissionMockChiefDaemon(t)
	t.Setenv("BYSPACE_HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, mock.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := sendSessionReq(ctx, ws, map[string]any{
		"type":      "provider.availability.list.request",
		"requestId": "req_provider",
	}); err != nil {
		t.Fatal(err)
	}
	_, err = waitSessionResp(ctx, ws, "provider.availability.list.response", "")
	if err == nil || !strings.Contains(err.Error(), "Permission denied for provider.availability.list.request") {
		t.Fatalf("waitSessionResp error = %v, want the daemon's permission denial", err)
	}
}
