package mcphub

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// S1 tests for the Image capability, ported from Satchel's internal/mcpserver/server_test.go.
// Satchel injected the generator; here generation runs through the Hub config and a fake
// OpenAI Images vendor.

func TestImageCapabilitySwitchesTheGenerationTools(t *testing.T) {
	home := t.TempDir()
	writeHubConfig(t, home, `{"version":1,"capabilities":{"image":true,"webSearch":false}}`)
	list, err := connectHub(t, home).ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(toolNames(list.Tools), ","); got != "generate_image,generate_video,generation_result" {
		t.Fatalf("tools with Image on = %s", got)
	}

	vendor := newFakeImageVendor(t)
	home = t.TempDir()
	writeHubConfig(t, home, imageConfig(vendor.URL, t.TempDir(), `"image":false`))
	session := connectHub(t, home)
	list, err = session.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range toolNames(list.Tools) {
		if name == "generate_image" || name == "generate_video" || name == "generation_result" {
			t.Errorf("%s listed with Image off", name)
		}
	}
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "generate_image", Arguments: map[string]any{"prompt": "should not run"}})
	if err == nil && !result.IsError {
		t.Fatal("generate_image ran with Image off")
	}
	if vendor.calls.Load() != 0 {
		t.Fatal("the vendor was called with Image off")
	}
}

func TestGenerationToolsAreMagpieCompatible(t *testing.T) {
	home := t.TempDir()
	writeHubConfig(t, home, `{"version":1,"capabilities":{"image":true}}`)
	session := connectHub(t, home)
	list, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	tools := make(map[string]*mcp.Tool)
	for _, tool := range list.Tools {
		tools[tool.Name] = tool
	}

	generate := tools["generate_image"]
	if generate == nil {
		t.Fatal("generate_image is not listed")
	}
	if generate.Title != "Generate image" {
		t.Errorf("generate_image title = %q", generate.Title)
	}
	if !strings.Contains(generate.Description, "BySpace's MCP Hub settings") || !strings.Contains(generate.Description, "generation_result") {
		t.Errorf("generate_image description = %q", generate.Description)
	}
	if a := generate.Annotations; a == nil || a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint || a.OpenWorldHint == nil || !*a.OpenWorldHint {
		t.Errorf("generate_image annotations = %+v", generate.Annotations)
	}
	properties := schemaProperties(t, generate, "prompt")
	n := properties["n"].(map[string]any)
	if _, found := n["minimum"]; found {
		t.Errorf("generate_image n has a minimum: %+v", n)
	}
	if _, found := n["maximum"]; found {
		t.Errorf("generate_image n has a maximum: %+v", n)
	}
	for name, want := range map[string]string{
		"prompt":           "What to draw, or how to change the reference images.",
		"size":             "WIDTHxHEIGHT (1024x1024, 1536x1024, 1024x1536) or an aspect ratio (16:9). Default: the model's.",
		"n":                "How many images (default 1).",
		"reference_images": "Images to edit or draw from: local paths or public HTTP(S) URLs.",
		"quality":          "low, medium, high, xhigh, max or auto, for models that take it (xhigh and max: GPT Image 2.5 and later).",
		"complexity":       "low, medium or high: how much detail GPT Image 2.6 and later put in (default high).",
		"background":       "transparent, opaque or auto, for models that take it.",
		"resolution":       "How large to draw: 1K, 2K or 4K on the long side, with size's aspect ratio, for models that take it; auto for the model's own. Default: the user's setting.",
		"path":             "Where to save: a file or folder, relative to the MCP process's working directory or absolute; never overwritten.",
	} {
		if got := properties[name].(map[string]any)["description"]; got != want {
			t.Errorf("generate_image %s description = %q", name, got)
		}
	}
	if len(properties) != 9 {
		t.Errorf("generate_image has %d arguments, want 9: %v", len(properties), properties)
	}
	assertEnum(t, properties["quality"], []any{"low", "medium", "high", "xhigh", "max", "auto"})
	assertEnum(t, properties["complexity"], []any{"low", "medium", "high"})
	assertEnum(t, properties["resolution"], []any{"1K", "2K", "4K", "auto"})

	result := tools["generation_result"]
	if result == nil {
		t.Fatal("generation_result is not listed")
	}
	if result.Title != "Generation result" {
		t.Errorf("generation_result title = %q", result.Title)
	}
	if a := result.Annotations; a == nil || !a.ReadOnlyHint || a.OpenWorldHint == nil || *a.OpenWorldHint {
		t.Errorf("generation_result annotations = %+v", result.Annotations)
	}
	if got := schemaProperties(t, result, "id")["id"].(map[string]any)["description"]; got != "The id generate_image or generate_video answered with." {
		t.Errorf("generation_result id description = %q", got)
	}

	instructions := session.InitializeResult().Instructions
	if !strings.Contains(instructions, "generate_image") || !strings.Contains(instructions, "generation_result") {
		t.Errorf("instructions do not explain the Image tools: %q", instructions)
	}
}

func TestGenerateImageEndToEndOverMCP(t *testing.T) {
	vendor := newFakeImageVendor(t)
	outputDir := t.TempDir()
	home := t.TempDir()
	writeHubConfig(t, home, imageConfig(vendor.URL, outputDir, ""))
	result, err := connectHub(t, home).CallTool(context.Background(), &mcp.CallToolParams{
		Name: "generate_image", Arguments: map[string]any{"prompt": "A cat, in the rain!"},
	})
	if err != nil || result.IsError {
		t.Fatalf("CallTool = %+v, %v", result, err)
	}
	request := vendor.lastRequest(t)
	if request.path != "/v1/images/generations" || request.authorization != "Bearer image-key" {
		t.Errorf("vendor request = %s with %q", request.path, request.authorization)
	}
	if request.body["model"] != "gpt-image-2" || request.body["prompt"] != "A cat, in the rain!" || request.body["n"] != float64(1) {
		t.Errorf("vendor request body = %v", request.body)
	}

	files := savedFiles(t, outputDir)
	if len(files) != 1 || !strings.HasPrefix(filepath.Base(files[0]), "a-cat-in-the-rain-") || filepath.Ext(files[0]) != ".png" {
		t.Fatalf("saved files = %v, want one prompt-named PNG", files)
	}
	text := resultText(result)
	for _, want := range []string{"Generated with gpt-image-2, saved to:\n- " + files[0] + "\n", "The image is 4x2 pixels", "The model drew from this prompt: revised A cat, in the rain!"} {
		if !strings.Contains(text, want) {
			t.Errorf("result %q does not contain %q", text, want)
		}
	}
	structured, ok := result.StructuredContent.(map[string]any)
	if !ok || structured["status"] != "completed" || fmt.Sprint(structured["files"]) != fmt.Sprint([]any{files[0]}) {
		t.Errorf("structured result = %#v", result.StructuredContent)
	}
}

func TestGenerateImageSavesExclusivelyAndNumbers(t *testing.T) {
	vendor := newFakeImageVendor(t)
	outputDir := t.TempDir()
	home := t.TempDir()
	writeHubConfig(t, home, imageConfig(vendor.URL, outputDir, ""))
	session := connectHub(t, home)

	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "generate_image", Arguments: map[string]any{"prompt": "two dogs", "n": 2},
	})
	if err != nil || result.IsError {
		t.Fatalf("CallTool = %+v, %v", result, err)
	}
	files := savedFiles(t, outputDir)
	if len(files) != 2 || !strings.HasSuffix(files[0], "-1.png") || !strings.HasSuffix(files[1], "-2.png") {
		t.Fatalf("saved files = %v, want two numbered prompt-named PNGs", files)
	}

	target := filepath.Join(t.TempDir(), "hero.png")
	if err := os.WriteFile(target, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err = session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "generate_image", Arguments: map[string]any{"prompt": "hero", "path": target},
	})
	if err != nil || result.IsError {
		t.Fatalf("CallTool = %+v, %v", result, err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "keep me" {
		t.Fatalf("existing file was overwritten: %q, %v", data, err)
	}
	numbered := filepath.Join(filepath.Dir(target), "hero-2.png")
	if !strings.Contains(resultText(result), numbered) {
		t.Fatalf("result %q does not name %s", resultText(result), numbered)
	}
	if _, err := os.Stat(numbered); err != nil {
		t.Fatal(err)
	}
}

func TestGenerateImageResolvesRelativePathsAgainstTheWorkingDirectory(t *testing.T) {
	vendor := newFakeImageVendor(t)
	home := t.TempDir()
	writeHubConfig(t, home, imageConfig(vendor.URL, t.TempDir(), ""))
	cwd := t.TempDir()
	t.Chdir(cwd)
	if err := os.WriteFile(filepath.Join(cwd, "ref.png"), pngImage(t), 0o600); err != nil {
		t.Fatal(err)
	}

	result, err := connectHub(t, home).CallTool(context.Background(), &mcp.CallToolParams{
		Name: "generate_image", Arguments: map[string]any{"prompt": "edit", "reference_images": []string{"ref.png"}, "path": "out/edited.png"},
	})
	if err != nil || result.IsError {
		t.Fatalf("CallTool = %+v, %v", result, err)
	}
	if request := vendor.lastRequest(t); request.path != "/v1/images/edits" {
		t.Errorf("vendor request path = %s, want the edit endpoint for a reference image", request.path)
	}
	if _, err := os.Stat(filepath.Join(cwd, "out", "edited.png")); err != nil {
		t.Fatalf("relative path was not saved under the working directory: %v", err)
	}
}

func TestGenerateImageSizePrecedence(t *testing.T) {
	for _, test := range []struct {
		name      string
		arguments map[string]any
		wantSize  string
	}{
		{name: "omitted uses the configured default", arguments: map[string]any{}, wantSize: "2048x2048"},
		{name: "explicit pixels win over resolution", arguments: map[string]any{"size": "1536x1024", "resolution": "4K"}, wantSize: "1536x1024"},
		{name: "auto defers to the model", arguments: map[string]any{"resolution": "auto"}, wantSize: ""},
		{name: "resolution argument beats the default", arguments: map[string]any{"resolution": "1K"}, wantSize: "1024x1024"},
	} {
		t.Run(test.name, func(t *testing.T) {
			vendor := newFakeImageVendor(t)
			home := t.TempDir()
			writeHubConfig(t, home, strings.Replace(imageConfig(vendor.URL, t.TempDir(), ""), `"model":"gpt-image-2"`, `"model":"gpt-image-2","resolution":"2K"`, 1))
			arguments := map[string]any{"prompt": "x"}
			for key, value := range test.arguments {
				arguments[key] = value
			}
			result, err := connectHub(t, home).CallTool(context.Background(), &mcp.CallToolParams{Name: "generate_image", Arguments: arguments})
			if err != nil || result.IsError {
				t.Fatalf("CallTool = %+v, %v", result, err)
			}
			size, _ := vendor.lastRequest(t).body["size"].(string)
			if size != test.wantSize {
				t.Errorf("size sent = %q, want %q", size, test.wantSize)
			}
		})
	}
}

func TestGenerateImageArgumentNormalization(t *testing.T) {
	tests := []struct {
		name      string
		arguments map[string]any
		wantN     float64
	}{
		{name: "absent", arguments: map[string]any{"prompt": "x"}, wantN: 1},
		{name: "zero", arguments: map[string]any{"prompt": "x", "n": 0}, wantN: 1},
		{name: "negative", arguments: map[string]any{"prompt": "x", "n": -2}, wantN: 1},
		{name: "five", arguments: map[string]any{"prompt": "x", "n": 5}, wantN: 4},
		{name: "hundred", arguments: map[string]any{"prompt": "x", "n": 100}, wantN: 4},
		{name: "numeric string", arguments: map[string]any{"prompt": "x", "n": "8"}, wantN: 4},
		{name: "fraction", arguments: map[string]any{"prompt": "x", "n": 3.7}, wantN: 3},
		{name: "detail", arguments: map[string]any{"prompt": "x", "quality": "xhigh", "complexity": "high", "background": "transparent"}, wantN: 1},
	}
	vendor := newFakeImageVendor(t)
	home := t.TempDir()
	writeHubConfig(t, home, imageConfig(vendor.URL, t.TempDir(), ""))
	session := connectHub(t, home)
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "generate_image", Arguments: test.arguments})
			if err != nil || result.IsError {
				t.Fatalf("CallTool = %+v, %v", result, err)
			}
			body := vendor.lastRequest(t).body
			if body["n"] != test.wantN {
				t.Errorf("n = %v, want %v", body["n"], test.wantN)
			}
			for _, name := range []string{"quality", "complexity", "background"} {
				if want, ok := test.arguments[name]; ok && body[name] != want {
					t.Errorf("%s = %v, want %v", name, body[name], want)
				}
			}
		})
	}
}

func TestGenerateImageValidation(t *testing.T) {
	vendor := newFakeImageVendor(t)
	home := t.TempDir()
	writeHubConfig(t, home, imageConfig(vendor.URL, t.TempDir(), ""))
	session := connectHub(t, home)
	for name, arguments := range map[string]map[string]any{
		"empty prompt":       {"prompt": " "},
		"unknown resolution": {"prompt": "x", "resolution": "8K"},
	} {
		t.Run(name, func(t *testing.T) {
			result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "generate_image", Arguments: arguments})
			if err == nil && !result.IsError {
				t.Fatalf("invalid call succeeded: %+v", result)
			}
		})
	}
	if vendor.calls.Load() != 0 {
		t.Fatal("the vendor was called for invalid input")
	}
}

func TestUnconfiguredImageIsASetupError(t *testing.T) {
	home := t.TempDir()
	writeHubConfig(t, home, `{"version":1,"capabilities":{"image":true}}`)
	result, err := connectHub(t, home).CallTool(context.Background(), &mcp.CallToolParams{Name: "generate_image", Arguments: map[string]any{"prompt": "x"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := "image generation is not configured; set it up in BySpace's MCP Hub settings"; !result.IsError || resultText(result) != want {
		t.Fatalf("result = %q (error %v), want %q", resultText(result), result.IsError, want)
	}
}

func TestGenerateImageArgumentsCannotChooseTheVendor(t *testing.T) {
	vendor := newFakeImageVendor(t)
	other := newFakeImageVendor(t)
	home := t.TempDir()
	writeHubConfig(t, home, imageConfig(vendor.URL, t.TempDir(), ""))
	result, err := connectHub(t, home).CallTool(context.Background(), &mcp.CallToolParams{Name: "generate_image", Arguments: map[string]any{
		"prompt": "x", "vendor": "other", "model": "dall-e-2", "api_key": "agent-key", "apiKey": "agent-key",
		"base_url": other.URL, "baseUrl": other.URL, "headers": map[string]string{"Authorization": "Bearer agent-key"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		request := vendor.lastRequest(t)
		if request.body["model"] != "gpt-image-2" || request.authorization != "Bearer image-key" {
			t.Errorf("vendor request = %v with %q", request.body, request.authorization)
		}
	}
	if other.calls.Load() != 0 {
		t.Fatal("an argument redirected the call to another vendor")
	}
}

func TestImageSettingsApplyOnTheNextCall(t *testing.T) {
	vendor := newFakeImageVendor(t)
	home := t.TempDir()
	outputDir := t.TempDir()
	writeHubConfig(t, home, imageConfig(vendor.URL, outputDir, ""))
	session := connectHub(t, home)
	call := func() {
		t.Helper()
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "generate_image", Arguments: map[string]any{"prompt": "x"}})
		if err != nil || result.IsError {
			t.Fatalf("CallTool = %+v, %v", result, err)
		}
	}
	call()
	writeHubConfig(t, home, strings.Replace(imageConfig(vendor.URL, outputDir, ""), "gpt-image-2", "gpt-image-3", 1))
	call()
	if model := vendor.lastRequest(t).body["model"]; model != "gpt-image-3" {
		t.Fatalf("model after the config changed = %v, want gpt-image-3", model)
	}
}

func TestGenerationTaskRoundTripOverMCP(t *testing.T) {
	vendor := newFakeImageVendor(t)
	vendor.hold()
	outputDir := t.TempDir()
	home := t.TempDir()
	writeHubConfig(t, home, imageConfig(vendor.URL, outputDir, ""))
	session := connectHubWith(t, home, 20*time.Millisecond, time.Hour, nil)
	first, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "generate_image", Arguments: map[string]any{"prompt": "slow"},
	})
	if err != nil || first.IsError {
		t.Fatalf("first CallTool = %+v, %v", first, err)
	}
	id := pendingID(t, first)
	for _, want := range []string{"The image is still being made", "configured output directory " + outputDir, `call generation_result with id "` + id + `"`} {
		if !strings.Contains(resultText(first), want) {
			t.Errorf("pending text %q does not contain %q", resultText(first), want)
		}
	}

	second, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "generation_result", Arguments: map[string]any{"id": id}})
	if err != nil || second.IsError || pendingID(t, second) != id {
		t.Fatalf("generation_result while running = %+v, %v", second, err)
	}

	vendor.release()
	result := awaitGenerationResult(t, session, id)
	files := savedFiles(t, outputDir)
	if len(files) != 1 || !strings.Contains(resultText(result), files[0]) {
		t.Fatalf("generation_result %q, saved %v", resultText(result), files)
	}
	structured, _ := result.StructuredContent.(map[string]any)
	if structured["status"] != "completed" || structured["id"] != id {
		t.Errorf("structured result = %#v", result.StructuredContent)
	}

	unknown, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "generation_result", Arguments: map[string]any{"id": "nope"}})
	if err == nil && !unknown.IsError {
		t.Error("generation_result accepted an unknown id")
	}
	empty, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "generation_result", Arguments: map[string]any{"id": " "}})
	if err == nil && (!empty.IsError || resultText(empty) != "generation_result needs an id") {
		t.Errorf("generation_result with no id = %q", resultText(empty))
	}
}

func TestGenerationLimitsActiveTasks(t *testing.T) {
	vendor := newFakeImageVendor(t)
	vendor.hold()
	home := t.TempDir()
	writeHubConfig(t, home, imageConfig(vendor.URL, t.TempDir(), ""))
	session := connectHubWith(t, home, 10*time.Millisecond, time.Hour, nil)
	for index := range maxActiveGenerations {
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "generate_image", Arguments: map[string]any{"prompt": strconv.Itoa(index)}})
		if err != nil || result.IsError {
			t.Fatalf("generation %d = %+v, %v", index, result, err)
		}
		pendingID(t, result)
	}
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "generate_image", Arguments: map[string]any{"prompt": "one too many"}})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError || !strings.Contains(resultText(result), "too many generation tasks") {
		t.Fatalf("generation past the limit = %q", resultText(result))
	}
}

func TestGenerationProgressNotifications(t *testing.T) {
	vendor := newFakeImageVendor(t)
	vendor.hold()
	home := t.TempDir()
	writeHubConfig(t, home, imageConfig(vendor.URL, t.TempDir(), ""))
	progress := &progressRecorder{}
	session := connectHubWith(t, home, 80*time.Millisecond, 10*time.Millisecond, progress.options())
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "generate_image", Arguments: map[string]any{"prompt": "progress"},
		Meta: mcp.Meta{"progressToken": "progress-1"},
	})
	if err != nil || result.IsError {
		t.Fatalf("CallTool = %+v, %v", result, err)
	}
	id := pendingID(t, result)
	notes := progress.notes()
	if len(notes) < 2 {
		t.Fatalf("got %d progress notifications, want at least 2", len(notes))
	}
	last := -1.0
	for _, note := range notes {
		if note.ProgressToken != "progress-1" {
			t.Errorf("progress token = %#v", note.ProgressToken)
		}
		if note.Message != "still being made ("+id+")" {
			t.Errorf("message = %q", note.Message)
		}
		if note.Progress <= last {
			t.Errorf("progress did not increase: %v after %v", note.Progress, last)
		}
		last = note.Progress
	}
}

func TestGenerationProgressWithoutToken(t *testing.T) {
	vendor := newFakeImageVendor(t)
	vendor.hold()
	home := t.TempDir()
	writeHubConfig(t, home, imageConfig(vendor.URL, t.TempDir(), ""))
	progress := &progressRecorder{}
	session := connectHubWith(t, home, 60*time.Millisecond, 5*time.Millisecond, progress.options())
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "generate_image", Arguments: map[string]any{"prompt": "no token"}})
	if err != nil || result.IsError {
		t.Fatalf("CallTool = %+v, %v", result, err)
	}
	if got := len(progress.notes()); got != 0 {
		t.Fatalf("got %d progress notifications without a token", got)
	}
}

func TestGenerationResultProgressNotifications(t *testing.T) {
	vendor := newFakeImageVendor(t)
	vendor.hold()
	home := t.TempDir()
	writeHubConfig(t, home, imageConfig(vendor.URL, t.TempDir(), ""))
	progress := &progressRecorder{}
	session := connectHubWith(t, home, 60*time.Millisecond, 5*time.Millisecond, progress.options())
	first, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "generate_image", Arguments: map[string]any{"prompt": "result"}})
	if err != nil || first.IsError {
		t.Fatalf("first CallTool = %+v, %v", first, err)
	}
	id := pendingID(t, first)
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "generation_result", Arguments: map[string]any{"id": id},
		Meta: mcp.Meta{"progressToken": "result-token"},
	})
	if err != nil || result.IsError {
		t.Fatalf("generation_result = %+v, %v", result, err)
	}
	notes := progress.notes()
	if len(notes) < 2 {
		t.Fatalf("got %d progress notifications, want at least 2", len(notes))
	}
	for _, note := range notes {
		if note.ProgressToken != "result-token" || note.Message != "still being made ("+id+")" {
			t.Errorf("notification = %+v", note)
		}
	}
}

func TestCompletedImageText(t *testing.T) {
	text := completedGenerationText(GenerationResult{
		Kind: "image", Files: []string{"/tmp/a.png"}, Model: "gpt-image-1",
		Pixels: []string{"1024x1024"}, Tier: "2K", RevisedPrompt: "a red cat",
		NotSaved: []string{"disk full"}, Text: "I drew it.",
	})
	want := "Generated with gpt-image-1, saved to:\n- /tmp/a.png\n" +
		"The image is 1024x1024 pixels, under the 2K asked: the model drew at the largest size it gives.\n" +
		"Not saved: disk full\nThe model drew from this prompt: a red cat\nThe model said: I drew it.\n"
	if text != want {
		t.Errorf("image text = %q, want %q", text, want)
	}
}

func TestPixelsSaid(t *testing.T) {
	if got := PixelsSaid([]string{"1536x1024"}, "2K"); got != "The image is 1536x1024 pixels (2K asked).\n" {
		t.Errorf("one size = %q", got)
	}
	if got := PixelsSaid([]string{"1024x1024", ""}, "1K"); got != "The image is 1024x1024 pixels (1K asked).\n" {
		t.Errorf("one known size with an empty entry = %q", got)
	}
	if got := PixelsSaid([]string{"1024x1024", "1536x1024"}, "1K"); got != "The images are 1024x1024, 1536x1024 pixels (1K asked).\n" {
		t.Errorf("two sizes = %q", got)
	}
	if got := PixelsSaid(nil, "1K"); got != "" {
		t.Errorf("no sizes = %q", got)
	}
}

// imageConfig is a Hub config with Image on, routed to a fake OpenAI Images vendor.
// capabilities replaces the Image switch when it is set.
func imageConfig(vendorURL, outputDir, capabilities string) string {
	if capabilities == "" {
		capabilities = `"image":true`
	}
	return fmt.Sprintf(`{"version":1,"capabilities":{%s},"image":{"default":{"vendor":"fake","model":"gpt-image-2"},"outputDir":%q,"vendors":{"fake":{"api":"openai","baseUrl":%q,"apiKey":"image-key"}}}}`, capabilities, outputDir, vendorURL)
}

type imageVendorRequest struct {
	path          string
	authorization string
	body          map[string]any
}

// fakeImageVendor is an OpenAI Images API answering every request with one 4x2 PNG per n. hold
// makes it wait until release; a held request never released ends when the Hub cancels it, so
// nothing is written after the test.
type fakeImageVendor struct {
	*httptest.Server
	calls atomic.Int32

	mu       sync.Mutex
	requests []imageVendorRequest
	gate     chan struct{}
	once     sync.Once
}

func newFakeImageVendor(t *testing.T) *fakeImageVendor {
	t.Helper()
	vendor := &fakeImageVendor{}
	data := base64.StdEncoding.EncodeToString(pngImage(t))
	vendor.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		vendor.calls.Add(1)
		request := imageVendorRequest{path: r.URL.Path, authorization: r.Header.Get("Authorization"), body: map[string]any{}}
		raw, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			if err := json.Unmarshal(raw, &request.body); err != nil {
				t.Errorf("vendor request body: %v", err)
			}
		}
		vendor.mu.Lock()
		vendor.requests = append(vendor.requests, request)
		gate := vendor.gate
		vendor.mu.Unlock()
		if gate != nil {
			select {
			case <-gate:
			case <-r.Context().Done():
				return
			}
		}
		n := 1
		if count, ok := request.body["n"].(float64); ok {
			n = int(count)
		}
		entries := make([]string, n)
		for i := range entries {
			entries[i] = fmt.Sprintf(`{"b64_json":%q,"revised_prompt":%q}`, data, "revised "+fmt.Sprint(request.body["prompt"]))
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"data":[%s]}`, strings.Join(entries, ","))
	}))
	t.Cleanup(vendor.Close)
	return vendor
}

func (v *fakeImageVendor) hold() {
	v.mu.Lock()
	v.gate = make(chan struct{})
	v.mu.Unlock()
}

func (v *fakeImageVendor) release() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.gate != nil {
		v.once.Do(func() { close(v.gate) })
	}
}

func (v *fakeImageVendor) lastRequest(t *testing.T) imageVendorRequest {
	t.Helper()
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.requests) == 0 {
		t.Fatal("the vendor got no request")
	}
	return v.requests[len(v.requests)-1]
}

func pngImage(t *testing.T) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 4, 2))
	picture.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func savedFiles(t *testing.T, dir string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "*"))
	if err != nil {
		t.Fatal(err)
	}
	return matches
}

func pendingID(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	structured, ok := result.StructuredContent.(map[string]any)
	id, _ := structured["id"].(string)
	if !ok || structured["status"] != "pending" || id == "" {
		t.Fatalf("result is not pending: %#v (%q)", result.StructuredContent, resultText(result))
	}
	return id
}

// awaitGenerationResult calls generation_result until the task completes. The Hub's wait budget
// is shorter than a generation, so one call can come back pending; a client keeps calling.
func awaitGenerationResult(t *testing.T, session *mcp.ClientSession, id string) *mcp.CallToolResult {
	t.Helper()
	const timeout = 30 * time.Second
	deadline := time.Now().Add(timeout)
	for {
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "generation_result", Arguments: map[string]any{"id": id}})
		if err != nil || result.IsError {
			t.Fatalf("generation_result = %+v, %v", result, err)
		}
		if generationStatus(result) == "completed" {
			return result
		}
		if time.Now().After(deadline) {
			t.Fatalf("generation %s is %q after %s: %q", id, generationStatus(result), timeout, resultText(result))
		}
	}
}

// generationStatus reads the status a generation tool result reports.
func generationStatus(result *mcp.CallToolResult) string {
	structured, _ := result.StructuredContent.(map[string]any)
	status, _ := structured["status"].(string)
	return status
}

type progressRecorder struct {
	mu    sync.Mutex
	saved []mcp.ProgressNotificationParams
}

func (p *progressRecorder) options() *mcp.ClientOptions {
	return &mcp.ClientOptions{ProgressNotificationHandler: func(_ context.Context, req *mcp.ProgressNotificationClientRequest) {
		p.mu.Lock()
		p.saved = append(p.saved, *req.Params)
		p.mu.Unlock()
	}}
}

func (p *progressRecorder) notes() []mcp.ProgressNotificationParams {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]mcp.ProgressNotificationParams(nil), p.saved...)
}

func assertEnum(t *testing.T, property any, want []any) {
	t.Helper()
	got, ok := property.(map[string]any)["enum"].([]any)
	if !ok || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("enum = %v, want %v", property, want)
	}
}

// connectHubWith connects like connectHub, with the generation wait and progress interval
// shortened for the test.
func connectHubWith(t *testing.T, home string, wait, progressEvery time.Duration, clientOptions *mcp.ClientOptions) *mcp.ClientSession {
	t.Helper()
	server, err := New(home, "test")
	if err != nil {
		t.Fatal(err)
	}
	server.generationWait, server.generationProgress = wait, progressEvery
	return serveHub(t, server, clientOptions)
}

// serveHub serves an already configured Hub over in-memory transports until the test ends.
func serveHub(t *testing.T, server *Server, clientOptions *mcp.ClientOptions) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	serveDone := make(chan error, 1)
	go func() { serveDone <- server.Serve(ctx, serverTransport) }()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "mcp-hub-test", Version: "0"}, clientOptions).Connect(ctx, clientTransport, nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = session.Close()
		cancel()
		select {
		case <-serveDone:
		case <-time.After(time.Second):
			t.Error("MCP Hub did not stop")
		}
	})
	return session
}
