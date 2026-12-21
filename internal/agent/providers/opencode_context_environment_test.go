package providers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestOpenCodeOwnedContextPreservesSupportedOperationalEnvironment(t *testing.T) {
	updates := make(chan map[string]string, 16)
	streams := make(chan chan struct{}, 8)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/environment") {
			var input struct{ Variables map[string]string }
			_ = json.NewDecoder(r.Body).Decode(&input)
			updates <- input.Variables
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Path == "/api/event" {
			w.(http.Flusher).Flush()
			disconnect := make(chan struct{})
			streams <- disconnect
			select {
			case <-disconnect:
			case <-r.Context().Done():
			}
			return
		}
		_, _ = w.Write([]byte(`{"data":[],"cursor":{"next":null}}`))
	}))
	defer peer.Close()
	t.Setenv("GOROOT", "ambient-must-not-be-restored")
	cfg := LaunchConfig{Cwd: t.TempDir(), SessionHandle: "root", Env: []string{
		"BYSPACE_AGENT_ID=owner", "BYSPACE_AGENT_CWD=stale", "PWD=stale", "USER=fixture-user",
		"PATH=/fixture/bin", "HOME=/fixture/home", "SHELL=/fixture/shell", "TMPDIR=/fixture/tmp",
		"LANG=C.UTF-8", "LC_TIME=C", "GOPATH=/fixture/go", "CARGO_HOME=/fixture/cargo",
		"RUSTUP_HOME=/fixture/rustup", "JAVA_HOME=/fixture/java", "VIRTUAL_ENV=/fixture/venv",
		"XDG_CACHE_HOME=/fixture/cache", "NO_PROXY=localhost,127.0.0.1,::1", "TEMP=",
		"CUSTOM_TOKEN=never-transfer", "CUSTOM_NORMAL=not-supported", "NODE_OPTIONS=never-transfer",
		"ELECTRON_RUN_AS_NODE=1", "CLAUDECODE=1", "BYSPACE_AGENT_CREDENTIAL=never-transfer",
	}}
	session, err := newOpenCodeV2SessionWithContext(cfg, peer.URL, "", false, newOpenCodeSessionContext(cfg))
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	waitStream := func() chan struct{} {
		t.Helper()
		select {
		case stream := <-streams:
			return stream
		case <-time.After(3 * time.Second):
			t.Fatal("context event stream did not open")
			return nil
		}
	}
	firstStream := waitStream()
	got := <-updates
	for key, want := range map[string]string{
		"USER": "fixture-user", "PATH": "/fixture/bin", "HOME": "/fixture/home", "SHELL": "/fixture/shell",
		"TMPDIR": "/fixture/tmp", "LANG": "C.UTF-8", "LC_TIME": "C", "GOPATH": "/fixture/go",
		"CARGO_HOME": "/fixture/cargo", "RUSTUP_HOME": "/fixture/rustup", "JAVA_HOME": "/fixture/java",
		"VIRTUAL_ENV": "/fixture/venv", "XDG_CACHE_HOME": "/fixture/cache", "NO_PROXY": "localhost,127.0.0.1,::1",
		"BYSPACE_AGENT_ID": "owner", "BYSPACE_AGENT_CWD": cfg.Cwd, "PWD": cfg.Cwd,
	} {
		if value, exists := got[key]; !exists || value != want {
			t.Errorf("native environment %s = %q (present=%v), want %q", key, value, exists, want)
		}
	}
	if value, exists := got["TEMP"]; !exists || value != "" {
		t.Error("explicit empty TEMP was not preserved")
	}
	for _, key := range []string{"GOROOT", "CUSTOM_TOKEN", "CUSTOM_NORMAL", "NODE_OPTIONS", "ELECTRON_RUN_AS_NODE", "CLAUDECODE", "BYSPACE_AGENT_CREDENTIAL"} {
		if _, exists := got[key]; exists {
			t.Errorf("unset or unsupported variable %s entered native state", key)
		}
	}
	for len(updates) > 0 {
		<-updates
	}
	close(firstStream)
	_ = waitStream()
	if restored := <-updates; !reflect.DeepEqual(restored, got) {
		t.Fatalf("reconnect changed operational snapshot: %v", restored)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	cleared := <-updates
	if cleared["USER"] != "fixture-user" || cleared["BYSPACE_AGENT_ID"] != "" {
		t.Fatalf("close changed operational environment or retained identity: %v", cleared)
	}
	resumed, err := newOpenCodeV2SessionWithContext(cfg, peer.URL, "", false, newOpenCodeSessionContext(cfg))
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	_ = waitStream()
	if restored := <-updates; !reflect.DeepEqual(restored, got) {
		t.Fatalf("resume changed operational snapshot: %v", restored)
	}
}

func TestOpenCodeContextHonorsOperatingSystemEnvironmentCase(t *testing.T) {
	cfg := LaunchConfig{Cwd: "/selected", Env: []string{"BYSPACE_AGENT_ID=owner", "PATH=first", "Path=second", "path=third", "home=/lowercase", "USER=fixture"}}
	scope := newOpenCodeSessionContext(cfg)
	if runtime.GOOS == "windows" {
		if scope.variables["path"] != "third" || scope.variables["home"] != "/lowercase" {
			t.Fatalf("Windows spelling/last-value semantics were lost: %v", scope.variables)
		}
		if _, exists := scope.variables["PATH"]; exists {
			t.Fatal("Windows environment contains duplicate PATH casing")
		}
	} else {
		if scope.variables["PATH"] != "first" {
			t.Fatal("POSIX PATH was replaced by a differently cased variable")
		}
		for _, key := range []string{"Path", "path", "home"} {
			if _, exists := scope.variables[key]; exists {
				t.Fatalf("unsupported POSIX variable %s entered native state", key)
			}
		}
	}
}
