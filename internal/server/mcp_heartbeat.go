package server

import (
	"context"
	"errors"

	"github.com/ByteTrue/byspace/internal/schedule"
)

// Only the internal, Agent-scoped catalog can offer these tools. The
// caller must also hold automation.manage. Never infer it from workspace.write.
var mcpHeartbeatTools = []mcpToolDefinition{
	{
		name: "create_heartbeat", title: "Create heartbeat",
		description: "Schedule a recurring prompt for this Agent. A matching name refreshes its Heartbeat.",
		permission:  "automation.manage", inputSchema: mcpCreateHeartbeatSchema, outputSchema: mcpScheduleSummaryOutputSchema,
	},
	{
		name: "delete_heartbeat", title: "Delete heartbeat",
		description: "Stop future prompts from one of this Agent's Heartbeats.",
		permission:  "automation.manage", inputSchema: mcpScheduleIDInputSchema, outputSchema: mcpSuccessOutputSchema,
	},
}

const mcpCreateHeartbeatSchema = `{
 "type":"object","additionalProperties":false,
 "properties":{
  "prompt":{"type":"string","minLength":1},
  "cron":{"type":"string","minLength":1,"description":"Five-field cron expression."},
  "timezone":{"type":"string","minLength":1,"description":"IANA time zone."},
  "name":{"type":"string"},
  "maxRuns":{"type":"integer","minimum":1},
  "expiresIn":{"type":"string","minLength":1,"description":"Relative expiry, for example 30s, 5m or 2h."}
 },
 "required":["prompt","cron"]
}`

func (r *mcpServerRuntime) mcpHeartbeat(ctx context.Context, tool string, input map[string]any) (map[string]any, error) {
	id := mcpCallerAgentIDFromContext(ctx)
	caller, _ := ctx.Value(permissionCallerKey{}).(permissionCaller)
	if id == "" || caller.mcpAllows == nil || (caller.actor != "" && caller.actor != id) {
		return nil, errors.New("Heartbeat requires an authorized Agent")
	}
	defer r.s.beginLifecycleMutation(id)()
	rec, err := r.s.queries().agentRecord(id)
	if err != nil {
		return nil, err
	}
	if !heartbeatTarget(rec) {
		return nil, errors.New("Heartbeat Agent unavailable")
	}
	if tool == "create_heartbeat" {
		if ctx.Err() != nil || !caller.mcpAllows("schedule.create.request") {
			return nil, errors.New("Heartbeat creation denied")
		}
		return r.saveMCPSchedule(input, schedule.Target{Type: "agent", AgentID: id})
	}
	scheduleID := mcpStringField(input, "id")
	beat, err := r.s.queries().inspectSchedule(scheduleID)
	if err != nil || beat == nil || beat.Target.Type != "agent" || beat.Target.AgentID != id {
		return nil, errors.New("Heartbeat not found for this Agent")
	}
	if ctx.Err() != nil || !caller.mcpAllows("schedule.delete.request") {
		return nil, errors.New("Heartbeat deletion denied")
	}
	if err := r.s.commands().deleteSchedule(scheduleID); err != nil {
		return nil, err
	}
	return map[string]any{"success": true}, nil
}
