package daemon

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

type scriptRequest struct {
	Type, RequestID, WorkspaceID, RepoRoot, ScriptName, ProviderID string
	Config, ExpectedRevision                                       json.RawMessage
}
type scriptConfig struct {
	raw      result
	revision result
	digest   string
	scripts  map[string]result
}

var badProject = errors.New("invalid_project_config")

func readScripts(path string) (scriptConfig, error) {
	cfg := scriptConfig{scripts: map[string]result{}}
	if safeTreeParent(path, false) != nil {
		return cfg, badProject
	}
	root, e := os.OpenRoot(path)
	if e != nil {
		return cfg, badProject
	}
	defer root.Close()
	return readScriptsAt(root)
}

func readScriptsAt(root *os.Root) (scriptConfig, error) {
	cfg := scriptConfig{scripts: map[string]result{}}
	const file = "byspace.json"
	st, e := root.Lstat(file)
	if errors.Is(e, os.ErrNotExist) {
		return cfg, nil
	}
	if e != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 {
		return cfg, badProject
	}
	f, e := root.Open(file)
	if e != nil {
		return cfg, badProject
	}
	defer f.Close()
	actual, e := f.Stat()
	if e != nil || !os.SameFile(st, actual) {
		return cfg, badProject
	}
	b, e := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if e != nil || int64(len(b)) != st.Size() || json.Unmarshal(b, &cfg.raw) != nil || cfg.raw == nil {
		return cfg, badProject
	}
	cfg.digest = fmt.Sprintf("%x", sha256.Sum256(b))
	cfg.revision = result{"mtimeMs": float64(st.ModTime().UnixNano()) / 1e6, "size": st.Size()}
	if raw, exists := cfg.raw["scripts"]; exists {
		entries, ok := raw.(result)
		if !ok {
			return cfg, badProject
		}
		for name, v := range entries {
			entry, ok := v.(result)
			if !ok {
				return cfg, badProject
			}
			cmd, _ := entry["command"].(string)
			if strings.TrimSpace(cmd) != "" && name != "" {
				cfg.scripts[name] = entry
			}
		}
	}
	return cfg, nil
}
func (cfg scriptConfig) rows() []result {
	rows := []result{}
	for name, s := range cfg.scripts {
		row := result{"scriptName": name, "type": "script", "hostname": name, "lifecycle": "stopped", "health": nil, "port": nil, "terminalId": nil, "exitCode": nil}
		if s["type"] == "service" {
			row["type"] = "service"
			if n, ok := s["port"].(float64); ok && n >= 1 && n <= 65535 && float64(int(n)) == n {
				row["port"] = int(n)
			}
		}
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(x, y result) int { return strings.Compare(x["scriptName"].(string), y["scriptName"].(string)) })
	return rows
}
func (a *access) scriptFrame(p *peer, b []byte) bool {
	var r scriptRequest
	if json.Unmarshal(b, &r) != nil {
		return false
	}
	write := false
	switch r.Type {
	case "write_project_config_request", "workspace.script.tunnel.open.request", "workspace.script.tunnel.close.request", "workspace.setup.run.request", "workspace.script.start.request", "workspace.script.stop.request", "start_workspace_script_request":
		write = true
	case "tunnel.providers.list.request", "workspace_setup_status_request", "workspace.setup.subscribe.request", "workspace.script.list.request", "read_project_config_request":
	default:
		return false
	}
	if write && (p.account != "owner" || !a.caller(p).can("workspace.write")) || !a.caller(p).can("workspace.read") || r.RequestID == "" {
		p.emit("rpc_error", result{"requestId": r.RequestID, "requestType": r.Type, "code": "permission_denied", "error": denied.Error()})
		return true
	}
	if r.Type == "tunnel.providers.list.request" || strings.HasPrefix(r.Type, "workspace.script.tunnel.") {
		a.serviceFrame(p, r)
		return true
	}
	if strings.HasPrefix(r.Type, "workspace.setup.") || r.Type == "workspace_setup_status_request" {
		a.setupFrame(p, r)
		return true
	}
	if r.Type == "read_project_config_request" || r.Type == "write_project_config_request" {
		out := result{"requestId": r.RequestID, "repoRoot": r.RepoRoot, "ok": false}
		var ok bool
		if a.db.QueryRow("SELECT EXISTS(SELECT 1 FROM projects WHERE root=? UNION SELECT 1 FROM workspaces WHERE cwd=? AND archived IS NULL)", r.RepoRoot, r.RepoRoot).Scan(&ok) != nil || !ok {
			out["error"] = result{"code": "project_not_found"}
		} else if write {
			saveProjectSettings(r, out)
		} else if cfg, e := readScripts(r.RepoRoot); e != nil {
			out["error"] = result{"code": "invalid_project_config"}
		} else {
			out["config"], out["revision"], out["ok"] = cfg.raw, cfg.revision, true
		}
		if out["ok"] == true {
			out["hasUncommittedWorktreeSetupChanges"] = setupChanged(r.RepoRoot, object(out["config"]))
		}
		p.emit(strings.TrimSuffix(r.Type, "request")+"response", out)
		return true
	}
	a.scriptReply(p, r)
	return true
}

func (a *access) scriptDescriptor(w result) {
	id := str(w["id"])
	if state := a.lifecycleSnapshot(id, "setup"); state != nil {
		w["setupStatus"] = state["status"]
	}
	if cfg, e := readScripts(str(w["workspaceDirectory"])); e == nil {
		w["scripts"] = a.scriptRows(id, cfg)
	}
}
