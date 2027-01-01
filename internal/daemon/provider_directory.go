package daemon

import (
	"maps"
	"path/filepath"
	"strings"
)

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

// Never copy arbitrary settings, paths or credentials into shared snapshots.
func directoryValues(cfg result, private bool) result {
	values := result{}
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
		if customDirectory(cfg) == "" {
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
		if !supportedToolSettings(base, cfg) || !private && customDirectory(cfg) != "" {
			continue
		}
		field := result{"key": key, "type": "directory", "label": "Config folder", "description": "Uses the CLI configuration (normally " + def + "). Managed and custom folders use a separate login. Set custom paths on the host desktop."}
		s := result{"fields": []result{field}, "values": directoryValues(cfg, private), "secretStatus": result{}}
		if private {
			dir := toolHome(a.home, id)
			if base == "claude" {
				dir = filepath.Join(dir, ".claude")
			}
			s["managedDirPath"] = dir
		}
		row["instanceSettings"] = s
	}
}
