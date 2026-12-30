package server

import (
	"encoding/json"
	"testing"
)

// Keep registrations inline when the next frame depends on their state. Diff
// changes only depend on earlier changes for the same subscription, not the reader.
func TestSessionMessageNeedsOrderCoversStateRegistrations(t *testing.T) {
	ordered := []string{
		"workspace.archive.request", "workspace.worktree.archive.request",
		"workspace.archive.undo.request", "workspace.recovery.restore.request",
		"push.register.request", "push.unregister.request",
		"file.upload.request",
		"terminal.create.request",
		"terminal.input.request",
		"terminal.subscribe.request",
		"terminal.list.subscribe.request",
		"terminal.unsubscribe.request",
		"terminal.list.unsubscribe.request",
		"fs.file.subscribe.request",
	}
	if classifyInbound(json.RawMessage(`{"type":"agent.timeline.set_subscription.request"}`)).kind != inboundTimeline {
		t.Error("timeline view replacements must queue in order when all slots are active")
	}
	for _, msgType := range ordered {
		raw, _ := json.Marshal(map[string]any{"type": msgType, "requestId": "r1"})
		if classifyInbound(raw).kind != inboundInline {
			t.Errorf("%s must run inline, or later frames can overtake it", msgType)
		}
	}

	for _, msgType := range []string{"agent.message.send.request", "provider.snapshot.get.request", "ping"} {
		raw, _ := json.Marshal(map[string]any{"type": msgType})
		if classifyInbound(raw).kind != inboundConcurrent {
			t.Errorf("%s holds no socket state and must not block the read loop", msgType)
		}
	}
	for _, msgType := range []string{"checkout.diff.subscribe.request", "checkout.diff.unsubscribe.request"} {
		raw, _ := json.Marshal(map[string]any{"type": msgType, "subscriptionId": "pane"})
		if got := classifyInbound(raw); got.kind != inboundDiff || got.diffID != "pane" {
			t.Errorf("%s must be ordered with other changes to the same pane", msgType)
		}
	}
}

// Skills commands are applied in arrival order by the server's serial queue. They cannot run
// inline (each one scans and rewrites the skills directories) but they must not race either, so the
// read loop must route them through the queue rather than the generic concurrent path.
func TestSessionMessageSerializesSkillsCommands(t *testing.T) {
	for _, msgType := range []string{
		"agent.skills.get_status.request",
		"agent.skills.reconcile.request",
		"agent.skills.uninstall.request",
		"agent.skills.save_selection.request",
	} {
		raw, _ := json.Marshal(map[string]any{"type": msgType, "requestId": "r1"})
		if classifyInbound(raw).kind != inboundSkills {
			t.Errorf("%s must use the global FIFO without blocking the reader", msgType)
		}
	}

	for _, msgType := range []string{"agent.message.send.request", "provider.snapshot.get.request"} {
		raw, _ := json.Marshal(map[string]any{"type": msgType})
		if classifyInbound(raw).kind == inboundSkills {
			t.Errorf("%s does not touch the skills directories", msgType)
		}
	}
}
