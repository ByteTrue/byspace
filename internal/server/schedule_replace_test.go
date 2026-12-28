package server

import (
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/schedule"
)

func TestMCPRepeatedScheduleCreateRefreshesNamedSchedule(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	home := t.TempDir()
	srv, endpoint, token, _ := newMCPToolTestServer(t, home)
	srv.schedules.Stop()
	now := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
	srv.schedules = schedule.NewService(home, schedule.Hooks{Now: func() time.Time { return now }})
	session, closeSession := connectMCPToolClient(t, endpoint.URL+"/mcp", token)
	defer closeSession()

	create := map[string]any{
		"name": "nightly check", "prompt": "first", "provider": "mock", "cwd": t.TempDir(),
		"cron": "0 11 * * *", "timezone": "America/New_York", "archiveOnFinish": false,
	}
	firstResult, first := callMCPTool(t, session, "create_schedule", create)
	if firstResult.IsError || first["id"] == nil {
		t.Fatalf("first create: %s, %+v", mcpErrorText(firstResult), first)
	}

	delete(create, "archiveOnFinish")
	delete(create, "timezone")
	create["prompt"] = "revised"
	create["cron"] = "0 0 30 2 *"
	failed, _ := callMCPTool(t, session, "create_schedule", create)
	if !failed.IsError {
		t.Fatal("unreachable replacement succeeded")
	}
	inspectResult, afterFailure := callMCPTool(t, session, "inspect_schedule", map[string]any{"id": first["id"]})
	if inspectResult.IsError || afterFailure["prompt"] != "first" {
		t.Fatalf("failed create changed original: %s, %+v", mcpErrorText(inspectResult), afterFailure)
	}

	create["cron"] = "0 12 * * *"
	retryResult, retry := callMCPTool(t, session, "create_schedule", create)
	if retryResult.IsError || retry["id"] != first["id"] || retry["prompt"] != "revised" ||
		retry["nextRunAt"] != "2026-11-02T17:00:00.000Z" {
		t.Fatalf("replacement retry: %s, %+v; original ID %v", mcpErrorText(retryResult), retry, first["id"])
	}
	config := retry["target"].(map[string]any)["config"].(map[string]any)
	if config["archiveOnFinish"] != false {
		t.Fatalf("omitted archive setting changed saved value: %+v", config)
	}
	listResult, list := callMCPTool(t, session, "list_schedules", map[string]any{})
	if listResult.IsError || len(list["schedules"].([]any)) != 1 {
		t.Fatalf("schedule list: %s, %+v", mcpErrorText(listResult), list)
	}
}
