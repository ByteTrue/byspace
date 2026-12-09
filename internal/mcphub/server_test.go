package mcphub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestDefaultHubListsWebSearchTools(t *testing.T) {
	session := connectHub(t, t.TempDir())
	list, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	if got := toolNames(list.Tools); strings.Join(got, ",") != "web_fetch,web_search" {
		t.Fatalf("tools = %v, want web_fetch and web_search", got)
	}
}

func TestCapabilitySwitchesShapeTheToolList(t *testing.T) {
	home := t.TempDir()
	writeHubConfig(t, home, `{"version":1,"capabilities":{"webSearch":false}}`)
	session := connectHub(t, home)
	list, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Tools) != 0 {
		t.Fatalf("tools = %v, want none with Web search off", toolNames(list.Tools))
	}
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "web_search", Arguments: map[string]any{"query": "x"}})
	if err == nil && !result.IsError {
		t.Fatal("web_search ran with Web search off")
	}
}

func TestDescriptionNamesExactlyTheEnabledCapabilities(t *testing.T) {
	for _, test := range []struct {
		name    string
		config  string
		want    []string
		notWant []string
	}{
		{
			name:    "defaults",
			want:    []string{"Web search", "news", "current events", "training cutoff"},
			notWant: []string{"Vision", "Image"},
		},
		{
			name:    "web search off",
			config:  `{"version":1,"capabilities":{"webSearch":false}}`,
			want:    []string{"No capabilities are enabled"},
			notWant: []string{"Web search", "news", "Vision", "Image"},
		},
		{
			name:    "all on",
			config:  `{"version":1,"capabilities":{"vision":true,"image":true,"webSearch":true}}`,
			want:    []string{"Vision", "screenshots", "Image", "generate images", "Web search", "news", "current events"},
			notWant: []string{"No capabilities", "video"},
		},
		{
			name:    "image with a video vendor",
			config:  `{"version":1,"capabilities":{"image":true,"webSearch":false},"video":{"api":"ark","model":"seedance"}}`,
			want:    []string{"Image: generate images and videos."},
			notWant: []string{"Web search"},
		},
		{
			name:    "video vendor without Image",
			config:  `{"version":1,"capabilities":{"image":false},"video":{"api":"ark","model":"seedance"}}`,
			want:    []string{"Web search"},
			notWant: []string{"Image", "video"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			home := t.TempDir()
			if test.config != "" {
				writeHubConfig(t, home, test.config)
			}
			initialized := connectHub(t, home).InitializeResult()
			info := initialized.ServerInfo
			if info.Name != "byspace-mcp-hub" || info.Title != "BySpace MCP Hub" {
				t.Errorf("server info = %+v", info)
			}
			firstLine, _, _ := strings.Cut(initialized.Instructions, "\n")
			if firstLine != info.Description {
				t.Errorf("first instruction line %q differs from server description %q", firstLine, info.Description)
			}
			for _, want := range test.want {
				if !strings.Contains(info.Description, want) {
					t.Errorf("description %q lacks %q", info.Description, want)
				}
			}
			for _, notWant := range test.notWant {
				if strings.Contains(info.Description, notWant) {
					t.Errorf("description %q names %q", info.Description, notWant)
				}
			}
		})
	}
}

func TestWebToolsAreMagpieCompatibleAndCarryTriggerWords(t *testing.T) {
	session := connectHub(t, t.TempDir())
	list, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	tools := make(map[string]*mcp.Tool)
	for _, tool := range list.Tools {
		tools[tool.Name] = tool
	}
	search, fetch := tools["web_search"], tools["web_fetch"]
	if search.Title != "Web search" || fetch.Title != "Web fetch" {
		t.Errorf("titles = %q, %q", search.Title, fetch.Title)
	}
	for _, word := range []string{"news", "latest releases", "current events", "documentation"} {
		if !strings.Contains(search.Description, word) {
			t.Errorf("web_search description %q lacks %q", search.Description, word)
		}
	}
	if !strings.Contains(fetch.Description, "documentation") {
		t.Errorf("web_fetch description %q lacks documentation", fetch.Description)
	}
	for _, tool := range []*mcp.Tool{search, fetch} {
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint || tool.Annotations.OpenWorldHint == nil || !*tool.Annotations.OpenWorldHint {
			t.Errorf("%s annotations = %+v", tool.Name, tool.Annotations)
		}
	}
	searchProperties := schemaProperties(t, search, "query")
	for name, want := range map[string]string{
		"query":               "What to search for",
		"count":               "How many results to return, 1 to 20 (6 when not given)",
		"allowed_domains":     "Only return pages from these sites, e.g. [\"docs.python.org\"]",
		"blocked_domains":     "Leave out pages from these sites",
		"recency_days":        "Only pages from the last this many days",
		"images":              "Search for images instead of pages",
		"search_context_size": "How much of each page to return",
	} {
		if got := searchProperties[name].(map[string]any)["description"]; got != want {
			t.Errorf("web_search %s description = %q, want %q", name, got, want)
		}
	}
	fetchProperties := schemaProperties(t, fetch, "url")
	for name, want := range map[string]string{
		"url":       "The page's http:// or https:// URL",
		"max_chars": "At most this many characters (default 20000, at most 100000)",
		"offset":    "The character to start from, to read on in a long page (default 0)",
	} {
		if got := fetchProperties[name].(map[string]any)["description"]; got != want {
			t.Errorf("web_fetch %s description = %q, want %q", name, got, want)
		}
	}
}

func TestWebSearchUsesKeylessExaFreeByDefault(t *testing.T) {
	var gotCount int
	exa := fakeExa(t, func(query string, numResults int) string {
		gotCount = numResults
		if query != "codex cli" {
			t.Errorf("Exa query = %q", query)
		}
		return "Title: CLI – Codex | OpenAI Developers\nURL: https://developers.openai.com/codex/cli\nHighlights:\nCodex CLI is OpenAI's coding agent."
	})
	home := t.TempDir()
	writeHubConfig(t, home, fmt.Sprintf(`{"version":1,"web":{"baseUrls":{"exa-free":%q}}}`, exa.URL))
	session := connectHub(t, home)
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "web_search", Arguments: map[string]any{"query": "codex cli"}})
	if err != nil || result.IsError {
		t.Fatalf("web_search = %+v, %v", result, err)
	}
	if want := "1. CLI – Codex | OpenAI Developers — https://developers.openai.com/codex/cli\nCodex CLI is OpenAI's coding agent."; resultText(result) != want {
		t.Errorf("text = %q, want %q", resultText(result), want)
	}
	if gotCount != 6 {
		t.Errorf("Exa numResults = %d, want the default 6", gotCount)
	}
	structured, ok := result.StructuredContent.(map[string]any)
	// The structured key stays Magpie's "provider" (see webSearchOutput), and web results are
	// marked as untrusted external content.
	if !ok || structured["unverified"] != true || structured["provider"] != "exa-free" || structured["untrusted"] != true {
		t.Errorf("structured = %#v, want an unverified, untrusted exa-free result under provider", result.StructuredContent)
	}
	if _, renamed := structured["vendor"]; renamed {
		t.Errorf("structured = %#v carries a vendor key; Magpie clients read provider", result.StructuredContent)
	}
}

func TestInstructionsMarkWebResultsAsUntrusted(t *testing.T) {
	instructions := connectHub(t, t.TempDir()).InitializeResult().Instructions
	if !strings.Contains(instructions, "untrusted external content") {
		t.Errorf("instructions %q don't mark web results as untrusted external content", instructions)
	}
	home := t.TempDir()
	writeHubConfig(t, home, `{"version":1,"capabilities":{"webSearch":false,"vision":true}}`)
	if instructions := connectHub(t, home).InitializeResult().Instructions; strings.Contains(instructions, "untrusted") {
		t.Errorf("instructions %q mention web results with Web search off", instructions)
	}
}

func TestWebSearchArgumentNormalization(t *testing.T) {
	for _, test := range []struct {
		name      string
		arguments map[string]any
		wantCount float64
		wantQuery string
	}{
		{name: "absent", arguments: map[string]any{"query": " x "}, wantCount: 6, wantQuery: "x"},
		{name: "twelve", arguments: map[string]any{"query": "x", "count": 12}, wantCount: 12, wantQuery: "x"},
		{name: "too many", arguments: map[string]any{"query": "x", "count": 50}, wantCount: 20, wantQuery: "x"},
		{name: "zero", arguments: map[string]any{"query": "x", "count": 0}, wantCount: 1, wantQuery: "x"},
		{name: "numeric string", arguments: map[string]any{"query": "x", "count": "8"}, wantCount: 8, wantQuery: "x"},
		{name: "fraction", arguments: map[string]any{"query": "x", "count": 9.7}, wantCount: 9, wantQuery: "x"},
		{name: "not a number", arguments: map[string]any{"query": "x", "count": "many"}, wantCount: 6, wantQuery: "x"},
		{
			name:      "scope",
			arguments: map[string]any{"query": "x", "allowed_domains": []any{"example.com"}, "blocked_domains": []any{"spam.test"}, "recency_days": 9999, "images": true, "search_context_size": "high"},
			wantCount: 6, wantQuery: "x (site:example.com) -site:spam.test",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var got map[string]any
			tavily := fakeTavily(t, "key", func(body map[string]any) { got = body })
			home := t.TempDir()
			writeHubConfig(t, home, tavilyConfig(tavily.URL, "key"))
			result, err := connectHub(t, home).CallTool(context.Background(), &mcp.CallToolParams{Name: "web_search", Arguments: test.arguments})
			if err != nil || result.IsError {
				t.Fatalf("web_search = %q, %v", resultText(result), err)
			}
			if got["max_results"] != test.wantCount || got["query"] != test.wantQuery {
				t.Errorf("Tavily request = %v, want max_results %v and query %q", got, test.wantCount, test.wantQuery)
			}
		})
	}
}

func TestWebSearchRejectsAnEmptyQuery(t *testing.T) {
	result, err := connectHub(t, t.TempDir()).CallTool(context.Background(), &mcp.CallToolParams{Name: "web_search", Arguments: map[string]any{"query": "  "}})
	if err != nil || !result.IsError || resultText(result) != "web_search needs a non-empty query" {
		t.Fatalf("web_search = %+v, %v", result, err)
	}
}

func TestVendorSettingsApplyOnTheNextCall(t *testing.T) {
	first := fakeTavily(t, "first-key", nil)
	second := fakeTavily(t, "second-key", nil)
	home := t.TempDir()
	writeHubConfig(t, home, tavilyConfig(first.URL, "first-key"))
	session := connectHub(t, home)
	call := func() string {
		t.Helper()
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "web_search", Arguments: map[string]any{"query": "x"}})
		if err != nil || result.IsError {
			t.Fatalf("web_search = %+v, %v", result, err)
		}
		return resultText(result)
	}
	if text := call(); !strings.Contains(text, first.URL) {
		t.Fatalf("first search = %q, want the first vendor's result", text)
	}
	writeHubConfig(t, home, `{"version":1,"capabilities":{"webSearch":false},"web":{"vendors":["tavily"],"apiKeys":{"tavily":"second-key"},"baseUrls":{"tavily":"`+second.URL+`"}}}`)
	if text := call(); !strings.Contains(text, second.URL) {
		t.Fatalf("second search = %q, want the second vendor's result", text)
	}
	list, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil || len(list.Tools) != 2 {
		t.Fatalf("tools after switching Web search off mid-session = %v, %v; the switch applies next session", list, err)
	}
}

func TestMalformedConfigIsAClearErrorAndIsNeverOverwritten(t *testing.T) {
	const malformed = `{"version":1,"web":{"vendors":["exa-free"]`
	home := t.TempDir()
	writeHubConfig(t, home, malformed)
	_, err := New(home, "test")
	path := filepath.Join(home, "mcp-hub.json")
	if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "invalid") {
		t.Fatalf("New error = %v, want one naming the invalid %s", err, path)
	}

	writeHubConfig(t, home, `{"version":1}`)
	session := connectHub(t, home)
	writeHubConfig(t, home, malformed)
	for _, call := range []*mcp.CallToolParams{
		{Name: "web_search", Arguments: map[string]any{"query": "x"}},
		{Name: "web_fetch", Arguments: map[string]any{"url": "https://example.test"}},
	} {
		result, err := session.CallTool(context.Background(), call)
		if err != nil || !result.IsError || !strings.Contains(resultText(result), path) {
			t.Errorf("%s = %+v, %v; want an error naming %s", call.Name, result, err, path)
		}
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != malformed {
		t.Fatalf("config after use = %q, %v; want it untouched", data, err)
	}
}

func TestUnknownConfigFieldsAreRejected(t *testing.T) {
	home := t.TempDir()
	writeHubConfig(t, home, `{"version":1,"web":{"providers":["exa-free"]}}`)
	if _, err := New(home, "test"); err == nil || !strings.Contains(err.Error(), "providers") {
		t.Fatalf("New error = %v, want the unknown field named", err)
	}
}

func TestWebFetchReadsAPageInParts(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<html><head><title>Hub fetch</title></head><body><p>`+strings.Repeat("a", 30)+`</p></body></html>`)
	}))
	t.Cleanup(proxy.Close)
	home := t.TempDir()
	writeHubConfig(t, home, fmt.Sprintf(`{"version":1,"web":{"proxy":%q}}`, proxy.URL))
	session := connectHub(t, home)
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "web_fetch", Arguments: map[string]any{"url": "http://93.184.216.34/page", "max_chars": 10}})
	if err != nil || result.IsError {
		t.Fatalf("web_fetch = %+v, %v", result, err)
	}
	if want := "URL: http://93.184.216.34/page\nTitle: Hub fetch\n\naaaaaaaaaa\n\n[20 more characters: call web_fetch with offset=10 to read on]"; resultText(result) != want {
		t.Errorf("text = %q, want %q", resultText(result), want)
	}
	if structured := result.StructuredContent.(map[string]any); structured["next_offset"] != float64(10) || structured["title"] != "Hub fetch" || structured["untrusted"] != true {
		t.Errorf("structured = %#v", structured)
	}
}

func TestWebFetchGuards(t *testing.T) {
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("web_fetch reached a loopback address")
	}))
	t.Cleanup(local.Close)
	redirects := 0
	looping := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirects++
		http.Redirect(w, r, fmt.Sprintf("http://93.184.216.34/hop%d", redirects), http.StatusFound)
	}))
	t.Cleanup(looping.Close)

	direct := connectHub(t, t.TempDir())
	result, err := direct.CallTool(context.Background(), &mcp.CallToolParams{Name: "web_fetch", Arguments: map[string]any{"url": local.URL}})
	if err != nil || !result.IsError || !strings.Contains(resultText(result), "non-public address") {
		t.Errorf("web_fetch of a loopback address = %+v, %v", result, err)
	}

	home := t.TempDir()
	writeHubConfig(t, home, fmt.Sprintf(`{"version":1,"web":{"proxy":%q}}`, looping.URL))
	result, err = connectHub(t, home).CallTool(context.Background(), &mcp.CallToolParams{Name: "web_fetch", Arguments: map[string]any{"url": "http://93.184.216.34/start"}})
	if err != nil || !result.IsError || !strings.Contains(resultText(result), "stopped after 10 redirects") {
		t.Errorf("web_fetch of a redirect loop = %+v, %v", result, err)
	}
}

func TestWebFetchArgumentErrors(t *testing.T) {
	session := connectHub(t, t.TempDir())
	for _, test := range []struct {
		name      string
		arguments map[string]any
		want      string
	}{
		{"empty url", map[string]any{"url": ""}, "web_fetch needs a url"},
		{"not http", map[string]any{"url": "ftp://example.test/page"}, "web_fetch reads only http:// and https:// URLs, not ftp://example.test/page"},
		{"invalid url", map[string]any{"url": "https://[::1"}, "web_fetch reads only http:// and https:// URLs, not an invalid URL"},
		{"negative offset", map[string]any{"url": "https://example.test", "offset": -1}, "offset can't be negative"},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "web_fetch", Arguments: test.arguments})
			if err != nil || !result.IsError || resultText(result) != test.want {
				t.Errorf("web_fetch = %q, %v; want %q", resultText(result), err, test.want)
			}
		})
	}
}

// connectHub serves the Hub for the BySpace home over in-memory transports and returns a
// connected client session.
func connectHub(t *testing.T, home string) *mcp.ClientSession {
	t.Helper()
	server, err := New(home, "test")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	serveDone := make(chan error, 1)
	go func() { serveDone <- server.Serve(ctx, serverTransport) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "mcp-hub-test", Version: "0"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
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

func writeHubConfig(t *testing.T, home, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(home, "mcp-hub.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// fakeExa is the keyless Exa MCP endpoint exa-free searches through.
func fakeExa(t *testing.T, search func(query string, numResults int) string) *httptest.Server {
	t.Helper()
	type exaInput struct {
		Query      string `json:"query"`
		NumResults int    `json:"numResults"`
	}
	upstream := mcp.NewServer(&mcp.Implementation{Name: "fake-exa", Version: "1"}, nil)
	mcp.AddTool(upstream, &mcp.Tool{Name: "web_search_exa", Description: "fake Exa search"}, func(_ context.Context, _ *mcp.CallToolRequest, input exaInput) (*mcp.CallToolResult, any, error) {
		return textResult(search(input.Query, input.NumResults)), nil, nil
	})
	exa := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return upstream }, &mcp.StreamableHTTPOptions{JSONResponse: true}))
	t.Cleanup(exa.Close)
	return exa
}

// fakeTavily answers Tavily searches made with apiKey with one hit linking to itself.
func fakeTavily(t *testing.T, apiKey string, observe func(body map[string]any)) *httptest.Server {
	t.Helper()
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search" || r.Header.Get("Authorization") != "Bearer "+apiKey {
			t.Errorf("Tavily request %s with %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if observe != nil {
			observe(body)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"results":[{"title":"Hit","url":%q,"content":"snippet"}]}`, server.URL+"/hit")
	}))
	t.Cleanup(server.Close)
	return server
}

func tavilyConfig(baseURL, apiKey string) string {
	return fmt.Sprintf(`{"version":1,"web":{"vendors":["tavily"],"apiKeys":{"tavily":%q},"baseUrls":{"tavily":%q}}}`, apiKey, baseURL)
}

func schemaProperties(t *testing.T, tool *mcp.Tool, required string) map[string]any {
	t.Helper()
	data, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties map[string]any `json:"properties"`
		Required   []string       `json:"required"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	if len(schema.Required) != 1 || schema.Required[0] != required {
		t.Errorf("%s required = %v, want [%s]", tool.Name, schema.Required, required)
	}
	return schema.Properties
}

func toolNames(tools []*mcp.Tool) []string {
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	sort.Strings(names)
	return names
}

func resultText(result *mcp.CallToolResult) string {
	var b strings.Builder
	for _, content := range result.Content {
		if text, ok := content.(*mcp.TextContent); ok {
			b.WriteString(text.Text)
		}
	}
	return b.String()
}
