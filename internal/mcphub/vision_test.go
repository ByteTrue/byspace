package mcphub

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestVisionSwitchShapesTheToolList(t *testing.T) {
	for _, test := range []struct {
		name   string
		config string
		want   string
	}{
		{name: "vision on", config: `{"version":1,"capabilities":{"vision":true,"webSearch":false}}`, want: "analyze_image"},
		{name: "vision off", config: `{"version":1,"capabilities":{"vision":false,"webSearch":true}}`, want: "web_fetch,web_search"},
	} {
		t.Run(test.name, func(t *testing.T) {
			home := t.TempDir()
			writeHubConfig(t, home, test.config)
			list, err := connectHub(t, home).ListTools(context.Background(), &mcp.ListToolsParams{})
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(toolNames(list.Tools), ","); got != test.want {
				t.Fatalf("tools = %s, want %s", got, test.want)
			}
		})
	}
}

func TestAnalyzeImageIsMagpieCompatible(t *testing.T) {
	home := t.TempDir()
	writeHubConfig(t, home, `{"version":1,"capabilities":{"vision":true}}`)
	session := connectHub(t, home)
	list, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	var analyze *mcp.Tool
	for _, tool := range list.Tools {
		if tool.Name == "analyze_image" {
			analyze = tool
		}
	}
	if analyze == nil {
		t.Fatal("analyze_image is not listed with Vision on")
	}
	if analyze.Title != "Analyze image" {
		t.Errorf("title = %q", analyze.Title)
	}
	for _, word := range []string{"screenshots", "error dialogs", "charts", "diagrams", "photos"} {
		if !strings.Contains(analyze.Description, word) {
			t.Errorf("description %q lacks %q", analyze.Description, word)
		}
	}
	if analyze.Annotations == nil || !analyze.Annotations.ReadOnlyHint || analyze.Annotations.OpenWorldHint == nil || *analyze.Annotations.OpenWorldHint {
		t.Errorf("annotations = %+v", analyze.Annotations)
	}
	properties := schemaProperties(t, analyze, "image")
	for name, want := range map[string]string{
		"image":  "The image: a path to an image file on this computer (PNG, JPEG, GIF or WebP), absolute or relative to the MCP process's working directory, an http(s) URL, or a data URL (data:image/png;base64,...).",
		"prompt": "What to find out about the image. Without it the image is described in full: its text transcribed, its layout, charts and diagrams.",
	} {
		if got := properties[name].(map[string]any)["description"]; got != want {
			t.Errorf("analyze_image %s description = %q, want %q", name, got, want)
		}
	}
	instructions := session.InitializeResult().Instructions
	if !strings.Contains(instructions, "\nanalyze_image looks at an image with the vision model chosen in BySpace's MCP Hub settings") {
		t.Errorf("instructions = %q, want an analyze_image line", instructions)
	}
}

var visionTestPNG = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x01}

// visionRequest is what a fake vision vendor received.
type visionRequest struct {
	path   string
	header http.Header
	body   string
}

// fakeVisionVendor answers every request in the protocol's response shape with answer.
func fakeVisionVendor(t *testing.T, api, answer string) (*httptest.Server, <-chan visionRequest) {
	t.Helper()
	responses := map[string]string{
		"openai-completions":   `{"choices":[{"message":{"content":%q}}]}`,
		"openai-responses":     `{"output_text":%q}`,
		"anthropic-messages":   `{"content":[{"type":"text","text":%q}]}`,
		"google-generative-ai": `{"candidates":[{"content":{"parts":[{"text":%q}]}}]}`,
	}
	requests := make(chan visionRequest, 8)
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests <- visionRequest{path: r.URL.Path, header: r.Header.Clone(), body: string(body)}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, responses[api], answer)
	}))
	t.Cleanup(vendor.Close)
	return vendor, requests
}

func visionConfig(api, baseURL, apiKey, model string) string {
	return fmt.Sprintf(`{"version":1,"capabilities":{"vision":true,"webSearch":false},"vision":{"api":%q,"baseUrl":%q,"apiKey":%q,"model":%q}}`, api, baseURL, apiKey, model)
}

func callAnalyzeImage(t *testing.T, session *mcp.ClientSession, arguments map[string]any) *mcp.CallToolResult {
	t.Helper()
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "analyze_image", Arguments: arguments})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func writeVisionImage(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, visionTestPNG, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAnalyzeImageAsksEachProtocol(t *testing.T) {
	for _, test := range []struct {
		api       string
		path      string
		authName  string
		authValue string
	}{
		{api: "openai-completions", path: "/v1/chat/completions", authName: "Authorization", authValue: "Bearer vision-key"},
		{api: "openai-responses", path: "/v1/responses", authName: "Authorization", authValue: "Bearer vision-key"},
		{api: "anthropic-messages", path: "/v1/messages", authName: "x-api-key", authValue: "vision-key"},
		{api: "google-generative-ai", path: "/v1beta/models/vision-model:generateContent", authName: "x-goog-api-key", authValue: "vision-key"},
	} {
		t.Run(test.api, func(t *testing.T) {
			vendor, requests := fakeVisionVendor(t, test.api, "A dialog saying: disk full")
			home := t.TempDir()
			writeHubConfig(t, home, visionConfig(test.api, vendor.URL, "vision-key", "vision-model"))
			image := filepath.Join(t.TempDir(), "shot.png")
			writeVisionImage(t, image)

			result := callAnalyzeImage(t, connectHub(t, home), map[string]any{"image": image, "prompt": "What does the dialog say?"})
			if result.IsError || resultText(result) != "A dialog saying: disk full" {
				t.Fatalf("analyze_image = %q (error %v)", resultText(result), result.IsError)
			}
			if structured, _ := json.Marshal(result.StructuredContent); string(structured) != `{"text":"A dialog saying: disk full"}` {
				t.Errorf("structured content = %s", structured)
			}
			got := <-requests
			if got.path != test.path {
				t.Errorf("path = %q, want %q", got.path, test.path)
			}
			if value := got.header.Get(test.authName); value != test.authValue {
				t.Errorf("%s = %q, want %q", test.authName, value, test.authValue)
			}
			for _, want := range []string{"What does the dialog say?", base64.StdEncoding.EncodeToString(visionTestPNG)} {
				if !strings.Contains(got.body, want) {
					t.Errorf("request body lacks %q: %s", want, got.body)
				}
			}
		})
	}
}

func TestAnalyzeImageResolvesImageReferences(t *testing.T) {
	work := t.TempDir()
	t.Chdir(work)
	t.Setenv("HOME", work)
	t.Setenv("USERPROFILE", work)
	writeVisionImage(t, filepath.Join(work, "shot.png"))
	encoded := base64.StdEncoding.EncodeToString(visionTestPNG)
	dataURL := "data:image/png;base64," + encoded
	for _, test := range []struct {
		name  string
		image string
	}{
		{name: "relative to the serve process's directory", image: "shot.png"},
		{name: "home", image: "~/shot.png"},
		{name: "file URL", image: "file:///" + strings.TrimPrefix(filepath.ToSlash(filepath.Join(work, "shot.png")), "/")},
		{name: "data URL", image: dataURL},
	} {
		t.Run(test.name, func(t *testing.T) {
			vendor, requests := fakeVisionVendor(t, "openai-completions", "a red square")
			home := t.TempDir()
			writeHubConfig(t, home, visionConfig("openai-completions", vendor.URL, "", "vision-model"))
			result := callAnalyzeImage(t, connectHub(t, home), map[string]any{"image": test.image})
			if result.IsError || resultText(result) != "a red square" {
				t.Fatalf("analyze_image = %q (error %v)", resultText(result), result.IsError)
			}
			if got := <-requests; !strings.Contains(got.body, dataURL) {
				t.Errorf("request body lacks the image %q: %s", dataURL, got.body)
			}
		})
	}
}

func TestAnalyzeImageKeepsTheNetworkGuardOnRemoteImages(t *testing.T) {
	var imageRequests atomic.Int32
	images := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		imageRequests.Add(1)
		_, _ = w.Write(visionTestPNG)
	}))
	t.Cleanup(images.Close)
	vendor, requests := fakeVisionVendor(t, "openai-completions", "never")
	home := t.TempDir()
	writeHubConfig(t, home, visionConfig("openai-completions", vendor.URL, "", "vision-model"))

	result := callAnalyzeImage(t, connectHub(t, home), map[string]any{"image": images.URL + "/shot.png"})
	if !result.IsError || !strings.Contains(resultText(result), "refusing a private, loopback, link-local, or otherwise non-public image address") {
		t.Fatalf("analyze_image = %q, want the loopback image refused", resultText(result))
	}
	if imageRequests.Load() != 0 || len(requests) != 0 {
		t.Fatalf("image server got %d requests, vendor got %d", imageRequests.Load(), len(requests))
	}
}

func TestAnalyzeImageNeedsVisionSetUp(t *testing.T) {
	home := t.TempDir()
	writeHubConfig(t, home, `{"version":1,"capabilities":{"vision":true}}`)
	image := filepath.Join(t.TempDir(), "shot.png")
	writeVisionImage(t, image)
	result := callAnalyzeImage(t, connectHub(t, home), map[string]any{"image": image})
	if !result.IsError || resultText(result) != "vision is not configured; set it up in BySpace's MCP Hub settings" {
		t.Fatalf("analyze_image = %q (error %v)", resultText(result), result.IsError)
	}
}

func TestAnalyzeImageRejectsAnEmptyImage(t *testing.T) {
	home := t.TempDir()
	writeHubConfig(t, home, `{"version":1,"capabilities":{"vision":true}}`)
	result := callAnalyzeImage(t, connectHub(t, home), map[string]any{"image": "  "})
	if !result.IsError || resultText(result) != "analyze_image needs an image: a file path, an http(s) URL or a data URL" {
		t.Fatalf("analyze_image = %q (error %v)", resultText(result), result.IsError)
	}
}

func TestAnalyzeImageRereadsVisionSettingsOnEveryCall(t *testing.T) {
	first, firstRequests := fakeVisionVendor(t, "openai-completions", "from the first vendor")
	second, secondRequests := fakeVisionVendor(t, "anthropic-messages", "from the second vendor")
	home := t.TempDir()
	writeHubConfig(t, home, visionConfig("openai-completions", first.URL, "first-key", "first-model"))
	image := filepath.Join(t.TempDir(), "shot.png")
	writeVisionImage(t, image)
	session := connectHub(t, home)

	if result := callAnalyzeImage(t, session, map[string]any{"image": image}); resultText(result) != "from the first vendor" {
		t.Fatalf("first call = %q", resultText(result))
	}
	if got := <-firstRequests; got.header.Get("Authorization") != "Bearer first-key" || !strings.Contains(got.body, `"model":"first-model"`) {
		t.Fatalf("first request = %+v", got)
	}

	writeHubConfig(t, home, visionConfig("anthropic-messages", second.URL, "second-key", "second-model"))
	if result := callAnalyzeImage(t, session, map[string]any{"image": image}); resultText(result) != "from the second vendor" {
		t.Fatalf("second call = %q", resultText(result))
	}
	if got := <-secondRequests; got.header.Get("x-api-key") != "second-key" || !strings.Contains(got.body, `"model":"second-model"`) {
		t.Fatalf("second request = %+v", got)
	}
}
