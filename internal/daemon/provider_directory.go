package daemon

import (
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// Only a host-issued generation may be retired. Reusing a display ID
// never reopens a removed account, even if an old process still has files open.
func profileGeneration(cfg result) string {
	if key := str(cfg["managedProfileId"]); agentUUID.MatchString(key) {
		return "provider-" + key
	}
	return ""
}

func profileHome(home, id string, cfg result) string {
	if dir := profileGeneration(cfg); dir != "" && !registeredProvider(id) {
		return filepath.Join(home, dir, id)
	}
	return toolHome(home, id)
}

func retireProfiles(home string, dirs []string) error {
	if len(dirs) == 0 {
		return nil
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, dir := range dirs {
		if !strings.HasPrefix(dir, "provider-") || !agentUUID.MatchString(strings.TrimPrefix(dir, "provider-")) {
			return invalid
		}
		if err := root.RemoveAll(dir); err != nil {
			return err
		}
	}
	return nil
}

func validProfilePath(path string) bool {
	return filepath.IsAbs(path) && !strings.HasPrefix(filepath.ToSlash(path), "//") && filepath.Dir(filepath.Clean(path)) != filepath.Clean(path) && !strings.ContainsRune(path, 0)
}

func customDirectory(cfg result) string {
	settings := object(cfg["instanceSettings"])
	for _, key := range []string{"codexHome", "configDir"} {
		if dir := object(settings[key]); dir["mode"] == "custom" {
			return str(dir["path"])
		}
	}
	return ""
}

func profileEndpoint(cfg result) string {
	return strings.TrimSpace(str(object(cfg["instanceSettings"])["baseUrl"]))
}

func validEndpoint(value any) bool {
	s, ok := value.(string)
	if !ok {
		return false
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return true
	}
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && !strings.ContainsAny(s, "?#\\")
}

func privateProfile(cfg result) bool {
	return customDirectory(cfg) != "" || profileEndpoint(cfg) != "" || explicitCredential(cfg)
}

// Never copy arbitrary settings, paths or credentials into shared snapshots.
func directoryValues(cfg result, private bool) result {
	values := result{}
	if private && credentialSource(cfg) != "" {
		values["credentialSource"] = credentialSource(cfg)
	}
	if private && profileEndpoint(cfg) != "" {
		values["baseUrl"] = profileEndpoint(cfg)
	}
	if object(cfg["instanceSettings"])["shareStaticConfig"] == true {
		values["shareStaticConfig"] = true
	}
	for _, key := range []string{"codexHome", "configDir"} {
		dir := object(object(cfg["instanceSettings"])[key])
		switch dir["mode"] {
		case "managed":
			values[key] = result{"mode": "managed"}
		case "custom":
			if private && validProfilePath(str(dir["path"])) {
				values[key] = result{"mode": "custom", "path": dir["path"]}
			}
		}
	}
	return values
}

func (a *access) profileSettingsFor(p *peer) result {
	if !p.private || p.account != "owner" {
		return a.clientSettings
	}
	out := maps.Clone(a.clientSettings)
	rows := maps.Clone(object(out["providers"]))
	for id, v := range rows {
		cfg := object(a.sessions.instances[id])
		if !privateProfile(cfg) {
			continue
		}
		row := maps.Clone(object(v))
		row["instanceSettings"] = directoryValues(cfg, true)
		rows[id] = row
	}
	out["providers"] = rows
	return out
}

func (a *access) describeProfileDirectories(entries []result, private bool) {
	for _, row := range entries {
		id := str(row["provider"])
		base := str(row["extends"])
		if base == "" {
			base = id
		}
		key, def := "codexHome", "~/.codex"
		if base == "claude" {
			key, def = "configDir", "~/.claude"
		} else if base != "codex" {
			continue
		}
		cfg := object(a.sessions.instances[id])
		if !supportedToolSettings(base, cfg) || !private && privateProfile(cfg) {
			continue
		}
		field := result{"key": key, "type": "directory", "label": "Config folder", "description": "Uses the CLI configuration (normally " + def + "). Managed and custom folders use a separate login. Set custom paths on the host desktop."}
		entries := "AGENTS.md, skills and rules"
		if base == "claude" {
			entries = "CLAUDE.md, skills, commands, agents and rules"
		}
		share := result{
			"type": "toggle", "key": "shareStaticConfig", "default": false,
			"label":       "Share instructions and skills",
			"description": "Link " + entries + " from the main CLI profile. Changes are shared. Existing files are kept.",
			"visibleWhen": result{"key": key, "equals": result{"mode": "managed"}},
		}
		fields := []result{field, share}
		status := result{}
		if private {
			fields = append(fields, credentialFields(base)...)
			status = a.profileSecretStatus(id, base, cfg)
			fields = append(fields, result{"type": "text", "key": "baseUrl", "label": "Base URL", "description": "Use a trusted API endpoint for this profile. Leave empty for the CLI default."})
		}
		s := result{"fields": fields, "values": directoryValues(cfg, private), "secretStatus": status}
		if private {
			dir := profileHome(a.home, id, cfg)
			if base == "claude" {
				dir = filepath.Join(dir, ".claude")
			}
			s["managedDirPath"] = dir
		}
		row["instanceSettings"] = s
	}
}
