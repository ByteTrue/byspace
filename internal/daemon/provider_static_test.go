package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/local"
)

func TestManagedCodexStore(t *testing.T) {
	const prefix = "cli_auth_credentials_store = \"file\"\n"
	for _, tc := range []struct{ mode, before, want string }{
		{"managed", "", prefix},
		{"managed", "\ufeff[tools]\r\n", prefix + "[tools]\r\n"},
		{"managed", "  'cli_auth_credentials_store' = \"keyring\"\n", "  'cli_auth_credentials_store' = \"keyring\"\n"},
		{"custom", "[tools]\n", "[tools]\n"},
		{"default", "", ""},
	} {
		dir := privateProfileDir(t)
		path := filepath.Join(dir, "config.toml")
		if tc.before != "" {
			if err := os.WriteFile(path, []byte(tc.before), 0600); err != nil {
				t.Fatal(err)
			}
		}
		cfg := result{"instanceSettings": result{"codexHome": result{"mode": tc.mode}}}
		for range 2 {
			if err := prepareProviderHome("codex", cfg, dir); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if string(got) != tc.want || (tc.want == "" && !os.IsNotExist(err)) {
				t.Fatalf("%s got %q %v", tc.mode, got, err)
			}
		}
	}
}

func TestSharedProviderEntries(t *testing.T) {
	for _, tc := range []struct{ id, key, env, instructions string }{
		{"codex", "codexHome", "CODEX_HOME", "AGENTS.md"},
		{"claude", "configDir", "CLAUDE_CONFIG_DIR", "CLAUDE.md"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			src, home := t.TempDir(), privateProfileDir(t)
			t.Setenv(tc.env, src)
			settings := result{tc.key: result{"mode": "managed"}, "shareStaticConfig": true}
			cfg := result{"instanceSettings": settings}
			a := &access{home: home}
			a.sessions.instances = result{tc.id: cfg}
			row := result{"provider": tc.id}
			a.describeProfileDirectories([]result{row}, true)
			form := object(row["instanceSettings"])
			if !supportedToolSettings(tc.id, cfg) || object(form["values"])["shareStaticConfig"] != true {
				t.Fatal("missing opt-in")
			}
			dir := str(form["managedDirPath"])
			if dir == "" {
				t.Fatal("no managed directory")
			}
			if err := local.Prepare(toolHome(home, tc.id)); err != nil {
				t.Fatal(err)
			}
			if err := local.Prepare(dir); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{filepath.Join(src, "skills"), filepath.Join(src, "commands")} {
				if err := os.MkdirAll(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			for _, file := range []string{filepath.Join(dir, tc.instructions), filepath.Join(src, tc.instructions), filepath.Join(src, "auth.json"), filepath.Join(src, "config.toml"), filepath.Join(src, "settings.json")} {
				if err := os.WriteFile(file, []byte(filepath.Dir(file)), 0600); err != nil {
					t.Fatal(err)
				}
			}
			prepare := func() {
				t.Helper()
				if tc.id == "codex" {
					got, err := a.codexDir("codex")
					if err != nil || got != dir {
						t.Fatal(got, err)
					}
				} else if err := prepareProviderHome("claude", cfg, toolHome(home, "claude")); err != nil {
					t.Fatal(err)
				}
			}
			prepare()
			prepare()
			if b, e := os.ReadFile(filepath.Join(dir, tc.instructions)); e != nil || string(b) != dir {
				t.Fatal("existing instructions changed")
			}
			for _, name := range []string{"auth.json", "config.toml", "settings.json", "rules"} {
				if tc.id == "codex" && name == "config.toml" {
					if data, e := os.ReadFile(filepath.Join(dir, name)); e != nil || string(data) != "cli_auth_credentials_store = \"file\"\n" {
						t.Fatal("unexpected Codex settings")
					}
					continue
				}
				if _, e := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(e) {
					t.Fatal("unexpected entry", name)
				}
			}
			if err := os.WriteFile(filepath.Join(src, "skills", "example"), []byte("live"), 0600); err != nil {
				t.Fatal(err)
			}
			if b, e := os.ReadFile(filepath.Join(dir, "skills", "example")); e != nil || string(b) != "live" {
				t.Fatal("missing live link", e)
			}
			if _, e := os.Stat(filepath.Join(dir, "commands")); (e == nil) != (tc.id == "claude") {
				t.Fatal("wrong command sharing")
			}
			if err := os.Remove(filepath.Join(dir, "skills")); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(dir, "skills"), 0700); err != nil {
				t.Fatal(err)
			}
			settings["shareStaticConfig"] = false
			prepare()
			if fi, err := os.Lstat(filepath.Join(dir, "skills")); err != nil || !fi.IsDir() {
				t.Fatal("user replacement removed")
			}
			if err := os.Remove(filepath.Join(dir, "skills")); err != nil {
				t.Fatal(err)
			}
			settings["shareStaticConfig"] = true
			prepare()
			settings["shareStaticConfig"] = false
			prepare()
			if _, e := os.Lstat(filepath.Join(dir, "skills")); !os.IsNotExist(e) {
				t.Fatal("link remains after opt-out")
			}
			if _, e := os.Stat(filepath.Join(src, "skills", "example")); e != nil {
				t.Fatal("source damaged", e)
			}
		})
	}
}
