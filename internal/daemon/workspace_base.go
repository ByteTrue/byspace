package daemon

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
)

func (d *directoryTx) setWorkspaceBase(r directoryRequest) (result, error) {
	out := result{"workspaceId": r.WorkspaceID, "accepted": false, "baseRef": nil, "error": "Workspace is unavailable"}
	w, err := d.loadWorkspace(r.WorkspaceID)
	if err != nil {
		return out, nil
	}
	root, err := repository(str(w["workspaceDirectory"]))
	if err != nil || !d.ownsTree(root) {
		out["error"] = "Workspace is not a BySpace worktree"
		return out, nil
	}
	refs, err := localGit(root, "", "for-each-ref", "--format=%(refname)", "refs/heads", "refs/remotes")
	if err != nil || r.BaseRef == "" || strings.HasSuffix(r.BaseRef, "/HEAD") || !slices.Contains(strings.Split(refs, "\n"), r.BaseRef) {
		out["error"] = "Choose an existing branch"
		return out, nil
	}
	// All active workspaces sharing this managed checkout use the same comparison.
	rows, err := d.Query("SELECT descriptor FROM workspaces WHERE archived IS NULL AND (cwd=? OR instr(cwd,?)=1)", root, root+string(filepath.Separator))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var affected []result
	for rows.Next() {
		var b []byte
		var sibling result
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(b, &sibling); err != nil {
			return nil, err
		}
		if dir, e := repository(str(sibling["workspaceDirectory"])); e == nil && dir == root {
			affected = append(affected, sibling)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(affected) == 0 {
		return out, nil
	}
	for _, s := range affected {
		s["baseBranch"] = r.BaseRef
		if err = d.storeWorkspace(s, nil); err != nil {
			return nil, err
		}
	}
	out["accepted"], out["baseRef"], out["error"] = true, r.BaseRef, nil
	return out, nil
}
