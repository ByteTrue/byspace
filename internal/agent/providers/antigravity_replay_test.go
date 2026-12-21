package providers

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAGYReplayProcess(t *testing.T) {
	dir := os.Getenv("BYSPACE_AGY_REPLAY_DIR")
	if dir == "" {
		return
	}
	decoder, encoder := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	for {
		var req map[string]any
		if decoder.Decode(&req) != nil {
			os.Exit(0)
		}
		result := map[string]any{}
		switch req["method"] {
		case "initialize":
			name := os.Getenv("BYSPACE_AGY_REPLAY_NAME")
			if name == "" {
				name = "Antigravity ACP Server"
			}
			result["agentInfo"] = map[string]any{"name": name, "version": os.Getenv("BYSPACE_AGY_REPLAY_VERSION")}
			result["agentCapabilities"] = map[string]any{"loadSession": true, "sessionCapabilities": map[string]any{"list": map[string]any{}, "close": map[string]any{}}}
		case "session/list":
			result["sessions"] = []any{map[string]any{"sessionId": "root", "cwd": dir}}
		case "session/load":
			if os.Getenv("BYSPACE_AGY_REPLAY_UNGATED") == "1" {
				_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "root", "update": map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": "initial question"}}}})
			}
			result["sessionId"] = "root"
			_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result})
			if os.Getenv("BYSPACE_AGY_REPLAY_STREAM") == "1" {
				stopped := make(chan struct{})
				go func() {
					var ignored any
					_ = decoder.Decode(&ignored)
					close(stopped)
				}()
				ticker := time.NewTicker(10 * time.Millisecond)
				defer ticker.Stop()
				for {
					_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "root", "update": map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": "late noise"}}}})
					select {
					case <-stopped:
						os.Exit(0)
					case <-ticker.C:
					}
				}
			}
			// Keep native activity flowing while Windows completes fixture file writes.
			// The controlled gate, not filesystem latency, defines the late replay boundary.
			stopActivity, activityStopped := make(chan struct{}), make(chan struct{})
			go func() {
				defer close(activityStopped)
				ticker := time.NewTicker(10 * time.Millisecond)
				defer ticker.Stop()
				for {
					_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "root", "update": map[string]any{"sessionUpdate": "usage_update", "used": 0, "size": 1000}}})
					select {
					case <-stopActivity:
						return
					case <-ticker.C:
					}
				}
			}()
			_ = os.WriteFile(filepath.Join(dir, "responded"), nil, 0600)
			for os.Getenv("BYSPACE_AGY_REPLAY_UNGATED") != "1" {
				if _, err := os.Stat(filepath.Join(dir, "release")); err == nil {
					break
				}
				time.Sleep(time.Millisecond)
			}
			agyWriteSteps(t, dir, "root", false, agyPlanner(agyCall("invoke_subagent", nil)), agyCreated("late-worker"))
			agyWriteSteps(t, dir, "late-worker", false, agyReply("late child answer"))
			close(stopActivity)
			<-activityStopped
			_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "root", "update": map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": "late history question"}}}})
			continue
		}
		_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result})
	}
}

func agyReplayLaunch(t *testing.T, version string) (LaunchConfig, ProviderSpec, string) {
	t.Helper()
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg := LaunchConfig{Provider: "agy", Cwd: dir, SessionHandle: "root", Env: []string{"SystemRoot=" + os.Getenv("SystemRoot"), "HOME=" + dir, "USERPROFILE=" + dir, "BYSPACE_AGY_REPLAY_DIR=" + dir, "BYSPACE_AGY_REPLAY_VERSION=" + version}}
	return cfg, ProviderSpec{ID: "agy", Binary: exe, DefaultArgs: []string{"-test.run=^TestAGYReplayProcess$", "acp", "--app-data-dir", dir}}, dir
}

func awaitAGYReplayResponse(t *testing.T, dir string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		if _, err := os.Stat(filepath.Join(dir, "responded")); err == nil {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("fixture did not send load response")
		case <-time.After(time.Millisecond):
		}
	}
}

func releaseAGYReplay(t *testing.T, dir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestAGYOldServerWaitsForLateReplayBeforeChildrenReady(t *testing.T) {
	cfg, spec, dir := agyReplayLaunch(t, "1.5.14")
	type opened struct {
		s   *ACPSession
		err error
	}
	done := make(chan opened, 1)
	go func() {
		s, err := StartACPSession(cfg, spec, "")
		done <- opened{s, err}
	}()
	awaitAGYReplayResponse(t, dir)
	select {
	case result := <-done:
		releaseAGYReplay(t, dir)
		if result.s != nil {
			_ = result.s.CloseAndWait()
		}
		t.Fatalf("old server became ready before late history: %v", result.err)
	case <-time.After(30 * time.Millisecond):
	}
	releaseAGYReplay(t, dir)
	result := <-done
	if result.err != nil {
		t.Fatal(result.err)
	}
	defer result.s.CloseAndWait()
	rows := result.s.Timeline()
	if len(rows) != 1 || rows[0].Item.Text != "late history question" {
		t.Fatalf("late parent replay = %#v", rows)
	}
	children := result.s.ListSubagents("parent")
	if len(children) != 1 || children[0].ID != "late-worker" {
		t.Fatalf("late child replay = %#v", children)
	}
	childRows := agyChildTimeline(t, result.s, "late-worker")
	if len(childRows) != 1 || childRows[0].Item.Text != "late child answer" {
		t.Fatalf("late child timeline = %#v", childRows)
	}
}

func TestAGYOldServerHistoryDiscoveryWaitsBeforeRelease(t *testing.T) {
	cfg, spec, dir := agyReplayLaunch(t, "1.5.14")
	type discovered struct {
		preview string
		err     error
	}
	done := make(chan discovered, 1)
	go func() {
		rows, err := ListACPSessions(t.Context(), cfg, spec, "", dir, 1)
		preview := ""
		if len(rows) == 1 && rows[0].FirstPromptPreview != nil {
			preview = *rows[0].FirstPromptPreview
		}
		done <- discovered{preview, err}
	}()
	awaitAGYReplayResponse(t, dir)
	select {
	case result := <-done:
		releaseAGYReplay(t, dir)
		t.Fatalf("history released before late replay: %#v", result)
	case <-time.After(30 * time.Millisecond):
	}
	releaseAGYReplay(t, dir)
	result := <-done
	if result.err != nil || result.preview != "late history question" {
		t.Fatalf("late history preview = %#v", result)
	}
}

func TestAGYOldServerReplayWaitRespectsCancellation(t *testing.T) {
	for _, operation := range []string{"restore", "discovery"} {
		t.Run(operation, func(t *testing.T) {
			cfg, spec, dir := agyReplayLaunch(t, "1.5.14")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				if operation == "discovery" {
					_, err := ListACPSessions(ctx, cfg, spec, "", dir, 1)
					done <- err
					return
				}
				s, err := startACPSession(ctx, cfg, spec, "")
				if s != nil {
					_ = s.CloseAndWait()
				}
				done <- err
			}()
			awaitAGYReplayResponse(t, dir)
			cancel()
			releaseAGYReplay(t, dir)
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatalf("replay cancellation = %v", err)
			}
		})
	}
}

func TestAGYModernServerEndsReplayAtResponse(t *testing.T) {
	for _, version := range []string{"1.5.15", "1.5.30-beta.1", "1.6.0", "2.0.0"} {
		t.Run(version, func(t *testing.T) {
			cfg, spec, _ := agyReplayLaunch(t, version)
			// The peer keeps sending post-response history, so a quiet window never arrives.
			cfg.Env = append(cfg.Env, "BYSPACE_AGY_REPLAY_STREAM=1")
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			s, err := startACPSession(ctx, cfg, spec, "")
			if err != nil {
				t.Fatalf("modern server waited for post-response replay: %v", err)
			}
			defer s.CloseAndWait()
			if rows := s.Timeline(); len(rows) != 0 {
				t.Fatalf("post-response history entered modern timeline: %#v", rows)
			}
		})
	}
}

func TestAGYModernHistoryStopsAtWireResponse(t *testing.T) {
	cfg, spec, dir := agyReplayLaunch(t, "1.5.15")
	cfg.Env = append(cfg.Env, "BYSPACE_AGY_REPLAY_UNGATED=1")
	rows, err := ListACPSessions(t.Context(), cfg, spec, "", dir, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].FirstPromptPreview == nil || *rows[0].FirstPromptPreview != "initial question" || rows[0].LastPromptPreview == nil || *rows[0].LastPromptPreview != "initial question" {
		t.Fatalf("modern response included post-response history: %#v", rows)
	}
}

func TestAGYUnrecognizedServerRetainsQuietWindow(t *testing.T) {
	for _, server := range []struct{ name, version string }{
		{"Other ACP Server", "1.5.30"},
		{"Antigravity ACP Server", "unrecognized"},
		{"Antigravity ACP Server", "1.5.15 trailing junk"},
	} {
		t.Run(server.name+"/"+server.version, func(t *testing.T) {
			cfg, spec, dir := agyReplayLaunch(t, server.version)
			cfg.Env = append(cfg.Env, "BYSPACE_AGY_REPLAY_NAME="+server.name, "BYSPACE_AGY_REPLAY_UNGATED=1")
			rows, err := ListACPSessions(t.Context(), cfg, spec, "", dir, 1)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 1 || rows[0].FirstPromptPreview == nil || *rows[0].FirstPromptPreview != "initial question" || rows[0].LastPromptPreview == nil || *rows[0].LastPromptPreview != "late history question" {
				t.Fatalf("unrecognized server lost late replay: %#v", rows)
			}
		})
	}
}
