package mcphub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Adapted from Satchel's internal/mcpserver/server_test.go (generate_video), internal/cli/
// video_integration_test.go and internal/cli/video_retry_test.go.

var testMP4 = []byte("\x00\x00\x00\x18ftypmp42byspace-video")

func TestGenerateVideoIsListedWithImageAndIsMagpieCompatible(t *testing.T) {
	home := t.TempDir()
	writeHubConfig(t, home, `{"version":1,"capabilities":{"image":true,"webSearch":false}}`)
	session := connectHub(t, home)
	list, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	tools := map[string]*mcp.Tool{}
	for _, tool := range list.Tools {
		tools[tool.Name] = tool
	}
	tool := tools["generate_video"]
	if tool == nil {
		t.Fatalf("generate_video is not listed: %v", toolNames(list.Tools))
	}
	if tool.Title != "Generate video" {
		t.Errorf("generate_video title = %q", tool.Title)
	}
	if a := tool.Annotations; a == nil || a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint || a.OpenWorldHint == nil || !*a.OpenWorldHint {
		t.Errorf("generate_video annotations = %+v", tool.Annotations)
	}
	properties := schemaProperties(t, tool, "prompt")
	seconds := properties["seconds"].(map[string]any)
	if _, found := seconds["minimum"]; found {
		t.Errorf("generate_video seconds has a minimum: %+v", seconds)
	}
	if _, found := seconds["maximum"]; found {
		t.Errorf("generate_video seconds has a maximum: %+v", seconds)
	}
	for name, want := range map[string]string{
		"prompt":           "What happens in the video: the subject, its motion, the camera.",
		"seconds":          "Length in whole seconds (1-15). Default: the model's (about 8).",
		"size":             "An aspect ratio (16:9, 9:16, 1:1, 4:3, 3:4, 3:2, 2:3) or WIDTHxHEIGHT (1280x720; its shorter side picks 480p, 720p or 1080p). Default: the model's.",
		"image":            "An image to animate, the video's first frame: a local path or public HTTP(S) URL.",
		"reference_images": "Images the video's subjects are drawn from: local paths or public HTTP(S) URLs.",
		"path":             "Where to save the MP4: a file or folder, relative to the MCP process's working directory or absolute; never overwritten.",
	} {
		property, _ := properties[name].(map[string]any)
		if got := property["description"]; got != want {
			t.Errorf("generate_video %s description = %q", name, got)
		}
	}
	if result := tools["generation_result"]; result == nil || !strings.Contains(result.Description, "image or video that generate_image or generate_video said") {
		t.Errorf("generation_result does not name videos: %+v", result)
	}
	if instructions := session.InitializeResult().Instructions; !strings.Contains(instructions, "generate_video") {
		t.Errorf("instructions do not explain generate_video: %q", instructions)
	}
}

func TestUnconfiguredVideoIsASetupError(t *testing.T) {
	image := newFakeImageVendor(t)
	home := t.TempDir()
	writeHubConfig(t, home, imageConfig(image.URL, t.TempDir(), ""))
	result, err := connectHub(t, home).CallTool(context.Background(), &mcp.CallToolParams{Name: "generate_video", Arguments: map[string]any{"prompt": "a cat"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := "video is not configured; set it up in BySpace's MCP Hub settings"; !result.IsError || resultText(result) != want {
		t.Fatalf("generate_video without video = %q, want %q", resultText(result), want)
	}
	if image.calls.Load() != 0 {
		t.Fatal("generate_video fell back to the image vendor")
	}
}

func TestGenerateVideoEndToEndOverMCP(t *testing.T) {
	vendor := newFakeVideoVendor(t)
	outputDir := t.TempDir()
	home := t.TempDir()
	writeHubConfig(t, home, videoConfig(vendor.URL, outputDir))
	result, err := connectHub(t, home).CallTool(context.Background(), &mcp.CallToolParams{Name: "generate_video", Arguments: map[string]any{
		"prompt": "a satchel in motion", "seconds": 1, "size": "16:9",
	}})
	if err != nil || result.IsError {
		t.Fatalf("generate_video = %q, %v", resultText(result), err)
	}
	body := vendor.created(t)
	if body["model"] != "video-test" || body["prompt"] != "a satchel in motion" || body["seconds"] != "1" || body["size"] != "16:9" {
		t.Errorf("video create payload = %#v", body)
	}
	if got := vendor.authorization(); got != "Bearer video-key" {
		t.Errorf("authorization = %q", got)
	}
	files := savedFiles(t, outputDir)
	if len(files) != 1 || filepath.Ext(files[0]) != ".mp4" {
		t.Fatalf("saved %v", files)
	}
	if data, err := os.ReadFile(files[0]); err != nil || !bytes.Equal(data, testMP4) {
		t.Fatalf("video bytes = %x, %v", data, err)
	}
	if want := "Generated a 1-second video with video-test, saved to:\n- " + files[0] + "\n"; resultText(result) != want {
		t.Errorf("result text = %q, want %q", resultText(result), want)
	}
	structured, _ := result.StructuredContent.(map[string]any)
	if structured["status"] != "completed" || fmt.Sprint(structured["files"]) != fmt.Sprint([]any{files[0]}) {
		t.Errorf("structured result = %#v", result.StructuredContent)
	}
}

func TestGenerateVideoSecondsArgument(t *testing.T) {
	tests := []struct {
		name      string
		seconds   any
		want      any
		wantError string
	}{
		{name: "absent"},
		{name: "integer", seconds: 6, want: "6"},
		{name: "whole float", seconds: 6.0, want: "6"},
		{name: "numeric string", seconds: "6", want: "6"},
		{name: "zero", seconds: 0, wantError: "seconds is a whole number from 1 to 15, not 0"},
		{name: "too long", seconds: 20, wantError: "seconds is a whole number from 1 to 15, not 20"},
		{name: "fraction", seconds: 6.5, wantError: "seconds is a whole number from 1 to 15, not 6.5"},
		{name: "fraction string", seconds: "6.5", wantError: "seconds is a whole number from 1 to 15, not \"6.5\""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			vendor := newFakeVideoVendor(t)
			home := t.TempDir()
			writeHubConfig(t, home, videoConfig(vendor.URL, t.TempDir()))
			arguments := map[string]any{"prompt": "x"}
			if test.seconds != nil {
				arguments["seconds"] = test.seconds
			}
			result, err := connectHub(t, home).CallTool(context.Background(), &mcp.CallToolParams{Name: "generate_video", Arguments: arguments})
			if err != nil {
				t.Fatal(err)
			}
			if test.wantError != "" {
				if !result.IsError || resultText(result) != test.wantError {
					t.Fatalf("error = %q, want %q", resultText(result), test.wantError)
				}
				if vendor.creates() != 0 {
					t.Fatal("invalid seconds reached the vendor")
				}
				return
			}
			if result.IsError {
				t.Fatalf("valid seconds failed: %s", resultText(result))
			}
			if got := vendor.created(t)["seconds"]; got != test.want {
				t.Errorf("seconds sent = %#v, want %#v", got, test.want)
			}
		})
	}
}

func TestGenerateVideoNeverOverwritesAndUsesNextNumber(t *testing.T) {
	vendor := newFakeVideoVendor(t)
	root := t.TempDir()
	home := t.TempDir()
	writeHubConfig(t, home, videoConfig(vendor.URL, root))
	requested := filepath.Join(root, "hero.mp4")
	if err := os.WriteFile(requested, []byte("competitor"), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := connectHub(t, home).CallTool(context.Background(), &mcp.CallToolParams{Name: "generate_video", Arguments: map[string]any{
		"prompt": "test", "seconds": 1, "path": requested,
	}})
	if err != nil || result.IsError {
		t.Fatalf("generate_video = %q, %v", resultText(result), err)
	}
	next := filepath.Join(root, "hero-2.mp4")
	if !strings.Contains(resultText(result), "- "+next+"\n") {
		t.Fatalf("result text = %q, want %s", resultText(result), next)
	}
	if original, err := os.ReadFile(requested); err != nil || string(original) != "competitor" {
		t.Fatalf("competing file was overwritten: %q, %v", original, err)
	}
	if generated, err := os.ReadFile(next); err != nil || !bytes.Equal(generated, testMP4) {
		t.Fatalf("generated video = %x, %v", generated, err)
	}
}

func TestGenerateVideoSendsLocalImagesToTheVendor(t *testing.T) {
	vendor := newFakeVideoVendor(t)
	home := t.TempDir()
	writeHubConfig(t, home, videoConfig(vendor.URL, t.TempDir()))
	first := filepath.Join(t.TempDir(), "first.png")
	if err := os.WriteFile(first, pngImage(t), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Dir(first))
	result, err := connectHub(t, home).CallTool(context.Background(), &mcp.CallToolParams{Name: "generate_video", Arguments: map[string]any{
		"prompt": "animate", "image": first, "reference_images": []string{"first.png"},
	}})
	if err != nil || result.IsError {
		t.Fatalf("generate_video = %q, %v", resultText(result), err)
	}
	body := vendor.created(t)
	if frame, _ := body["input_reference"].(string); !strings.HasPrefix(frame, "data:image/png;base64,") {
		t.Errorf("the first frame was not sent: %.60q", frame)
	}
	if references, _ := body["reference_images"].([]any); len(references) != 1 || !strings.HasPrefix(fmt.Sprint(references[0]), "data:image/png;base64,") {
		t.Errorf("the relative reference image was not sent: %.80v", references)
	}
}

func TestSlowVideoIsPendingWithoutAnEmptyFileAndFinishesThroughGenerationResult(t *testing.T) {
	vendor := newFakeVideoVendor(t)
	vendor.hold()
	outputDir := t.TempDir()
	home := t.TempDir()
	writeHubConfig(t, home, videoConfig(vendor.URL, outputDir))
	session := connectHubWith(t, home, 30*time.Millisecond, time.Hour, nil)
	first, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "generate_video", Arguments: map[string]any{"prompt": "slow"}})
	if err != nil || first.IsError {
		t.Fatalf("generate_video = %q, %v", resultText(first), err)
	}
	id := pendingID(t, first)
	for _, want := range []string{"The video is still being made", "configured output directory " + outputDir, `call generation_result with id "` + id + `"`} {
		if !strings.Contains(resultText(first), want) {
			t.Errorf("pending text %q does not contain %q", resultText(first), want)
		}
	}
	if files := savedFiles(t, outputDir); len(files) != 0 {
		t.Fatalf("files exist while the video renders: %v", files)
	}

	vendor.release()
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "generation_result", Arguments: map[string]any{"id": id}})
	if err != nil || result.IsError {
		t.Fatalf("generation_result = %q, %v", resultText(result), err)
	}
	files := savedFiles(t, outputDir)
	if len(files) != 1 || !strings.Contains(resultText(result), files[0]) {
		t.Fatalf("generation_result %q, saved %v", resultText(result), files)
	}
	if data, err := os.ReadFile(files[0]); err != nil || !bytes.Equal(data, testMP4) {
		t.Fatalf("video bytes = %x, %v", data, err)
	}
}

func TestVideoWaitTimeoutNamesTheTaskAndResumes(t *testing.T) {
	vendor := newFakeVideoVendor(t)
	vendor.setStatus("in_progress")
	outputDir := t.TempDir()
	home := t.TempDir()
	writeHubConfig(t, home, videoConfig(vendor.URL, outputDir))
	server, err := New(home, "test")
	if err != nil {
		t.Fatal(err)
	}
	server.generationWait, server.generationProgress, server.videoWait = 2*time.Second, time.Hour, 300*time.Millisecond
	session := serveHub(t, server, nil)
	first, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "generate_video", Arguments: map[string]any{"prompt": "long render"}})
	if err != nil || first.IsError {
		t.Fatalf("generate_video = %q, %v", resultText(first), err)
	}
	id := pendingID(t, first)
	timedOut, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "generation_result", Arguments: map[string]any{"id": id}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"vendor task vid-1", "wasn't ready", `call generation_result with id "` + id + `" again`} {
		if !timedOut.IsError || !strings.Contains(resultText(timedOut), want) {
			t.Fatalf("timed-out wait = %q, want an error containing %q", resultText(timedOut), want)
		}
	}
	if vendor.cancels() != 0 {
		t.Fatal("a wait timeout cancelled the vendor task")
	}

	vendor.setStatus("completed")
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "generation_result", Arguments: map[string]any{"id": id}})
	if err != nil || result.IsError {
		t.Fatalf("resumed generation_result = %q, %v", resultText(result), err)
	}
	if files := savedFiles(t, outputDir); len(files) != 1 || !strings.Contains(resultText(result), files[0]) {
		t.Fatalf("resumed result %q, saved %v", resultText(result), files)
	}
}

func TestCancelledVideoCallCancelsTheVendorTask(t *testing.T) {
	vendor := newFakeVideoVendor(t)
	vendor.setStatus("in_progress")
	outputDir := t.TempDir()
	home := t.TempDir()
	writeHubConfig(t, home, videoConfig(vendor.URL, outputDir))
	session := connectHubWith(t, home, time.Minute, time.Hour, nil)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for vendor.statuses() == 0 {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	if _, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "generate_video", Arguments: map[string]any{"prompt": "never mind"}}); err == nil {
		t.Fatal("the cancelled call succeeded")
	}
	deadline := time.Now().Add(5 * time.Second)
	for vendor.cancels() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the vendor task was not cancelled")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if files := savedFiles(t, outputDir); len(files) != 0 {
		t.Fatalf("a cancelled video left files: %v", files)
	}
}

func TestVideoSharesTheImageActiveTaskLimit(t *testing.T) {
	image := newFakeImageVendor(t)
	image.hold()
	video := newFakeVideoVendor(t)
	video.hold()
	home := t.TempDir()
	writeHubConfig(t, home, imageAndVideoConfig(image.URL, video.URL, t.TempDir()))
	session := connectHubWith(t, home, 10*time.Millisecond, time.Hour, nil)
	for index := range maxActiveGenerations - 1 {
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "generate_image", Arguments: map[string]any{"prompt": strconv.Itoa(index)}})
		if err != nil || result.IsError {
			t.Fatalf("image %d = %q, %v", index, resultText(result), err)
		}
		pendingID(t, result)
	}
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "generate_video", Arguments: map[string]any{"prompt": "last slot"}})
	if err != nil || result.IsError {
		t.Fatalf("video in the last slot = %q, %v", resultText(result), err)
	}
	pendingID(t, result)
	result, err = session.CallTool(context.Background(), &mcp.CallToolParams{Name: "generate_video", Arguments: map[string]any{"prompt": "one too many"}})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError || !strings.Contains(resultText(result), "too many generation tasks") {
		t.Fatalf("video past the limit = %q", resultText(result))
	}
}

func TestVideoProgressNotifications(t *testing.T) {
	vendor := newFakeVideoVendor(t)
	vendor.hold()
	home := t.TempDir()
	writeHubConfig(t, home, videoConfig(vendor.URL, t.TempDir()))
	progress := &progressRecorder{}
	session := connectHubWith(t, home, 80*time.Millisecond, 10*time.Millisecond, progress.options())
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "generate_video", Arguments: map[string]any{"prompt": "progress"},
		Meta: mcp.Meta{"progressToken": "video-token"},
	})
	if err != nil || result.IsError {
		t.Fatalf("CallTool = %q, %v", resultText(result), err)
	}
	id := pendingID(t, result)
	notes := progress.notes()
	if len(notes) < 2 {
		t.Fatalf("got %d progress notifications, want at least 2", len(notes))
	}
	for _, note := range notes {
		if note.ProgressToken != "video-token" || note.Message != "still being made ("+id+")" {
			t.Errorf("notification = %+v", note)
		}
	}
}

func TestCompletedVideoText(t *testing.T) {
	video := completedGenerationText(GenerationResult{Kind: "video", Files: []string{"/tmp/a.mp4"}, Model: "seedance", Seconds: 6})
	if want := "Generated a 6-second video with seedance, saved to:\n- /tmp/a.mp4\n"; video != want {
		t.Errorf("video text = %q, want %q", video, want)
	}
	noSeconds := completedGenerationText(GenerationResult{Kind: "video", Files: []string{"/tmp/b.mp4"}, Model: "seedance"})
	if want := "Generated a video with seedance, saved to:\n- /tmp/b.mp4\n"; noSeconds != want {
		t.Errorf("video without seconds = %q, want %q", noSeconds, want)
	}
	if got := completedGenerationText(GenerationResult{Kind: "video"}); got != "Generation completed without a saved file." {
		t.Errorf("video without files = %q", got)
	}
}

func videoConfig(vendorURL, outputDir string) string {
	return fmt.Sprintf(`{"version":1,"capabilities":{"image":true},"video":{"api":"openai-videos","baseUrl":%q,"apiKey":"video-key","model":"video-test","outputDir":%q}}`, vendorURL+"/v1", outputDir)
}

func imageAndVideoConfig(imageURL, videoURL, outputDir string) string {
	return fmt.Sprintf(`{"version":1,"capabilities":{"image":true},"image":{"default":{"vendor":"fake","model":"gpt-image-2"},"outputDir":%q,"vendors":{"fake":{"api":"openai","baseUrl":%q,"apiKey":"image-key"}}},"video":{"api":"openai-videos","baseUrl":%q,"apiKey":"video-key","model":"video-test","outputDir":%q}}`, outputDir, imageURL, videoURL+"/v1", outputDir)
}

// fakeVideoVendor is an OpenAI Videos API with one task, vid-1. hold makes status requests wait
// until release; a held request never released ends when the Hub cancels it.
type fakeVideoVendor struct {
	*httptest.Server

	mu         sync.Mutex
	bodies     []map[string]any
	auth       string
	status     string
	statusHits int
	cancelHits int
	gate       chan struct{}
	once       sync.Once
}

func newFakeVideoVendor(t *testing.T) *fakeVideoVendor {
	t.Helper()
	vendor := &fakeVideoVendor{status: "completed"}
	vendor.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/videos":
			body := map[string]any{}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("video create body: %v", err)
			}
			vendor.mu.Lock()
			vendor.bodies = append(vendor.bodies, body)
			vendor.auth = r.Header.Get("Authorization")
			vendor.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"vid-1"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/videos/vid-1":
			vendor.mu.Lock()
			vendor.statusHits++
			gate, status := vendor.gate, vendor.status
			vendor.mu.Unlock()
			if gate != nil {
				select {
				case <-gate:
				case <-r.Context().Done():
					return
				}
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"id":"vid-1","status":%q}`, status)
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/videos/vid-1":
			vendor.mu.Lock()
			vendor.cancelHits++
			vendor.mu.Unlock()
			fmt.Fprint(w, `{}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/videos/vid-1/content":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(testMP4)
		default:
			t.Errorf("unexpected video request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(vendor.Close)
	return vendor
}

func (v *fakeVideoVendor) hold() {
	v.mu.Lock()
	v.gate = make(chan struct{})
	v.mu.Unlock()
}

func (v *fakeVideoVendor) release() {
	v.mu.Lock()
	gate := v.gate
	v.gate = nil
	v.mu.Unlock()
	if gate != nil {
		v.once.Do(func() { close(gate) })
	}
}

func (v *fakeVideoVendor) setStatus(status string) {
	v.mu.Lock()
	v.status = status
	v.mu.Unlock()
}

func (v *fakeVideoVendor) created(t *testing.T) map[string]any {
	t.Helper()
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.bodies) != 1 {
		t.Fatalf("vendor saw %d create requests, want 1", len(v.bodies))
	}
	return v.bodies[0]
}

func (v *fakeVideoVendor) creates() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.bodies)
}

func (v *fakeVideoVendor) authorization() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.auth
}

func (v *fakeVideoVendor) statuses() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.statusHits
}

func (v *fakeVideoVendor) cancels() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.cancelHits
}
