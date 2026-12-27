package server

import (
	"bufio"
	"bytes"
	"context"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

// Uses #279's actual loopback peer, not an installed provider or a daemon. The
// peer process receives no inherited provider configuration or credentials.
func TestOpenCodeControlPeerAcceptsDaemonOperationalEnvironment(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("controlled HTTP peer requires node")
	}
	path, err := filepath.Abs("../../web/e2e/support/helpers/opencode-control-peer.ts")
	if err != nil {
		t.Fatal(err)
	}
	modulePath := filepath.ToSlash(path)
	if !strings.HasPrefix(modulePath, "/") {
		modulePath = "/" + modulePath
	}
	moduleURL := (&url.URL{Scheme: "file", Path: modulePath}).String()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, node, "--experimental-strip-types", "--input-type=module", "-e", `
const { startOpenCodeControlPeer } = await import(process.argv[1]);
const peer = await startOpenCodeControlPeer();
console.log(peer.url);
for await (const chunk of process.stdin) {}
await peer.close();
`, moduleURL)
	cmd.Env = []string{"NODE_NO_WARNINGS=1"}
	if root := os.Getenv("SYSTEMROOT"); root != "" {
		cmd.Env = append(cmd.Env, "SYSTEMROOT="+root)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		if err := cmd.Wait(); err != nil {
			t.Errorf("controlled HTTP peer failed: %v: %s", err, stderr.String())
		}
	})
	ready := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		if scanner.Scan() {
			ready <- scanner.Text()
			return
		}
		ready <- ""
	}()
	var endpoint string
	select {
	case endpoint = <-ready:
	case <-ctx.Done():
		t.Fatal("controlled HTTP peer did not become ready")
	}
	if !strings.HasPrefix(endpoint, "http://127.0.0.1:") {
		t.Fatalf("unexpected peer endpoint %q", endpoint)
	}

	// The pending #290 change adds these loopback exemptions to daemon cfg.Env.
	// Keep that layer explicit here without merging #290 or changing host settings.
	t.Setenv("NO_PROXY", "")
	t.Setenv("OPENCODE_SERVER_PASSWORD", "")
	srv := &Server{homeDir: t.TempDir(), listenAddr: "127.0.0.1:6778"}
	record := store.AgentRecord{ID: "controlled-agent", Config: &store.AgentConfig{Env: map[string]string{
		"USER": "fixture-user", "GOPATH": "/fixture/go", "HOME": "/fixture/home",
	}}}
	env := srv.agentEnvForConfig(record, "fixture-only-not-a-real-credential", os.Environ(), nil)
	env = setEnv(env, "NO_PROXY", "127.0.0.1,localhost,::1")
	session, err := providers.StartOpenCodeSession(providers.LaunchConfig{Provider: "opencode", Cwd: t.TempDir(), Env: env}, endpoint)
	if err != nil {
		t.Fatalf("external peer rejected daemon operational environment: %v", err)
	}
	defer session.Close()
	if _, err := session.SetModel(ctx, "owned", "native-b"); err != nil {
		t.Fatalf("#279 native control peer model selection: %v", err)
	}
}
