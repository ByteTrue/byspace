//go:build unix

package server

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/testutil/codexfixture"
)

func TestCodexSetupNextLaunch(t *testing.T) {
	s, _, _, _, _ := credentialFixture(t)
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CODEX_COMMAND", "")
	key := rand.Text()
	peer := codexfixture.New(t, "", nil)
	script := "#!/bin/sh\n" + `case "$*" in *"$OPENAI_API_KEY"*) if [ -n "$OPENAI_API_KEY" ]; then exit 7; fi;; esac
exec`
	for _, arg := range peer.Command {
		script += " '" + strings.ReplaceAll(arg, "'", "'\\''") + "'"
	}
	script += ` "$@"`
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"codex": map[string]any{"enabled": true, "command": []any{filepath.Join(dir, "codex")}}}}); err != nil {
		t.Fatal(err)
	}
	next, _, err := s.store.ReadCodexSetup("codex")
	if err != nil {
		t.Fatal(err)
	}
	next.Source = "api_key"
	next.Mode = "managed"
	source := t.TempDir()
	t.Setenv("CODEX_HOME", source)
	if err := os.WriteFile(filepath.Join(source, "AGENTS.md"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	next.Share = true
	next.BaseURL = "https://example.invalid"
	next.Variables["COLOR"] = "blue"
	if err := s.store.SaveCodexSetup("codex", next, &key, false, func() bool { return true }); err != nil {
		t.Fatal(err)
	}
	_, home, _ := s.store.ReadCodexSetup("codex")
	launch := s.providerLaunchConfig("codex", s.providerConfigFor("codex"), dir)
	launch.Env = append(launch.Env, "CODEX_HOME=/foreign", "CODEX_API_KEY=ambient", "CODEX_ACCESS_TOKEN=ambient", "OPENAI_API_KEY=ambient")
	peer.ExpectEnvironment(t, map[string]any{"CODEX_HOME": home, "OPENAI_API_KEY": key, "CODEX_API_KEY": nil, "CODEX_ACCESS_TOKEN": nil, "OPENAI_BASE_URL": "https://example.invalid", "COLOR": "blue"})
	session, err := s.startCheckedProviderSession(launch, providers.StartProviderSession)
	if err != nil {
		t.Fatal("controlled native launch failed")
	}
	defer session.Close()
	if target, err := os.Readlink(filepath.Join(home, "AGENTS.md")); err != nil || target != filepath.Join(source, "AGENTS.md") {
		t.Fatal("missing shared instructions on launch")
	}
	requests := peer.Requests(t)
	assertCredentialAbsent(t, requests, key)
	for _, req := range requests {
		if req["method"] != "thread/start" {
			continue
		}
		params := req["params"].(map[string]any)
		config := params["config"].(map[string]any)
		defs := config["model_providers"].(map[string]any)
		def := defs["byspace:codex"].(map[string]any)
		if params["modelProvider"] != "byspace:codex" || def["base_url"] != "https://example.invalid/v1" || def["env_key"] != "OPENAI_API_KEY" || def["requires_openai_auth"] != false {
			t.Fatal("incorrect native auth source or endpoint")
		}
		return
	}
	t.Fatal("no thread/start")
}
