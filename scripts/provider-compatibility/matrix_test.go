//go:build providercompat

package compatibility

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestProviderCompatibility(t *testing.T) {
	cfg, model := isolatedProvider(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	start := func() providers.ManagedSession {
		t.Helper()
		session, err := providers.StartProviderSession(cfg)
		must(t, err)
		return session
	}
	session := start()
	defer func() {
		if session != nil {
			session.Close()
		}
	}()
	runTurn(t, ctx, session, model, "seed")
	runTurn(t, ctx, session, model, "followup")
	state, err := session.GetState(ctx)
	must(t, err)
	cfg.SessionHandle = state.SessionID
	if cfg.Provider == "claude" || cfg.Provider == "pi" {
		cfg.SessionHandle = state.SessionFile
	}
	if cfg.SessionHandle == "" || state.SessionID == "" {
		t.Fatal("missing resume handle or session id")
	}
	if closer, ok := session.(interface{ CloseAndWait() error }); ok {
		must(t, closer.CloseAndWait())
	} else {
		must(t, session.Close())
	}
	session = nil
	providers.ShutdownOpenCodePool()
	session = start()
	var history []sdk.TimelineEntry
	switch cfg.Provider {
	case "claude":
		history, err = providers.LoadClaudeTimelineFromJSONL(cfg.SessionHandle)
	case "pi":
		history, err = pi.LoadTimelineFromJSONL(cfg.SessionHandle)
	case "acp": // session/load replays the transcript during initialization.
	default:
		err = session.(interface{ LoadNativeHistory(context.Context) error }).LoadNativeHistory(ctx)
	}
	must(t, err)
	if history != nil {
		session.SeedTimeline(history)
	}
	// ACP session/load can still be delivering replay events at startup.
	runTurn(t, ctx, session, model, "resume")
	for _, want := range []string{"reply-seed", "reply-followup"} {
		count := 0
		for _, row := range session.Timeline() {
			if row.Item.Text == want {
				count++
			}
		}
		if count != 1 {
			for _, r := range session.Timeline() {
				t.Logf("%s %.120q", r.Item.Type, r.Item.Text)
			}
			t.Errorf("restored %s %d times, want once", want, count)
		}
	}
	resumed, err := session.GetState(ctx)
	must(t, err)
	if resumed.SessionID != state.SessionID {
		t.Error("resume created another session")
	}
	runTurn(t, ctx, session, model, "stop")
	runTurn(t, ctx, session, model, "resend")
	runTurn(t, ctx, session, model, "tool")
	if !model.turn.Load().result.Load() {
		t.Error("missing tool result on the wire")
	}
	if cfg.Provider == "claude" || cfg.Provider == "pi" {
		data, err := os.ReadFile("output.txt")
		must(t, err)
		if string(data) != "fixture" {
			t.Error("wrong file contents")
		}
	}
	// OpenCode can publish idle before it finishes delivering tool updates.
	if oc, ok := session.(*providers.OpenCodeSession); ok {
		must(t, oc.LoadNativeHistory(ctx))
	}
	wantStatus := "completed"
	if cfg.Provider == "codex" {
		wantStatus = "failed"
	} // The command was declined.
	foundTool := false
	for _, row := range session.Timeline() {
		if row.Item.Type == "tool_call" {
			t.Log("tool", row.Item.Name, row.Item.Status)
			foundTool = true
			if row.Item.Status != wantStatus {
				t.Errorf("tool state = %q, want %q", row.Item.Status, wantStatus)
			}
		}
	}
	if !foundTool {
		t.Error("no tool call in timeline")
	}
	// The ACP host's elicitation contract is exercised by TestACPElicitationForm.
	if cfg.Provider != "acp" {
		runTurn(t, ctx, session, model, "form")
		if !model.turn.Load().result.Load() {
			t.Error("missing selection on the wire")
		}
	}
}

func runTurn(t *testing.T, parent context.Context, session providers.ManagedSession, model *loopbackModel, step string) {
	t.Helper()
	t.Log(step)
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	turn := &modelTurn{step: step, held: make(chan struct{}, 1)}
	model.turn.Store(turn)
	var images []sdk.ImageContent
	if step == "followup" {
		images = []sdk.ImageContent{{Type: "image", MimeType: "image/png", Data: "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="}}
	}
	if codex, ok := session.(*providers.CodexSession); ok {
		codex.SetFeatureValues(object{"plan_mode": step == "form"})
	}
	must(t, session.Prompt(ctx, "prompt-"+step, images))
	if step == "stop" {
		select {
		case <-turn.held:
			must(t, session.Abort(ctx))
		case <-ctx.Done():
			t.Fatal("model did not receive turn to abort", session.LastError())
		}
	}
	if step == "form" || (step == "tool" && model.provider != "pi") {
		respond(t, ctx, session, step, model.provider)
	}
	err := session.WaitForFinish(ctx)
	if step == "stop" && errors.Is(err, providers.ErrACPTurnCanceled) {
		err = nil
	}
	if err != nil || session.Status() != "idle" || !turn.received.Load() {
		t.Fatalf("%s: wait=%v status=%s received=%v error=%s", step, err, session.Status(), turn.received.Load(), session.LastError())
	}
	if step != "stop" && session.LastAssistantText() != "reply-"+step {
		t.Fatalf("%s: unexpected assistant response: %q", step, session.LastAssistantText())
	}
	if (step == "followup" || step == "resume") && !turn.context.Load() {
		t.Errorf("%s: lost conversation context", step)
	}
	if len(images) > 0 && !turn.image.Load() {
		t.Error("image missing from model request")
	}
	if len(session.PendingPermissions()) != 0 {
		t.Error("unresolved permission")
	}
}

func respond(t *testing.T, ctx context.Context, session providers.ManagedSession, step, provider string) {
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			t.Fatal("missing permission", step, session.LastError())
		case <-tick.C:
			pending := session.PendingPermissions()
			if len(pending) == 0 {
				if session.Status() == "idle" {
					t.Fatal("turn ended without permission", step, session.LastError())
				}
				continue
			}
			req := pending[0]
			answer := object{"behavior": "allow"}
			t.Log("interaction", req["kind"], req["name"])
			if step == "tool" && req["kind"] != "tool" {
				t.Fatal("expected tool permission")
			}
			if step == "form" {
				if req["kind"] != "question" {
					t.Fatal("expected a question")
				}
				var input struct {
					Questions []struct{ ID, Question string }
				}
				must(t, json.Unmarshal([]byte(asJSON(req["input"])), &input))
				if len(input.Questions) != 1 {
					t.Fatal("expected a single question")
				}
				key := input.Questions[0].ID
				if provider == "pi" {
					key = pi.QuestionResponseHeader
				}
				if key == "" {
					key = input.Questions[0].Question
				}
				answer = object{"behavior": "allow", "updatedInput": object{"answers": object{key: "Azure47"}}}
			} else if provider == "codex" {
				answer = object{"behavior": "deny"}
			}
			id, _ := req["id"].(string)
			if id == "" {
				t.Fatal("missing permission ID")
			}
			must(t, session.RespondToPermission(id, answer))
			return
		}
	}
}
