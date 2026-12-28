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
	// The MCP duration parser uses the process clock. Freeze the service
	// on its UTC date and use durations beyond either candidate deadline.
	now := time.Now().UTC().Truncate(24 * time.Hour)
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	wantDeadline := time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, loc).UTC().Format("2006-01-02T15:04:05.000Z")
	srv.schedules = schedule.NewService(home, schedule.Hooks{Now: func() time.Time { return now }})
	session, closeSession := connectMCPToolClient(t, endpoint.URL+"/mcp", token)
	defer closeSession()

	create := map[string]any{
		"name": "nightly check", "prompt": "first", "provider": "mock", "cwd": t.TempDir(),
		"cron": "0 11 * * *", "timezone": "America/New_York", "archiveOnFinish": false, "maxRuns": 2, "expiresIn": "48h",
	}
	firstResult, first := callMCPTool(t, session, "create_schedule", create)
	if firstResult.IsError || first["id"] == nil || first["expiresAt"] == nil || first["maxRuns"] != float64(2) {
		t.Fatalf("first create: %s, %+v", mcpErrorText(firstResult), first)
	}

	delete(create, "archiveOnFinish")
	delete(create, "timezone")
	delete(create, "maxRuns")
	delete(create, "expiresIn")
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
		retry["nextRunAt"] != wantDeadline || retry["maxRuns"] != first["maxRuns"] || retry["expiresAt"] != first["expiresAt"] {
		t.Fatalf("replacement retry: %s, %+v; original ID %v", mcpErrorText(retryResult), retry, first["id"])
	}
	config := retry["target"].(map[string]any)["config"].(map[string]any)
	if config["archiveOnFinish"] != false {
		t.Fatalf("omitted archive setting changed saved value: %+v", config)
	}
	create["maxRuns"] = 4
	create["expiresIn"] = "72h"
	explicitResult, explicit := callMCPTool(t, session, "create_schedule", create)
	if explicitResult.IsError || explicit["id"] != first["id"] || explicit["maxRuns"] != float64(4) ||
		explicit["expiresAt"] == nil || explicit["expiresAt"] == first["expiresAt"] {
		t.Fatalf("explicit limits: %s, %+v", mcpErrorText(explicitResult), explicit)
	}

	clearResult, cleared := callMCPTool(t, session, "update_schedule", map[string]any{
		"id": first["id"], "maxRuns": nil, "clearExpires": true,
	})
	if clearResult.IsError || cleared["id"] != first["id"] || cleared["maxRuns"] != nil || cleared["expiresAt"] != nil {
		t.Fatalf("clear limits: %s, %+v", mcpErrorText(clearResult), cleared)
	}

	listResult, list := callMCPTool(t, session, "list_schedules", map[string]any{})
	if listResult.IsError || len(list["schedules"].([]any)) != 1 {
		t.Fatalf("schedule list: %s, %+v", mcpErrorText(listResult), list)
	}
}
