package daemon

import (
	"context"
	"encoding/json"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestProfileSecrets(t *testing.T) {
	a, err := openAccess(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Close()
	for _, tc := range []struct{ id, base, source, key, env string }{
		{"codex", "codex", "api_key", "apiKey", "OPENAI_API_KEY"},
		{"claude", "claude", "api_key", "apiKey", "ANTHROPIC_API_KEY"},
		{"claude-test", "claude", "oauth_token", "oauthToken", "CLAUDE_CODE_OAUTH_TOKEN"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			cfg := result{"instanceSettings": result{"credentialSource": tc.source, "baseUrl": "http://127.0.0.1:1/qa/"}}
			if tc.id != tc.base {
				cfg["extends"] = tc.base
				cfg["managedProfileId"] = newAgentID()
			}
			a.sessions.instances = result{tc.id: cfg, "opencode": result{"enabled": false}}
			const marker = "synthetic-fixture-660"
			if !supportedToolSettings(tc.base, cfg) {
				t.Fatal("source unsupported")
			}
			if _, err := a.profileAuth(tc.id, tc.base, cfg); err == nil {
				t.Fatal("missing secret used ambient login")
			}
			for _, peer := range []*peer{{account: "owner"}, {private: true, account: "other"}} {
				if _, err := a.saveProfileSecrets(peer, tc.id, result{tc.key: marker}); err == nil {
					t.Fatal("write not restricted")
				}
			}
			owner := &peer{account: "owner", private: true}
			if _, err := a.saveProfileSecrets(owner, tc.id, result{tc.key: marker, "bogus": marker}); err == nil {
				t.Fatal("unknown field")
			}
			if _, err := a.profileAuth(tc.id, tc.base, cfg); err == nil {
				t.Fatal("partial write")
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			a.sessions.idle = map[string]*idleRuntime{"parked": {agent: result{"provider": tc.id}, cancel: cancel}}
			status, err := a.saveProfileSecrets(owner, tc.id, result{tc.key: marker})
			if ctx.Err() == nil {
				t.Fatal("old CLI retained")
			}
			if runtime.GOOS == "windows" {
				var data []byte
				if err := a.db.QueryRow("SELECT value FROM provider_instance_secrets WHERE instance=? AND field=?", tc.id, tc.key).Scan(&data); err != nil || strings.Contains(string(data), marker) {
					t.Fatal("missing protected storage")
				}
			}
			if err != nil || status[tc.key] != true {
				t.Fatal("write failed", err)
			}
			env, err := a.profileAuth(tc.id, tc.base, cfg)
			if err != nil || !slices.Contains(env, tc.env+"="+marker) {
				t.Fatal("not supplied")
			}
			if tc.base == "codex" {
				spec, err := a.codexLaunch(tc.id)
				args := strings.Join(spec.args, " ")
				if err != nil || !slices.Contains(spec.env, tc.env+"="+marker) || strings.Contains(args, marker) || !strings.Contains(args, "/qa/v1") || !strings.Contains(args, "OPENAI_API_KEY") {
					t.Fatal("Codex launch", err)
				}
			}
			row := result{"provider": tc.id, "extends": tc.base}
			a.describeProfileDirectories([]result{row}, true)
			if object(object(row["instanceSettings"])["secretStatus"])[tc.key] != true {
				t.Fatal("no status")
			}
			data, _ := json.Marshal([]result{row, a.providerSettings(), cfg, status})
			if strings.Contains(string(data), marker) {
				t.Fatal("value exposed")
			}
			if tc.id != tc.base {
				saved := cfg["managedProfileId"]
				cfg["managedProfileId"] = newAgentID()
				if _, err := a.profileAuth(tc.id, tc.base, cfg); err == nil {
					t.Fatal("secret reused by replacement")
				}
				cfg["managedProfileId"] = saved
			}
			status, err = a.saveProfileSecrets(owner, tc.id, result{tc.key: nil})
			if err != nil || status[tc.key] != false {
				t.Fatal("clear failed")
			}
			if _, err := a.profileAuth(tc.id, tc.base, cfg); err == nil {
				t.Fatal("clear ineffective")
			}
			for _, entry := range a.instanceEntries(result{"provider": "codex", "status": "ready"}, "") {
				if entry["provider"] == tc.id && !strings.Contains(str(entry["error"]), "credential") {
					t.Fatal("missing credential not explained", entry["error"])
				}
			}
		})
	}
}
