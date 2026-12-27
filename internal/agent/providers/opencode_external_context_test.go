package providers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestOpenCodeExternalSessionPreservesNativeEnvironment(t *testing.T) {
	var environmentWrites atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/environment") {
			environmentWrites.Add(1)
		}
		if r.URL.Path == "/api/event" {
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer peer.Close()
	session, err := StartOpenCodeSession(LaunchConfig{
		Provider: "opencode", Cwd: t.TempDir(), SessionHandle: "native-root",
		Env: []string{"BYSPACE_AGENT_ID=local-agent", "PATH=local-path", "HOME=local-home"},
	}, peer.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	if got := environmentWrites.Load(); got != 0 {
		t.Fatalf("external native environment overwritten %d times", got)
	}
}

func TestOpenCodeExternalSessionRejectsProcessOverridesBeforeMutation(t *testing.T) {
	var writes atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writes.Add(1)
		}
		_, _ = w.Write([]byte(`{"id":"root"}`))
	}))
	defer peer.Close()
	t.Setenv("BYSPACE_TEST_PROVIDER_OPTION", "baseline")
	session, err := StartOpenCodeSession(LaunchConfig{Provider: "opencode", Cwd: t.TempDir(), Env: []string{"BYSPACE_TEST_PROVIDER_OPTION=changed"}}, peer.URL)
	if session != nil {
		_ = session.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "BYSPACE_TEST_PROVIDER_OPTION") {
		t.Fatalf("process override was not refused: %v", err)
	}
	if strings.Contains(err.Error(), "changed") {
		t.Fatal("error disclosed a configured value")
	}
	if writes.Load() != 0 {
		t.Fatal("external process override mutated the service before refusal")
	}
}
