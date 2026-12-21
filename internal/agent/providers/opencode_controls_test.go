package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// HTTP shapes match @opencode/client@2.0.10, pinned by Paseo a657c855.
// This peer never starts a provider process.
type openCodeControlsPeer struct {
	mu         sync.Mutex
	model      map[string]any
	agent      string
	operations []map[string]any
	reject     bool
	events     chan string
	prompts    chan struct{}
}

func newOpenCodeControlsPeer(t *testing.T) (*openCodeControlsPeer, *OpenCodeSession) {
	return newOpenCodeControlsPeerWithConfig(t, LaunchConfig{})
}

func newOpenCodeControlsPeerWithConfig(t *testing.T, cfg LaunchConfig) (*openCodeControlsPeer, *OpenCodeSession) {
	t.Helper()
	peer := &openCodeControlsPeer{model: map[string]any{"providerID": "fixture", "id": "one", "variant": "high"}, agent: "review", events: make(chan string, 16), prompts: make(chan struct{}, 1)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/event" {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			for {
				select {
				case event := <-peer.events:
					_, _ = w.Write([]byte("data: " + event + "\n\n"))
					w.(http.Flusher).Flush()
				case <-r.Context().Done():
					return
				}
			}
		}
		if r.URL.Path == "/api/model" || r.URL.Path == "/api/model/default" || r.URL.Path == "/api/agent" {
			if got := r.URL.Query().Get("location[directory]"); got != "/fixture" {
				t.Errorf("v2 catalog location = %q, want /fixture", got)
			}
		}
		peer.mu.Lock()
		defer peer.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/session/session-1/permission", "/api/session/session-1/form", "/api/session":
			_, _ = w.Write([]byte(`{"data":[]}`))
		case "/api/model":
			_, _ = w.Write([]byte(`{"data":[{"providerID":"fixture","id":"one","name":"One","enabled":true,"variants":[{"id":"high"}]},{"providerID":"fixture","id":"two","name":"Two","enabled":true,"variants":[{"id":"low"}]},{"providerID":"fixture","id":"disabled","enabled":false}]}`))
		case "/api/model/default":
			_, _ = w.Write([]byte(`{"data":{"providerID":"fixture","id":"two","variant":"not-supported"}}`))
		case "/api/agent":
			_, _ = w.Write([]byte(`{"data":[{"id":"review","name":"Review","mode":"primary"},{"id":"plan","name":"Plan","mode":"primary"},{"id":"hidden","hidden":true},{"id":"child","mode":"subagent"}]}`))
		case "/api/session/session-1":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"id": "session-1", "model": peer.model, "agent": peer.agent}})
		case "/api/session/session-1/prompt":
			peer.prompts <- struct{}{}
			_, _ = w.Write([]byte(`{}`))
		case "/api/session/session-1/permission/permission-1/reply":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			peer.operations = append(peer.operations, body)
			if peer.reject {
				http.Error(w, "native rejection", http.StatusConflict)
				return
			}
			_, _ = w.Write([]byte(`{}`))
		case "/api/session/session-1/model", "/api/session/session-1/agent":
			if r.Method != http.MethodPost {
				t.Errorf("control method = %s", r.Method)
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			peer.operations = append(peer.operations, body)
			if peer.reject {
				http.Error(w, "native rejection", http.StatusBadRequest)
				return
			}
			if model, ok := body["model"].(map[string]any); ok {
				peer.model = model
			}
			if agent, ok := body["agent"].(string); ok {
				peer.agent = agent
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	cfg.Cwd, cfg.SessionHandle = "/fixture", "session-1"
	session, err := newHTTPOpenCodeSessionForVersion(cfg, server.URL, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return peer, session
}

func TestOpenCodeLaunchRefusesUnsupportedPermissionRules(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }))
	defer server.Close()
	session, err := newOpenCodeV2Session(LaunchConfig{SessionHandle: "session-1", ProviderOptions: map[string]any{"permission": "deny", "auto_accept": true}}, server.URL, "")
	if session != nil {
		defer session.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "permission") {
		t.Fatalf("launch silently ignored requested permission restrictions: %v", err)
	}
}

func TestOpenCodeModelResetUsesEnabledNativeDefaultWithoutStaleVariant(t *testing.T) {
	peer, session := newOpenCodeControlsPeer(t)
	if _, err := session.SetModel(context.Background(), "fixture", "disabled"); err == nil {
		t.Fatal("disabled model accepted")
	}
	if _, err := session.SetModel(context.Background(), "", ""); err != nil {
		t.Fatal(err)
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	want := map[string]any{"model": map[string]any{"providerID": "fixture", "id": "two"}}
	if len(peer.operations) != 1 || !reflect.DeepEqual(peer.operations[0], want) {
		t.Fatalf("native reset = %#v", peer.operations)
	}
}

func TestOpenCodeV2LaunchSelectionsAreAppliedBeforeFirstPrompt(t *testing.T) {
	peer, session := newOpenCodeControlsPeerWithConfig(t, LaunchConfig{ModelProvider: "fixture", Model: "two", ThinkingOptionID: "low", ModeID: "plan"})
	state, err := session.GetState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if state.Model == nil || state.Model.ID != "two" || state.ThinkingLevel != "low" || state.ModeID != "plan" {
		t.Fatalf("launch state = %+v", state)
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	if len(peer.operations) != 3 {
		t.Fatalf("launch operations = %#v", peer.operations)
	}
}

func TestOpenCodeV2PromptDoesNotReapplySessionControls(t *testing.T) {
	peer, session := newOpenCodeControlsPeer(t)
	if _, err := session.SetModel(context.Background(), "fixture", "one"); err != nil {
		t.Fatal(err)
	}
	if err := session.SetThinkingLevel(context.Background(), "high"); err != nil {
		t.Fatal(err)
	}
	if err := session.SetMode(context.Background(), "plan"); err != nil {
		t.Fatal(err)
	}
	peer.mu.Lock()
	before := len(peer.operations)
	peer.mu.Unlock()
	if err := session.Prompt(context.Background(), "fixture", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-peer.prompts:
	case <-time.After(3 * time.Second):
		t.Fatal("prompt not received")
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	if len(peer.operations) != before {
		t.Fatalf("prompt reapplied session controls: %#v", peer.operations[before:])
	}
}

func TestOpenCodeV1RetainsOnlyAdvertisedVariantsAndOmitsNativeDefaults(t *testing.T) {
	prompts := make(chan map[string]any, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/event", "/global/event":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "/provider":
			_, _ = w.Write([]byte(`{"all":[{"id":"fixture","models":{"one":{"name":"One","variants":{"high":{}}},"two":{"name":"Two","variants":{"low":{}}}}}],"connected":["fixture"]}`))
		case "/agent":
			_, _ = w.Write([]byte(`[{"name":"review","mode":"primary"}]`))
		case "/config":
			_, _ = w.Write([]byte(`{"default_agent":"review"}`))
		case "/session/session-1/prompt_async":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			prompts <- body
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected v1 operation %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	session, err := newHTTPOpenCodeSessionForVersion(LaunchConfig{SessionHandle: "session-1", Cwd: "/fixture"}, server.URL, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	ctx := context.Background()
	if _, err := session.SetModel(ctx, "fixture", "one"); err != nil {
		t.Fatal(err)
	}
	if err := session.SetThinkingLevel(ctx, "high"); err != nil {
		t.Fatal(err)
	}
	if _, err := session.SetModel(ctx, "fixture", "two"); err != nil {
		t.Fatal(err)
	}
	if err := session.SetThinkingLevel(ctx, "high"); err == nil {
		t.Fatal("v1 accepted a stale variant on another model")
	}
	state, err := session.GetState(ctx)
	if err != nil || state.ThinkingLevel != "" {
		t.Fatalf("v1 retained stale variant: %+v, %v", state, err)
	}
	if err := session.SetMode(ctx, "full-access"); err == nil {
		t.Fatal("v1 expanded a legacy mode")
	}
	if err := session.SetThinkingLevel(ctx, "low"); err != nil {
		t.Fatal(err)
	}
	if _, err := session.SetModel(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := session.SetMode(ctx, "default"); err != nil {
		t.Fatal(err)
	}
	if err := session.Prompt(ctx, "fixture", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case body := <-prompts:
		for _, key := range []string{"model", "variant", "agent"} {
			if _, ok := body[key]; ok {
				t.Fatalf("native default included %s: %#v", key, body)
			}
		}
	case <-time.After(3 * time.Second):
		t.Fatal("v1 prompt not received")
	}
}

func TestOpenCodeAutoAcceptIsExplicitOneTimeAndRollsBackOnRejection(t *testing.T) {
	peer, session := newOpenCodeControlsPeer(t)
	requested := make(chan struct{}, 1)
	session.OnEvent(func(event map[string]any) {
		if event["type"] == "permission_requested" {
			requested <- struct{}{}
		}
	})
	peer.events <- `{"type":"permission.asked","properties":{"id":"permission-1","sessionID":"session-1","permission":"shell","patterns":["echo fixture"]}}`
	select {
	case <-requested:
	case <-time.After(3 * time.Second):
		t.Fatal("permission not delivered")
	}
	peer.events <- `{"type":"form.created","properties":{"form":{"id":"form-1","sessionID":"session-1","fields":[{"key":"answer","type":"text","title":"Question","required":true}]}}}`
	select {
	case <-requested:
	case <-time.After(3 * time.Second):
		t.Fatal("form not delivered")
	}
	if len(session.PendingPermissions()) != 2 {
		t.Fatal("default policy auto-approved a permission or question")
	}
	peer.mu.Lock()
	peer.reject = true
	peer.mu.Unlock()
	if err := session.ApplyOptions(context.Background(), map[string]any{"auto_accept": true}); err == nil {
		t.Fatal("rejected approval accepted")
	}
	if len(session.PendingPermissions()) != 2 {
		t.Fatal("rejection lost the pending permission")
	}
	peer.mu.Lock()
	peer.reject = false
	peer.mu.Unlock()
	if err := session.ApplyOptions(context.Background(), map[string]any{"permission": "allow", "auto_accept": true}); err == nil {
		t.Fatal("live permission expansion accepted")
	}
	if err := session.ApplyOptions(context.Background(), map[string]any{"auto_accept": "yes"}); err == nil {
		t.Fatal("invalid auto_accept accepted")
	}
	if err := session.ApplyOptions(context.Background(), map[string]any{"auto_accept": true}); err != nil {
		t.Fatal(err)
	}
	if pending := session.PendingPermissions(); len(pending) != 1 || pending[0]["kind"] != "question" {
		t.Fatalf("auto-accept resolved a question: %#v", pending)
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	if len(peer.operations) != 2 || !reflect.DeepEqual(peer.operations[1], map[string]any{"decision": "once"}) {
		t.Fatalf("approval operations = %#v", peer.operations)
	}
}

func TestOpenCodeLiveModeDoesNotMapLegacyFullAccessOrElevatePermissions(t *testing.T) {
	peer, session := newOpenCodeControlsPeer(t)
	for _, mode := range []string{"full-access", "hidden", "child", "absent"} {
		if err := session.SetMode(context.Background(), mode); err == nil {
			t.Fatalf("unsupported mode %q accepted", mode)
		}
	}
	if err := session.SetMode(context.Background(), "plan"); err != nil {
		t.Fatal(err)
	}
	peer.mu.Lock()
	if len(peer.operations) != 1 || !reflect.DeepEqual(peer.operations[0], map[string]any{"agent": "plan"}) {
		t.Fatalf("mode operations = %#v", peer.operations)
	}
	peer.reject = true
	peer.mu.Unlock()
	if err := session.SetMode(context.Background(), "review"); err == nil {
		t.Fatal("native mode rejection accepted")
	}
	state, err := session.GetState(context.Background())
	if err != nil || state.ModeID != "plan" {
		t.Fatalf("mode after rejection = %+v, %v", state, err)
	}
}

func TestOpenCodeLiveVariantRejectsUnavailableAndResetsNativeDefault(t *testing.T) {
	peer, session := newOpenCodeControlsPeer(t)
	if err := session.SetThinkingLevel(context.Background(), "impossible"); err == nil {
		t.Fatal("unavailable variant accepted")
	}
	peer.mu.Lock()
	if len(peer.operations) != 0 {
		t.Fatal("invalid variant reached the native server")
	}
	peer.mu.Unlock()
	if err := session.SetThinkingLevel(context.Background(), "default"); err != nil {
		t.Fatal(err)
	}
	peer.mu.Lock()
	if len(peer.operations) != 1 || peer.model["variant"] != nil {
		t.Fatalf("default did not omit variant: %#v", peer.operations)
	}
	peer.reject = true
	peer.mu.Unlock()
	if err := session.SetThinkingLevel(context.Background(), "high"); err == nil {
		t.Fatal("native rejection accepted")
	}
	state, err := session.GetState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if state.Model == nil || state.Model.ID != "one" || state.Model.Provider != "fixture" || state.ThinkingLevel != "" || state.ModeID != "review" {
		t.Fatalf("runtime differs from native acceptance: %+v", state)
	}
}

func TestOpenCodeLiveModelIsAcceptedBeforeAnotherPrompt(t *testing.T) {
	peer, session := newOpenCodeControlsPeer(t)
	if _, err := session.SetModel(context.Background(), "fixture", "two"); err != nil {
		t.Fatal(err)
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	want := map[string]any{"model": map[string]any{"providerID": "fixture", "id": "two"}}
	if len(peer.operations) != 1 || !reflect.DeepEqual(peer.operations[0], want) {
		t.Fatalf("native operations = %#v, want %#v before a prompt", peer.operations, want)
	}
}
