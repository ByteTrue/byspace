package providers

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestOMPImageInputHelperProcess(t *testing.T) {
	if os.Getenv("BYSPACE_OMP_IMAGE_HELPER") != "1" {
		return
	}
	encoder := json.NewEncoder(os.Stdout)
	decoder := json.NewDecoder(os.Stdin)
	_ = encoder.Encode(map[string]any{"type": "ready", "protocolVersion": 1})
	var model map[string]any
	if os.Getenv("BYSPACE_IMAGE_INITIAL_MODEL") == "vision" {
		model = map[string]any{"provider": "fixture", "id": "vision", "input": []string{"text", "image"}}
	}
	for {
		var req map[string]any
		if decoder.Decode(&req) != nil {
			os.Exit(0)
		}
		data := map[string]any{}
		success := true
		switch req["type"] {
		case "get_state":
			data["sessionId"] = "image-session"
			data["sessionFile"] = "image-session.jsonl"
			data["model"] = model
		case "set_model":
			if req["modelId"] == "reject" {
				success = false
				break
			}
			model = map[string]any{"provider": "fixture", "id": req["modelId"]}
			switch req["modelId"] {
			case "vision":
				model["input"] = []string{"text", "image"}
			case "text":
				model["input"] = []string{"text"}
			case "empty":
				model["input"] = []string{}
			}
			data = model
		case "prompt", "steer":
			if req["message"] == "model event" {
				model = map[string]any{"provider": "fixture", "id": "text", "input": []string{"text"}}
				_ = encoder.Encode(map[string]any{"type": "model_changed", "model": model})
			}
			if req["message"] == "forget model" {
				model = nil
			}
			if req["message"] == "exit helper" {
				os.Exit(0)
			}
			raw, _ := json.Marshal(req)
			if os.WriteFile(os.Getenv("BYSPACE_OMP_IMAGE_CAPTURE"), raw, 0o600) != nil {
				os.Exit(2)
			}
			data["requestId"] = req["id"]
			data["agentInvoked"] = strings.HasPrefix(req["message"].(string), "keep running")
		}
		_ = encoder.Encode(map[string]any{"type": "response", "id": req["id"], "command": req["type"], "success": success, "error": "model rejected", "data": data})
	}
}

func startOMPImageSession(t *testing.T) (*OMPManagedSession, string) {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	capture := filepath.Join(dir, "capture.json")
	session, err := StartOMPSession(LaunchConfig{
		Provider: "omp", Cwd: dir,
		Env: append(os.Environ(), "BYSPACE_OMP_IMAGE_HELPER=1", "BYSPACE_OMP_IMAGE_CAPTURE="+capture),
	}, binary, []string{"-test.run=^TestOMPImageInputHelperProcess$", "--"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session, capture
}

func TestOMPImageInputUsesCurrentModelAndOwnsFileHints(t *testing.T) {
	session, capture := startOMPImageSession(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	images := []sdk.ImageContent{{Type: "image", Data: "aGVsbG8=", MimeType: "image/png"}}
	var paths []string
	for _, model := range []string{"initial", "text", "vision", "reject", "empty", "unknown"} {
		if model != "initial" {
			_, err := session.SetModel(ctx, "fixture", model)
			if (err != nil) != (model == "reject") {
				t.Fatalf("SetModel(%q): %v", model, err)
			}
		}
		vision := model == "vision" || model == "reject"
		if caps := CapabilitiesFor("omp", session); !caps.SupportsImages || !caps.SupportsAttachments {
			t.Fatalf("%s: attachments must remain available with file hints: %+v", model, caps)
		}
		for _, command := range []string{"prompt", "steer"} {
			var err error
			if command == "prompt" {
				err = session.Prompt(ctx, "inspect", images)
			} else {
				err = session.Steer(ctx, "inspect", images)
			}
			if err != nil {
				t.Fatalf("%s %s: %v", model, command, err)
			}
			raw, err := os.ReadFile(capture)
			if err != nil {
				t.Fatal(err)
			}
			var request map[string]any
			if err := json.Unmarshal(raw, &request); err != nil {
				t.Fatal(err)
			}
			if request["type"] != command {
				t.Fatalf("command = %v, want %s", request, command)
			}
			if vision {
				wire, _ := json.Marshal(request["images"])
				if string(wire) != `[{"data":"aGVsbG8=","mimeType":"image/png","type":"image"}]` || request["message"] != "inspect" {
					t.Fatalf("native image changed: %v", request)
				}
			} else {
				if _, sent := request["images"]; sent {
					t.Fatalf("unsupported images sent: %v", request)
				}
				message, _ := request["message"].(string)
				const prefix = "inspect\n\n[Image available at: "
				if !strings.HasPrefix(message, prefix) || !strings.HasSuffix(message, "]") {
					t.Fatalf("missing pinned file hint: %q", message)
				}
				path := strings.TrimSuffix(strings.TrimPrefix(message, prefix), "]")
				content, err := os.ReadFile(path)
				if err != nil || string(content) != "hello" || !filepath.IsAbs(path) {
					t.Fatalf("hint is not an accessible image: %q, %v", content, err)
				}
				if runtime.GOOS != "windows" {
					info, _ := os.Stat(path)
					parent, _ := os.Stat(filepath.Dir(path))
					if info.Mode().Perm() != 0o600 || parent.Mode().Perm() != 0o700 {
						t.Fatalf("non-private hint file: %v / %v", info.Mode(), parent.Mode())
					}
				}
				paths = append(paths, path)
			}
			if command == "prompt" {
				if err := session.WaitForFinish(ctx); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	for _, path := range paths {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("file removed before session close: %v", err)
		}
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("file survives session close: %s (%v)", path, err)
		}
	}
}

func TestOMPImageFilesAreIsolatedAndRemovedOnProcessExit(t *testing.T) {
	first, firstCapture := startOMPImageSession(t)
	second, secondCapture := startOMPImageSession(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	images := []sdk.ImageContent{{Data: "aGVsbG8=", MimeType: "image/png"}}
	hint := func(session *OMPManagedSession, capture string) string {
		t.Helper()
		if err := session.Prompt(ctx, "keep running", images); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(capture)
		if err != nil {
			t.Fatal(err)
		}
		var request map[string]any
		if err := json.Unmarshal(raw, &request); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSuffix(strings.TrimPrefix(request["message"].(string), "keep running\n\n[Image available at: "), "]")
	}
	firstPath := hint(first, firstCapture)
	secondPath := hint(second, secondCapture)
	if firstPath == secondPath {
		t.Fatalf("sessions share private image path: %s", firstPath)
	}
	_ = first.Steer(ctx, "exit helper", nil)
	if err := first.WaitForFinish(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("process exit must settle the turn: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(filepath.Dir(firstPath))); !os.IsNotExist(err) {
		t.Fatalf("process exit left attachment root: %v", err)
	}
	if content, err := os.ReadFile(secondPath); err != nil || string(content) != "hello" {
		t.Fatalf("other session lost attachment: %q / %v", content, err)
	}
}

func TestOMPImageInputRefreshesStateAndResumedHistory(t *testing.T) {
	t.Setenv("BYSPACE_IMAGE_INITIAL_MODEL", "vision")
	for _, load := range []string{"state", "history"} {
		t.Run(load, func(t *testing.T) {
			session, capture := startOMPImageSession(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			refresh := func() {
				t.Helper()
				if load == "history" {
					if err := session.LoadNativeHistory(ctx); err != nil {
						t.Fatal(err)
					}
					return
				}
				if _, err := session.GetState(ctx); err != nil {
					t.Fatal(err)
				}
			}
			request := func(message string, images []sdk.ImageContent) map[string]any {
				t.Helper()
				if err := session.Steer(ctx, message, images); err != nil {
					t.Fatal(err)
				}
				raw, err := os.ReadFile(capture)
				if err != nil {
					t.Fatal(err)
				}
				var request map[string]any
				if err := json.Unmarshal(raw, &request); err != nil {
					t.Fatal(err)
				}
				return request
			}
			refresh()
			images := []sdk.ImageContent{{Data: "aGVsbG8=", MimeType: "image/png"}}
			wire := request("inspect", images)
			if wire["images"] == nil || wire["message"] != "inspect" {
				t.Fatalf("%s did not enable native input: %v", load, wire)
			}
			request("forget model", nil)
			refresh()
			wire = request("inspect", images)
			if wire["images"] != nil || !strings.HasPrefix(wire["message"].(string), "inspect\n\n[Image available at: ") {
				t.Fatalf("missing model retained stale native input: %v", wire)
			}
		})
	}
}

func TestOMPImageInputFollowsNativeModelEvents(t *testing.T) {
	session, capture := startOMPImageSession(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := session.SetModel(ctx, "fixture", "vision"); err != nil {
		t.Fatal(err)
	}
	if err := session.Steer(ctx, "model event", nil); err != nil {
		t.Fatal(err)
	}
	images := []sdk.ImageContent{{Data: "not-base64-private-image", MimeType: "image/png"}, {Data: "aGVsbG8=", MimeType: "image/png"}}
	if err := session.Steer(ctx, "", images); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	var request map[string]any
	if err := json.Unmarshal(raw, &request); err != nil {
		t.Fatal(err)
	}
	message := request["message"].(string)
	if request["images"] != nil || !strings.HasPrefix(message, "[Image attachment omitted: failed to write local file (") || !strings.Contains(message, ")]\n\n[Image available at: ") || strings.Contains(message, images[0].Data) || strings.Contains(message, images[1].Data) {
		t.Fatalf("model event retained unsupported images or lost safe hints: %v", request)
	}
}
