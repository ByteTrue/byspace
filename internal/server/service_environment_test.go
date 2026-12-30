package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
	"github.com/coder/websocket"
)

func TestWorkspaceServiceEnvironmentChild(t *testing.T) {
	if os.Getenv("BYSPACE_TEST_SERVICE_CHILD") != "1" {
		return
	}
	name := os.Args[len(os.Args)-1]
	writeServiceChildEnv(name)
	if name == "terminal" || name == "setup" || name == "teardown" {
		return
	}
	port := os.Getenv("BYSPACE_PORT")
	if name == "delayed" {
		var listener net.Listener
		for {
			_, err := os.Stat("listen")
			switch {
			case err == nil && listener == nil:
				listener, err = net.Listen("tcp", "127.0.0.1:"+port)
				if err != nil {
					t.Fatal(err)
				}
			case os.IsNotExist(err) && listener != nil:
				_ = listener.Close()
				listener = nil
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	err := http.ListenAndServe("127.0.0.1:"+port, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, name)
	}))
	t.Fatal(err)
}

func writeServiceChildEnv(name string) {
	env := make(map[string]string)
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		switch key {
		case "BYSPACE_PORT", "BYSPACE_URL", "BYSPACE_WORKTREE_PORT", "BYSPACE_BRANCH_NAME", "WORKSPACE_SCRIPT_PORT":
			env[key] = value
		default:
			if strings.HasPrefix(key, "BYSPACE_SERVICE_") && (strings.HasSuffix(key, "_PORT") || strings.HasSuffix(key, "_URL")) {
				env[key] = value
			}
		}
	}
	data, _ := json.Marshal(env)
	if err := os.WriteFile(name+".env", data, 0600); err != nil {
		panic(err)
	}
}

func serviceEnvironmentCommand(name string) string {
	if runtime.GOOS == "windows" {
		return "& $env:BYSPACE_TEST_SERVICE_EXE '-test.run=^TestWorkspaceServiceEnvironmentChild$' -- " + name
	}
	return "exec \"$BYSPACE_TEST_SERVICE_EXE\" '-test.run=^TestWorkspaceServiceEnvironmentChild$' -- " + name
}

func seedServiceEnvironment(t *testing.T) (*Server, string, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BYSPACE_TEST_SERVICE_CHILD", "1")
	t.Setenv("BYSPACE_TEST_SERVICE_EXE", exe)
	s := newIsolatedTestServer(t, t.TempDir())
	dir := t.TempDir()
	ws := store.WorkspaceRecord{WorkspaceID: "services", Cwd: dir, Kind: "directory"}
	if err := s.store.UpsertWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	return s, ws.WorkspaceID, dir
}

func writeServiceConfig(t *testing.T, dir string, scripts map[string]any, lifecycle map[string]string) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"scripts": scripts, "worktree": lifecycle})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "byspace.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func readServiceChildEnv(t *testing.T, dir, name string) map[string]string {
	t.Helper()
	var env map[string]string
	waitForCondition(t, 5*time.Second, func() bool {
		data, err := os.ReadFile(filepath.Join(dir, name+".env"))
		return err == nil && json.Unmarshal(data, &env) == nil
	}, name+" process environment")
	return env
}

func TestWorkspaceServicePeerURLs(t *testing.T) {
	s, id, dir := seedServiceEnvironment(t)
	writeServiceConfig(t, dir, map[string]any{
		"api.v2!":  map[string]string{"type": "service", "command": serviceEnvironmentCommand("api")},
		"web--app": map[string]string{"type": "service", "command": serviceEnvironmentCommand("web")},
	}, nil)
	for _, name := range []string{"api.v2!", "web--app"} {
		if _, err := s.commands().startWorkspaceScript(t.Context(), id, name); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.stopWorkspaceScript(id, name) })
	}
	api := readServiceChildEnv(t, dir, "api")
	web := readServiceChildEnv(t, dir, "web")
	for _, item := range []struct {
		name, key string
		env       map[string]string
	}{
		{"api", "BYSPACE_SERVICE_API_V2", api},
		{"web", "BYSPACE_SERVICE_WEB_APP", web},
	} {
		port := item.env["BYSPACE_PORT"]
		if n, err := strconv.Atoi(port); err != nil || n < 1 {
			t.Fatalf("%s has invalid service port %q", item.name, port)
		}
		url := "http://localhost:" + port
		if item.env["BYSPACE_URL"] != url || api[item.key+"_URL"] != url || web[item.key+"_URL"] != url ||
			api[item.key+"_PORT"] != port || web[item.key+"_PORT"] != port {
			t.Fatalf("%s want %s in self and peer URL variables, got self=%q api=%q web=%q", item.name, url,
				item.env["BYSPACE_URL"], api[item.key+"_URL"], web[item.key+"_URL"])
		}
		waitForCondition(t, 5*time.Second, func() bool {
			client := http.Client{Timeout: 250 * time.Millisecond, Transport: &http.Transport{DisableKeepAlives: true}}
			res, err := client.Get(url)
			if err != nil {
				return false
			}
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			return err == nil && string(body) == item.name
		}, item.name+" endpoint through injected URL")
	}

	other := t.TempDir()
	otherID := "other-services"
	if err := s.store.UpsertWorkspace(store.WorkspaceRecord{WorkspaceID: otherID, Cwd: other, Kind: "directory"}); err != nil {
		t.Fatal(err)
	}
	apiPort, _ := strconv.Atoi(api["BYSPACE_PORT"])
	writeServiceConfig(t, other, map[string]any{"api.v2!": map[string]any{
		"type": "service", "command": serviceEnvironmentCommand("other"), "port": apiPort,
	}}, nil)

	s.commands().stopWorkspaceScript(id, "api.v2!")
	if _, err := s.commands().startWorkspaceScript(t.Context(), otherID, "api.v2!"); err == nil || !strings.Contains(err.Error(), "already assigned") {
		t.Fatalf("running web peer could contact a different Workspace through its API URL: %v", err)
	}
	retry, err := s.commands().startWorkspaceScript(t.Context(), id, "api.v2!")
	if err != nil || retry["port"] != apiPort {
		t.Fatalf("retry lost the peer's API address: %v (%v)", retry, err)
	}
	s.commands().stopWorkspaceScript(id, "api.v2!")
	s.commands().stopWorkspaceScript(id, "web--app")

	p, err := s.commands().startWorkspaceScript(t.Context(), otherID, "api.v2!")
	if err != nil || p["port"] != apiPort {
		t.Fatalf("last peer exit did not free the API port: %v (%v)", p, err)
	}
	t.Cleanup(func() { s.stopWorkspaceScript(otherID, "api.v2!") })
	sibling := readServiceChildEnv(t, other, "other")
	if _, present := sibling["BYSPACE_SERVICE_WEB_APP_URL"]; present {
		t.Fatal("different Workspace inherited the original web peer URL")
	}
}

func TestWorkspaceServiceReadinessAndRetry(t *testing.T) {
	s, id, dir := seedServiceEnvironment(t)
	config := func(command string) {
		writeServiceConfig(t, dir, map[string]any{
			"web": map[string]string{"type": "service", "command": command},
		}, nil)
	}
	command := serviceEnvironmentCommand("delayed")
	config(command)

	ts := httptest.NewServer(s)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	first := dialOpenSession(t, ctx, url, "services-owner")
	second := dialOpenSession(t, ctx, url, "services-observer")
	t.Cleanup(func() { s.stopWorkspaceScript(id, "web") })

	source := &store.UntrustedSource{CheckoutID: "fixture", Kind: "change_request", Forge: "github", Number: 23, HeadRepository: "fixture/fork"}
	setTrust := func(value *store.UntrustedSource) {
		t.Helper()
		_, err := s.store.UpdateWorkspace(id, func(rec *store.WorkspaceRecord) error {
			rec.UntrustedSource = value
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	setTrust(source)
	if _, err := s.commands().startWorkspaceScript(ctx, id, "web"); err == nil || !strings.Contains(err.Error(), "#23") {
		t.Fatalf("expected failed trust check, got %v", err)
	}
	setTrust(nil)
	start := func() map[string]any {
		t.Helper()
		p, err := s.commands().startWorkspaceScript(ctx, id, "web")
		if err != nil || p["health"] != nil || p["lifecycle"] != "running" {
			t.Fatalf("expected a pending service with a live terminal, got %v (%v)", p, err)
		}
		return p
	}
	p := start()
	readServiceChildEnv(t, dir, "delayed")
	if err := os.WriteFile(filepath.Join(dir, "listen"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitHealth := func(want string) {
		t.Helper()
		for _, ws := range []*websocket.Conn{first, second} {
			for {
				event := readUntilSessionType(t, ctx, ws, "script_status_update", "")
				rows, _ := event["scripts"].([]any)
				if len(rows) == 1 && rows[0].(map[string]any)["health"] == want {
					if got := rows[0].(map[string]any)["terminalId"]; got != p["terminalId"] {
						t.Fatalf("%s event for a different terminal: %v", want, rows)
					}
					break
				}
			}
		}
	}
	waitHealth("healthy")
	if err := os.Remove(filepath.Join(dir, "listen")); err != nil {
		t.Fatal(err)
	}
	waitHealth("unhealthy")
	if err := os.WriteFile(filepath.Join(dir, "listen"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitHealth("healthy")

	config(command + " changed")
	got, err := s.queries().workspaceScripts(id)
	if err != nil || len(got.Scripts) != 1 || got.Scripts[0]["health"] != nil {
		t.Fatalf("old command reported ready after config changed: %v (%v)", got, err)
	}
	config(command)
	setTrust(source)
	got, err = s.queries().workspaceScripts(id)
	if err != nil || len(got.Scripts) != 1 || got.Scripts[0]["health"] != nil {
		t.Fatalf("service reported ready after trust changed: %v (%v)", got, err)
	}
	stopped := s.commands().stopWorkspaceScript(id, "web")
	if stopped["health"] != nil || stopped["lifecycle"] != "stopped" || stopped["port"] != nil {
		t.Fatalf("stopped service leaked readiness or a port: %v", stopped)
	}
	if err := os.Remove(filepath.Join(dir, "listen")); err != nil {
		t.Fatal(err)
	}
	setTrust(nil)
	retried := start()
	if retried["terminalId"] == p["terminalId"] || retried["port"] != p["port"] {
		t.Fatalf("retry must reuse the available port with a new terminal: %v -> %v", p, retried)
	}
}

func TestWorkspaceServiceEnvironmentCollision(t *testing.T) {
	s, id, dir := seedServiceEnvironment(t)
	scripts := map[string]any{
		"web.app": map[string]string{"type": "service", "command": serviceEnvironmentCommand("web")},
		"web-app": map[string]string{"type": "service", "command": serviceEnvironmentCommand("duplicate")},
	}
	writeServiceConfig(t, dir, scripts, nil)
	if _, err := s.commands().startWorkspaceScript(t.Context(), id, "web.app"); err == nil || !strings.Contains(err.Error(), "WEB_APP") {
		t.Fatalf("normalization collision must refuse first launch, got %v", err)
	}
	delete(scripts, "web-app")
	writeServiceConfig(t, dir, scripts, nil)
	if _, err := s.commands().startWorkspaceScript(t.Context(), id, "web.app"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.stopWorkspaceScript(id, "web.app") })
	readServiceChildEnv(t, dir, "web")
}

func TestWorkspaceWorktreePortEnvironment(t *testing.T) {
	s, id, dir := seedServiceEnvironment(t)
	_, err := s.store.UpdateWorkspace(id, func(rec *store.WorkspaceRecord) error {
		rec.Kind = "worktree"
		rec.WorktreeRoot = &dir
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "-q", "--allow-empty", "-m", "fixture")
	gitIn(t, dir, "checkout", "-q", "--detach")
	t.Setenv("BYSPACE_WORKTREE_PORT", "9999")
	t.Setenv("BYSPACE_SERVICE_SIBLING_PORT", "9998")
	t.Setenv("BYSPACE_SERVICE_SIBLING_URL", "http://localhost:9998")
	t.Setenv("BYSPACE_PORT", "9997")
	t.Setenv("BYSPACE_URL", "http://localhost:9997")
	writeServiceConfig(t, dir, nil, map[string]string{"teardown": serviceEnvironmentCommand("teardown")})

	runTeardown := func() map[string]string {
		t.Helper()
		if err := s.runWorktreeTeardownCommands(t.Context(), dir, id); err != nil {
			t.Fatal(*err)
		}
		return readServiceChildEnv(t, dir, "teardown")
	}
	assertPort := func(label string, env map[string]string, want string) {
		t.Helper()
		if port, present := env["BYSPACE_WORKTREE_PORT"]; port != want || present != (want != "") {
			t.Fatalf("%s BYSPACE_WORKTREE_PORT=(%q, %t), want %q", label, port, present, want)
		}
		for _, name := range []string{"BYSPACE_PORT", "BYSPACE_URL", "BYSPACE_SERVICE_SIBLING_PORT", "BYSPACE_SERVICE_SIBLING_URL"} {
			if value, present := env[name]; present {
				t.Fatalf("%s inherited %s=%q", label, name, value)
			}
		}
	}

	assertPort("teardown before setup", runTeardown(), "")
	s.runWorkspaceSetup(id, dir, "", []string{serviceEnvironmentCommand("setup")})
	setup := readServiceChildEnv(t, dir, "setup")
	port := setup["BYSPACE_WORKTREE_PORT"]
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 || port == "9999" {
		t.Fatalf("setup must receive an allocated worktree port, got %q", port)
	}
	assertPort("setup", setup, port)
	startTerminal := func(id, cwd string) map[string]string {
		t.Helper()
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		p, err := s.commands().createTerminal(t.Context(), terminalCreateInput{
			WorkspaceID: id, Cwd: cwd, Command: exe,
			Args: []string{"-test.run=^TestWorkspaceServiceEnvironmentChild$", "--", "terminal"},
		})
		if err != nil {
			t.Fatal(err)
		}
		termID := p["id"].(string)
		termServer := s
		t.Cleanup(func() { _ = termServer.commands().killTerminal(termID) })
		return readServiceChildEnv(t, cwd, "terminal")
	}
	terminal := startTerminal(id, dir)
	assertPort("workspace terminal", terminal, port)
	for _, env := range []map[string]string{setup, terminal} {
		if branch, ok := env["BYSPACE_BRANCH_NAME"]; !ok || branch != "" {
			t.Fatalf("detached workspace must export an empty branch, got (%q, %t)", branch, ok)
		}
	}

	sibling := t.TempDir()
	ws := store.WorkspaceRecord{WorkspaceID: "sibling", Cwd: sibling, Kind: "directory"}
	if err := s.store.UpsertWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	assertPort("sibling terminal", startTerminal(ws.WorkspaceID, sibling), "")
	assertPort("teardown after setup", runTeardown(), port)
	if err := os.Remove(filepath.Join(dir, "teardown.env")); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = newIsolatedTestServer(t, s.homeDir)
	assertPort("teardown after restart", runTeardown(), port)
}
