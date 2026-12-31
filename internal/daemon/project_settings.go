package daemon

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
)

// Compare only the setup values at the registered project path. The index
// can contain staged changes, so the baseline must be HEAD, not the index.
func setupChanged(root string, current result) bool {
	if _, err := repository(root); err != nil {
		return false
	}
	var committed scriptConfig
	head, err := localGit(root, "", "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		if gitValue(root, "symbolic-ref", "--quiet", "HEAD") == "" {
			return false
		}
	} else {
		entry, e := localGit(root, "", "ls-tree", "-l", "-z", head, "--", ":(literal)byspace.json")
		if e != nil {
			return false
		}
		if entry != "" {
			meta, name, _ := strings.Cut(entry, "\t")
			fields := strings.Fields(meta)
			if name != "byspace.json\x00" || len(fields) != 4 || fields[1] != "blob" || (fields[0] != "100644" && fields[0] != "100755") {
				return false
			}
			size, e := strconv.ParseInt(fields[3], 10, 64)
			if e != nil || size > 1<<20 {
				return false
			}
			data, e := localGit(root, "", "cat-file", "blob", fields[2])
			if e != nil || json.Unmarshal([]byte(data), &committed.raw) != nil || !validProjectSettings(committed.raw) {
				return false
			}
		}
	}
	return !slices.Equal(lifecycleCommands(scriptConfig{raw: current}, "setup"), lifecycleCommands(committed, "setup"))
}

func validProjectSettings(cfg result) bool {
	if cfg == nil {
		return false
	}
	if raw, ok := cfg["scripts"]; ok {
		scripts, ok := raw.(result)
		if !ok {
			return false
		}
		for _, script := range scripts {
			if _, ok := script.(result); !ok {
				return false
			}
		}
	}
	raw, ok := cfg["worktree"]
	if !ok {
		return true
	}
	tree, ok := raw.(result)
	if !ok {
		return false
	}
	for _, k := range []string{"setup", "teardown"} {
		if v, ok := tree[k]; ok {
			switch commands := v.(type) {
			case string:
			case []any:
				for _, cmd := range commands {
					if _, ok := cmd.(string); !ok {
						return false
					}
				}
			default:
				return false
			}
		}
	}
	if raw, exists := tree["servicePorts"]; exists {
		ports, ok := raw.(result)
		if !ok {
			return false
		}
		script, hasScript := ports["portScript"]
		span, hasRange := ports["range"]
		if !hasScript && !hasRange || hasScript && strings.TrimSpace(str(script)) == "" {
			return false
		}
		if hasRange {
			lo, hi, _ := strings.Cut(strings.TrimSpace(str(span)), "-")
			a, e1 := strconv.ParseUint(lo, 10, 16)
			b, e2 := strconv.ParseUint(hi, 10, 16)
			if len(lo) > 5 || len(hi) > 5 || e1 != nil || e2 != nil || a == 0 || a > b {
				return false
			}
		}
	}
	return true
}

// The session lock serializes client writes. Keep both revision checks and
// the atomic replacement relative to the same registered directory handle.
func saveProjectSettings(r scriptRequest, out result) {
	out["error"] = result{"code": "invalid_project_config"}
	var config result
	var expected *struct {
		MtimeMs *float64
		Size    *int64
	}
	if json.Unmarshal(r.Config, &config) != nil || !validProjectSettings(config) || json.Unmarshal(r.ExpectedRevision, &expected) != nil || expected != nil && (expected.Size == nil || expected.MtimeMs == nil) {
		return
	}
	b, err := json.MarshalIndent(config, "", "  ")
	b = append(b, '\n')
	if err != nil || len(b) > 1<<20 || safeTreeParent(r.RepoRoot, false) != nil {
		return
	}
	root, err := os.OpenRoot(r.RepoRoot)
	if err != nil {
		return
	}
	defer root.Close()
	current, err := readScriptsAt(root)
	if err != nil {
		return
	}
	stale := func(cfg scriptConfig) {
		out["error"] = result{"code": "stale_project_config", "currentRevision": cfg.revision}
	}
	if (expected == nil) != (current.revision == nil) || expected != nil && (*expected.Size != current.revision["size"] || *expected.MtimeMs != current.revision["mtimeMs"]) {
		stale(current)
		return
	}
	out["error"] = result{"code": "write_failed"}
	name := opaque(".byspace-tmp")
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer root.Remove(name)
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return
	}
	latest, err := readScriptsAt(root)
	if err != nil {
		return
	}
	if latest.digest != current.digest || latest.revision["mtimeMs"] != current.revision["mtimeMs"] {
		stale(latest)
		return
	}
	if root.Rename(name, "byspace.json") != nil {
		return
	}
	saved, err := readScriptsAt(root)
	if err != nil || saved.revision == nil {
		return
	}
	delete(out, "error")
	out["ok"], out["config"], out["revision"] = true, saved.raw, saved.revision
}
