package daemon

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// One last successful snapshot per installed CLI instance. Never cache workspace
// catalogs, custom commands, external endpoints, credentials or CLI output.
const catalogSchema = `CREATE TABLE IF NOT EXISTS provider_catalogs(
 provider TEXT PRIMARY KEY, fingerprint BLOB NOT NULL, fetched INTEGER NOT NULL, catalog BLOB NOT NULL);`

type savedCatalog struct {
	Models, Modes []result
	DefaultMode   string
}

func (a *access) catalogFingerprint(id string) []byte {
	tool, cfg, ok := a.resolveTool(id)
	if !ok || tool.id == "hoplite" || tool.id == "acp" || cfg["enabled"] == false || hasProviderOverride(cfg) || isolatedTool(cfg) || privateProfile(cfg) {
		return nil
	}
	path, err := a.toolPath(id, tool, cfg)
	if err != nil || strings.HasPrefix(path, "http://") {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	h := sha256.New()
	if tool.id == "pi" || tool.id == "omp" || tool.id == "claude" {
		h.Write([]byte("efforts-v1\x00"))
	}
	if workspaceCatalog(tool.id) {
		// Older builds could persist a project's models as the global catalog.
		h.Write([]byte("global\x00"))
	}
	fmt.Fprintf(h, "1\x00%s\x00%d\x00%d", path, info.Size(), info.ModTime().UnixNano())
	if tool.id != id {
		fmt.Fprintf(h, "\x00%s\x00%s\x00%s", tool.id, id, profileGeneration(cfg))
	}
	for _, entry := range hostToolEnv(tool.id) {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "TEMP", "TMP", "TMPDIR", "PATH":
			continue
		}
		fmt.Fprintf(h, "\x00%s", entry)
	}
	// Configuration can change in place between launches. Compare file
	// metadata only. Do not open login stores or resolve credential commands.
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	stamp := func(file string) {
		if filepath.IsAbs(file) {
			if s, err := os.Stat(file); err == nil && s.Mode().IsRegular() {
				fmt.Fprintf(h, "\x00%s\x00%d\x00%d", file, s.Size(), s.ModTime().UnixNano())
			}
		}
	}
	switch tool.id {
	case "pi", "omp":
		dir, err := piProfileDir(tool.id, home)
		if err != nil || !filepath.IsAbs(dir) {
			return nil
		}
		stamp(filepath.Join(dir, "models.json"))
		stamp(filepath.Join(dir, "settings.json"))
	case "claude":
		stamp(filepath.Join(cmp.Or(os.Getenv("CLAUDE_CONFIG_DIR"), filepath.Join(home, ".claude")), "settings.json"))
	case "opencode":
		// Inline settings can replace both the connected account and its
		// model list without changing any on-disk configuration.
		if os.Getenv(openCodeInline) != "" {
			return nil
		}
		root := cmp.Or(os.Getenv("XDG_CONFIG_HOME"), filepath.Join(home, ".config"))
		dir := cmp.Or(os.Getenv("OPENCODE_CONFIG_DIR"), filepath.Join(root, "opencode"))
		stamp(os.Getenv("OPENCODE_CONFIG"))
		stamp(filepath.Join(dir, "opencode.json"))
		stamp(filepath.Join(dir, "opencode.jsonc"))
	}
	return h.Sum(nil)
}

func (a *access) forgetToolCatalog(id string) {
	if a.db != nil {
		_, _ = a.db.Exec("DELETE FROM provider_catalogs WHERE provider=?", id)
	}
}

func (a *access) saveToolCatalog(id string, c toolCatalog) {
	if a.db == nil || c.failure != "" || len(c.models) == 0 {
		return
	}
	key := a.catalogFingerprint(id)
	if key == nil {
		return
	}
	raw, err := json.Marshal(savedCatalog{c.models, c.modes, c.mode})
	if err != nil || len(raw) > 4<<20 {
		return
	}
	_, _ = a.db.Exec("INSERT OR REPLACE INTO provider_catalogs VALUES(?,?,?,?)", id, key, time.Now().Unix(), raw)
}

func (a *access) restoreToolCatalogs() {
	// A cache miss never launches a provider or prevents the daemon starting.
	ids := make([]string, 0, len(providerTools)+len(a.sessions.instances))
	for _, tool := range providerTools {
		ids = append(ids, tool.id)
	}
	for id := range a.sessions.instances {
		if !registeredProvider(id) {
			ids = append(ids, id)
		}
	}
	for _, id := range ids {
		var raw []byte
		var fingerprint []byte
		if a.db.QueryRow("SELECT fingerprint,catalog FROM provider_catalogs WHERE provider=? AND fetched>=? AND length(catalog)<=?", id, time.Now().Add(-24*time.Hour).Unix(), 4<<20).Scan(&fingerprint, &raw) != nil {
			continue
		}
		if len(fingerprint) != sha256.Size || !bytes.Equal(fingerprint, a.catalogFingerprint(id)) {
			continue
		}
		var saved savedCatalog
		if json.Unmarshal(raw, &saved) != nil || len(saved.Models) == 0 {
			continue
		}
		if a.sessions.catalogs == nil {
			a.sessions.catalogs = map[string]toolCatalog{}
		}
		a.sessions.catalogs[id] = toolCatalog{models: saved.Models, modes: saved.Modes, mode: saved.DefaultMode}
	}
}
