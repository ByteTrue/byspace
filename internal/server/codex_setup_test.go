package server

import (
	"crypto/rand"
	"encoding/json"
	"testing"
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
