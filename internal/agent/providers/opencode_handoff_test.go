package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestOpenCodeV2SeedsHandoffContextThroughSessionInstructions(t *testing.T) {
	var method, path string
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	s := &OpenCodeSession{baseURL: server.URL, version: 2, httpClient: server.Client(), sessionID: "ses_1"}
	if !s.HandoffCapabilities().SeedContext {
		t.Fatal("OpenCode v2 must advertise handoff seeding")
	}
	if err := SeedHandoffContext(context.Background(), s, "idle checkpoint context"); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPut || path != "/api/session/ses_1/instructions/byspace-handoff" || body["value"] != "idle checkpoint context" {
		t.Fatalf("request = %s %s %v", method, path, body)
	}
}

func TestOpenCodeV1DoesNotAdvertiseHandoffSeeding(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
	}))
	defer server.Close()
	s := &OpenCodeSession{baseURL: server.URL, version: 1, httpClient: server.Client(), sessionID: "ses_1"}
	if got := s.HandoffCapabilities(); got.SeedContext {
		t.Fatalf("OpenCode v1 capabilities = %+v", got)
	}
	if err := SeedHandoffContext(context.Background(), s, "context"); err == nil || !strings.Contains(err.Error(), "cannot seed") {
		t.Fatalf("v1 seed error = %v", err)
	}
}

var _ sdk.HandoffContextSeeder = (*OpenCodeSession)(nil)
