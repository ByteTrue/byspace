package pi

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The test binary acts as a minimal Pi RPC peer so the real SeedHandoffContext round-trip and payload
// shape are exercised without depending on an installed Pi CLI.
func TestSeedHandoffContextHelperProcess(t *testing.T) {
	if os.Getenv("BYSPACE_SEED_CONTEXT_HELPER") != "1" {
		t.Skip("helper process")
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		var req struct {
			ID      string `json:"id"`
			Type    string `json:"type"`
			Message string `json:"message"`
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil || req.Type != "prompt" || req.ID == "" {
			continue
		}
		const prefix = "/byspace_notify "
		if !strings.HasPrefix(req.Message, prefix) {
			continue
		}
		raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(req.Message, prefix))
		if err != nil {
			continue
		}
		var payload struct {
			Text       string `json:"text"`
			RequestID  string `json:"requestId"`
			CustomType string `json:"customType"`
			Display    *bool  `json:"display"`
		}
		if json.Unmarshal(raw, &payload) != nil {
			continue
		}
		if capture := os.Getenv("BYSPACE_SEED_CONTEXT_CAPTURE"); capture != "" {
			_ = os.WriteFile(capture, raw, 0o600)
		}
		response, _ := json.Marshal(map[string]any{"type": "response", "id": req.ID, "command": "prompt", "success": true, "data": map[string]any{}})
		fmt.Println(string(response))
		result, _ := json.Marshal(map[string]any{"requestId": payload.RequestID, "ok": true})
		notification, _ := json.Marshal(map[string]any{"type": "extension_ui_request", "method": "notify", "message": CommandResultMarker + " " + string(result)})
		fmt.Println(string(notification))
	}
}

func TestSeedHandoffContextSendsHiddenHandoffCustomMessage(t *testing.T) {
	dir := t.TempDir()
	capture := filepath.Join(dir, "payload.json")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	sess, err := StartSession(LaunchOptions{
		Command: binary,
		Args:    []string{"-test.run=^TestSeedHandoffContextHelperProcess$", "--"},
		Cwd:     dir,
		Env:     append(os.Environ(), "BYSPACE_SEED_CONTEXT_HELPER=1", "BYSPACE_SEED_CONTEXT_CAPTURE="+capture),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := sess.SeedHandoffContext(ctx, "hidden handoff context"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Text       string `json:"text"`
		CustomType string `json:"customType"`
		Display    *bool  `json:"display"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Text != "hidden handoff context" || payload.CustomType != "byspace-handoff" || payload.Display == nil || *payload.Display {
		t.Fatalf("SeedHandoffContext payload = %+v (%s)", payload, raw)
	}
	if len(sess.Timeline()) != 0 {
		t.Fatalf("hidden context entered the timeline: %+v", sess.Timeline())
	}
}

func TestLoadTimelineSkipsHiddenHandoffContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	rows := []string{
		`{"type":"session","version":3,"id":"sess-hidden","cwd":"/tmp","timestamp":"2026-12-19T00:00:00Z"}`,
		`{"type":"custom_message","id":"c1","parentId":null,"customType":"byspace-handoff","display":false,"content":"hidden handoff context","timestamp":"2026-12-19T00:00:01Z"}`,
		`{"type":"message","id":"m1","parentId":"c1","timestamp":"2026-12-19T00:00:02Z","message":{"role":"user","content":[{"type":"text","text":"real question"}]}}`,
		`{"type":"message","id":"m2","parentId":"m1","timestamp":"2026-12-19T00:00:03Z","message":{"role":"assistant","content":[{"type":"text","text":"real answer"}]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := LoadTimelineFromJSONL(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Item.Text != "real question" || entries[1].Item.Text != "real answer" {
		t.Fatalf("timeline leaked hidden handoff context: %+v", entries)
	}
}
