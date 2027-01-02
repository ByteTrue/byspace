package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSharedProviderEntries(t *testing.T) {
	for _, tc := range []struct{ id, key, env, instructions string }{
		{"codex", "codexHome", "CODEX_HOME", "AGENTS.md"},
		{"claude", "configDir", "CLAUDE_CONFIG_DIR", "CLAUDE.md"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			src, home := t.TempDir(), t.TempDir()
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
			for _, path := range []string{dir, filepath.Join(src, "skills"), filepath.Join(src, "commands")} {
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
