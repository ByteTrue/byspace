package server

import (
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/testutil/codexfixture"
)

func TestCodexSetup(t *testing.T) {
	s, _, writer, reader, _ := credentialFixture(t)
	ctx := t.Context()
	view := func() map[string]any {
		c, err := s.configForSession(ctx, reader)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(c["codexSetups"])
		var entries map[string]map[string]any
		if json.Unmarshal(b, &entries) != nil || entries["codex"] == nil {
			t.Fatal("missing native setup")
		}
		return entries["codex"]
	}
	v := view()
	if v["login"] != "codex login" {
		t.Fatal("missing CLI command")
	}
	delete(v, "login")
	v["mode"] = "managed"
	v["source"] = "api_key"
	v["baseUrl"] = "https://example.invalid"
	key := rand.Text()
	v["value"] = key
	raw, _ := json.Marshal(map[string]any{"type": "daemon.config.set.request", "requestId": "setup", "config": map[string]any{}, "providerCredential": v})
	if _, err := s.changeProviderCredential(ctx, reader, raw); err == nil {
		t.Fatal("reader wrote")
	}
	if _, err := s.changeProviderCredential(ctx, writer, raw); err != nil {
		t.Fatal(err)
	}
	saved := view()
	assertCredentialAbsent(t, saved, key)
	if saved["present"] != true || saved["login"] != nil || saved["mode"] != "managed" {
		t.Fatal("wrong committed setup")
	}
	if _, err := s.changeProviderCredential(ctx, writer, raw); err == nil {
		t.Fatal("stale write")
	}
	delete(saved, "managed")
	update := func() []byte {
		b, _ := json.Marshal(map[string]any{"type": "daemon.config.set.request", "requestId": "update", "config": map[string]any{}, "providerCredential": saved})
		return b
	}
	for _, variables := range []map[string]string{{"openai_api_key": "foreign"}, {"Color": "a", "COLOR": "b"}, {"CODEX_HOME": t.TempDir()}, {"PATH": t.TempDir()}} {
		saved["variables"] = variables
		if _, err := s.changeProviderCredential(ctx, writer, update()); err == nil {
			t.Fatal("accepted conflicting names")
		}
	}
	saved["variables"] = map[string]string{"COLOR": "blue"}
	saved["serverId"] = "other"
	if _, err := s.changeProviderCredential(ctx, writer, update()); err == nil {
		t.Fatal("wrong Host")
	}
	saved["serverId"] = s.serverID
	captured := withRequestSessionContext(ctx, s.sessionContextForSink(writer))
	s.SetSinkPermissions(writer, []string{"daemon.read"})
	if _, err := s.changeProviderCredential(captured, writer, update()); err == nil {
		t.Fatal("revoked writer")
	}
	if view()["revision"] != saved["revision"] {
		t.Fatal("rejected changes altered setup")
	}

}

func TestCodexSetupNextLaunch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable fixture")
	}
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

func TestCodexSetupRejectsOrdinarySecrets(t *testing.T) {
	s, _, _, reader, _ := credentialFixture(t)
	value := rand.Text()
	patch := map[string]any{"providers": map[string]any{"peer-codex": map[string]any{"extends": "codex", "env": map[string]any{"OpenAI_API_KEY": value}}}}
	if !s.protectedProviderPatch(patch) {
		t.Fatal("ordinary patch accepted protected key")
	}
	if err := s.store.SaveDaemonConfig(patch); err != nil {
		t.Fatal(err)
	}
	view, err := s.configForSession(t.Context(), reader)
	if err != nil {
		t.Fatal(err)
	}
	assertCredentialAbsent(t, view, value)
}
