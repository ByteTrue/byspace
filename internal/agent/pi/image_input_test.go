package pi

import (
	"bufio"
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

// This peer implements the pinned Pi JSONL commands, without loading a provider or a model.
func TestImageInputHelperProcess(t *testing.T) {
	if os.Getenv("BYSPACE_PI_IMAGE_HELPER") != "1" {
		return
	}
	encoder := json.NewEncoder(os.Stdout)
	scanner := bufio.NewScanner(os.Stdin)
	var model map[string]any
	if os.Getenv("BYSPACE_IMAGE_INITIAL_MODEL") == "vision" {
		model = map[string]any{"provider": "fixture", "id": "vision", "input": []string{"text", "image"}}
	}
	for scanner.Scan() {
		var req map[string]any
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			os.Exit(2)
		}
		data := map[string]any{}
		success := true
		switch req["type"] {
		case "get_state":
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
			if req["message"] == "forget model" {
				model = nil
			}
			if req["message"] == "exit helper" {
				os.Exit(0)
			}
			_ = encoder.Encode(map[string]any{"type": "image_test_capture", "request": req})
			data["agentInvoked"] = false
		}
		_ = encoder.Encode(map[string]any{"type": "response", "id": req["id"], "command": req["type"], "success": success, "error": "model rejected", "data": data})
	}
	os.Exit(0)
}

func startImageInputSession(t *testing.T) (*Session, <-chan map[string]any) {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	session, err := StartSession(LaunchOptions{
		Command: binary, Args: []string{"-test.run=^TestImageInputHelperProcess$", "--"},
		Cwd: t.TempDir(), Env: append(os.Environ(), "BYSPACE_PI_IMAGE_HELPER=1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	captures := make(chan map[string]any, 10)
	session.OnEvent(func(event map[string]any) {
		if event["type"] == "image_test_capture" {
			captures <- event["request"].(map[string]any)
		}
	})
	return session, captures
}

func TestPiImageInputUsesCurrentModelAndOwnsFileHints(t *testing.T) {
	session, captures := startImageInputSession(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	images := []ImageContent{{Type: "image", Data: "aGVsbG8=", MimeType: "image/png"}}
	var paths []string
	for _, model := range []string{"initial", "text", "vision", "reject", "empty", "unknown"} {
		if model != "initial" {
			_, err := session.SetModel(ctx, "fixture", model)
			if (err != nil) != (model == "reject") {
				t.Fatalf("SetModel(%q): %v", model, err)
			}
		}
		vision := model == "vision" || model == "reject"
		if caps := session.Capabilities(); !caps.SupportsImages || !caps.SupportsAttachments {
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
			var request map[string]any
			select {
			case request = <-captures:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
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

func TestPiImageFilesAreIsolatedAndRemovedOnProcessExit(t *testing.T) {
	first, firstCaptures := startImageInputSession(t)
	second, secondCaptures := startImageInputSession(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	images := []ImageContent{{Data: "aGVsbG8=", MimeType: "image/png"}}
	hint := func(session *Session, captures <-chan map[string]any) string {
		t.Helper()
		if err := session.Steer(ctx, "inspect", images); err != nil {
			t.Fatal(err)
		}
		select {
		case request := <-captures:
			message := request["message"].(string)
			return strings.TrimSuffix(strings.TrimPrefix(message, "inspect\n\n[Image available at: "), "]")
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return ""
		}
	}
	firstPath := hint(first, firstCaptures)
	secondPath := hint(second, secondCaptures)
	if firstPath == secondPath {
		t.Fatalf("sessions share private image path: %s", firstPath)
	}
	if repeated := hint(second, secondCaptures); repeated != secondPath {
		t.Fatalf("same session did not reuse image: %s / %s", repeated, secondPath)
	}
	exited := make(chan struct{})
	first.OnEvent(func(event map[string]any) {
		if event["type"] == "process_exit" {
			close(exited)
		}
	})
	_ = first.Steer(ctx, "exit helper", nil)
	select {
	case <-exited:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := os.Stat(filepath.Dir(filepath.Dir(firstPath))); !os.IsNotExist(err) {
		t.Fatalf("process exit left attachment root: %v", err)
	}
	if content, err := os.ReadFile(secondPath); err != nil || string(content) != "hello" {
		t.Fatalf("other session lost attachment: %q / %v", content, err)
	}
}

func readPiImageCapture(t *testing.T, ctx context.Context, captures <-chan map[string]any) map[string]any {
	t.Helper()
	select {
	case request := <-captures:
		return request
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		return nil
	}
}

func TestPiImageInputRefreshesMissingModelFromState(t *testing.T) {
	t.Setenv("BYSPACE_IMAGE_INITIAL_MODEL", "vision")
	session, captures := startImageInputSession(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	state, err := session.GetState(ctx)
	if err != nil || state.Model == nil || len(state.Model.Input) != 2 {
		t.Fatalf("vision state = %+v / %v", state, err)
	}
	images := []ImageContent{{Data: "aGVsbG8=", MimeType: "image/png"}}
	if err := session.Steer(ctx, "inspect", images); err != nil {
		t.Fatal(err)
	}
	request := readPiImageCapture(t, ctx, captures)
	if request["images"] == nil || request["message"] != "inspect" {
		t.Fatalf("state did not enable native input: %v", request)
	}
	if err := session.Steer(ctx, "forget model", nil); err != nil {
		t.Fatal(err)
	}
	readPiImageCapture(t, ctx, captures)
	state, err = session.GetState(ctx)
	if err != nil || state.Model != nil {
		t.Fatalf("missing model state = %+v / %v", state, err)
	}
	if err := session.Steer(ctx, "inspect", images); err != nil {
		t.Fatal(err)
	}
	request = readPiImageCapture(t, ctx, captures)
	if request["images"] != nil || !strings.HasPrefix(request["message"].(string), "inspect\n\n[Image available at: ") {
		t.Fatalf("missing model retained stale native input: %v", request)
	}
}

func TestPiImageOnlyInputPreservesHintsAndReportsOmissions(t *testing.T) {
	session, captures := startImageInputSession(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	images := []ImageContent{{Data: "not-base64-private-image", MimeType: "image/png"}, {Data: "aGVsbG8=", MimeType: "image/png"}}
	if err := session.Steer(ctx, "", images); err != nil {
		t.Fatal(err)
	}
	select {
	case request := <-captures:
		message := request["message"].(string)
		if request["images"] != nil || !strings.HasPrefix(message, "[Image attachment omitted: failed to write local file (") || !strings.Contains(message, ")]\n\n[Image available at: ") || strings.Contains(message, images[0].Data) || strings.Contains(message, images[1].Data) {
			t.Fatalf("image-only input lost safe ordered diagnostics: %v", request)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestPiFirstImageWithCheckpoint(t *testing.T) {
	for _, model := range []string{"vision", "unknown"} {
		t.Run(model, func(t *testing.T) {
			t.Setenv("BYSPACE_IMAGE_INITIAL_MODEL", model)
			session, captures := startImageInputSession(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			suffix := "\n\n" + sdk.FormatSystemNotificationPrompt("[BySpace archived Chief checkpoint context. Background only.]\nBYSPACE_CHECKPOINT_REQUEST_TOKEN:current\n\nCheckpoint 1: approved")
			if err := session.Prompt(sdk.WithRequestToken(ctx, "current"), "inspect"+suffix, []ImageContent{{Data: "aGVsbG8=", MimeType: "image/png"}}); err != nil {
				t.Fatal(err)
			}
			request := readPiImageCapture(t, ctx, captures)
			message, _ := request["message"].(string)
			visible, ok := strings.CutSuffix(message, suffix)
			if !ok {
				t.Fatal("image hint displaced checkpoint suffix")
			}
			if model == "vision" {
				if request["images"] == nil || visible != "inspect" {
					t.Fatal("first prompt lost native image")
				}
			} else if request["images"] != nil || !strings.HasPrefix(visible, "inspect\n\n[Image available at: ") {
				t.Fatal("missing file hint for unknown model")
			}
			if entries := session.Timeline(); len(entries) == 0 || entries[0].Item.Text != visible {
				t.Fatal("visible timeline should contain only user text and any image hint")
			}
		})
	}
}
