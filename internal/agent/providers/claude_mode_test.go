package providers

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func startClaudeModeFixture(t *testing.T, extraEnv ...string) (*ClaudeSession, string) {
	t.Helper()
	dir := t.TempDir()
	binary := filepath.Join(dir, "claude-mode.exe")
	if out, err := exec.Command("go", "build", "-o", binary, "./testdata/claude-mode").CombinedOutput(); err != nil {
		t.Fatalf("build fixture: %v\n%s", err, out)
	}
	capture := filepath.Join(dir, "wire.jsonl")
	config := map[string]any{"command": []any{binary}, "disallowedTools": []any{"WebSearch"}}
	session, err := StartClaudeSession(LaunchConfig{
		Provider: "claude", Cwd: dir, ModeID: "default", ProviderConfig: config,
		ProviderOptions: map[string]any{"allowedTools": []any{"Read"}, "disallowedTools": []any{"Bash"}, "settings": map[string]any{"disableBypassPermissionsMode": "disable"}},
		Env:             append(os.Environ(), append([]string{"CLAUDE_CONFIG_DIR=" + dir, "BYSPACE_CLAUDE_CAPTURE=" + capture}, extraEnv...)...),
	}, binary)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := session.GetCommands(ctx); err != nil {
		t.Fatal(err)
	}
	// An acknowledged request is also a barrier after the initial result frame.
	if _, err := session.SetModel(ctx, "claude", "sonnet"); err != nil {
		t.Fatal(err)
	}
	return session, capture
}

func claudeModeWire(t *testing.T, path string) []map[string]any {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	dec := json.NewDecoder(file)
	var frames []map[string]any
	for dec.More() {
		var frame map[string]any
		if err := dec.Decode(&frame); err != nil {
			t.Fatal(err)
		}
		frames = append(frames, frame)
	}
	return frames
}

func TestClaudeModeChangesKeepIdleAndActiveSession(t *testing.T) {
	session, capture := startClaudeModeFixture(t)
	setter, ok := any(session).(ModeSetter)
	if !ok {
		t.Fatal("Claude does not support acknowledged live mode changes")
	}
	before, _ := session.GetState(t.Context())
	if before.SessionID != "262-native-session" || session.Status() != "idle" {
		t.Fatalf("initial state: %+v, %s", before, session.Status())
	}
	for _, mode := range []string{"acceptEdits", "plan", "default"} {
		if err := setter.SetMode(t.Context(), mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := session.Prompt(t.Context(), "stay active", nil); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"plan", "auto"} {
		if err := setter.SetMode(t.Context(), mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := setter.SetMode(t.Context(), "bypassPermissions"); err == nil || !strings.Contains(err.Error(), "disabled by policy") {
		t.Fatalf("managed bypass restriction was not preserved: %v", err)
	}
	after, _ := session.GetState(t.Context())
	if after.SessionID != before.SessionID || after.SessionFile != before.SessionFile || !after.IsStreaming {
		t.Fatalf("session replaced or interrupted: before=%+v after=%+v", before, after)
	}
	frames := claudeModeWire(t, capture)
	var launches int
	var modes []string
	for _, frame := range frames {
		if raw, ok := frame["args"].([]any); ok {
			launches++
			var args []string
			for _, arg := range raw {
				args = append(args, arg.(string))
			}
			for _, flag := range []string{"--permission-prompt-tool", "stdio", "--permission-mode", "default", "--allowedTools", "Read", "--disallowedTools", "Bash", "WebSearch"} {
				if !slices.Contains(args, flag) {
					t.Errorf("missing policy argument %q: %v", flag, args)
				}
			}
			if slices.Contains(args, "--dangerously-skip-permissions") {
				t.Fatal("launch bypasses configured policy")
			}
			settingsIndex := slices.Index(args, "--settings")
			var settings map[string]any
			if settingsIndex < 0 {
				t.Fatal("missing settings")
			}
			if err := json.Unmarshal([]byte(args[settingsIndex+1]), &settings); err != nil {
				t.Fatal(err)
			}
			if settings["disableBypassPermissionsMode"] != "disable" {
				t.Fatalf("lost policy: %v", settings)
			}
		}
		if req, ok := frame["request"].(map[string]any); ok && req["subtype"] == "set_permission_mode" {
			modes = append(modes, req["mode"].(string))
		}
	}
	if launches != 1 || !slices.Equal(modes, []string{"acceptEdits", "plan", "default", "plan", "auto", "bypassPermissions"}) {
		t.Fatalf("launches=%d modes=%v", launches, modes)
	}
}
