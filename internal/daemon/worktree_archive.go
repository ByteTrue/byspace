package daemon

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
)

func (d *directoryTx) lastTreeReference(w result) (string, error) {
	root, err := repository(w["workspaceDirectory"].(string))
	if err != nil || !d.ownsTree(root) {
		return "", nil
	}
	rows, err := d.Query("SELECT cwd FROM workspaces WHERE id<>? AND archived IS NULL", w["id"])
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var dir string
		if err = rows.Scan(&dir); err != nil {
			return "", err
		}
		if actual, e := filepath.EvalSymlinks(dir); e == nil {
			dir = actual
		}
		if rel, e := filepath.Rel(root, dir); e == nil && filepath.IsLocal(rel) {
			return "", nil
		}
	}
	return root, rows.Err()
}

func (d *directoryTx) treeWarnings(w result) ([]result, error) {
	warnings := []result{}
	root, err := d.lastTreeReference(w)
	if err != nil || root == "" {
		return warnings, err
	}
	status, err := localGit(root, "", "status", "--porcelain", "--ignored=matching", "--ignore-submodules=all", "-z")
	if err != nil {
		return nil, errors.New("worktree_status: Cannot check uncommitted changes")
	}
	if status != "" {
		warnings = append(warnings, result{"code": "worktree.uncommitted_changes", "message": "This worktree contains local changes. Removing the directory will discard them."})
	}
	return warnings, nil
}

func (d *directoryTx) prepareTreeRemoval(w result, force bool) error {
	path, err := d.lastTreeReference(w)
	if err != nil || path == "" {
		return err
	}
	var source, stamp string
	if err = d.QueryRow("SELECT source,stamp FROM managed_trees WHERE path=?", path).Scan(&source, &stamp); err != nil {
		return err
	}
	if _, err = repository(source); err != nil {
		return err
	}
	head, err := localGit(path, "", "rev-parse", "--verify", "HEAD")
	if err != nil {
		return err
	}
	branch, err := localGit(path, "", "branch", "--show-current")
	if err != nil {
		return err
	}
	if _, err = d.Exec("UPDATE managed_trees SET branch=?,head=? WHERE path=?", branch, head, path); err != nil {
		return err
	}
	w["branch"] = nullable(branch)
	d.treePath = path
	d.treeID = str(w["id"])
	// Directory RPCs are serialized by access.mu through this post-commit
	// step. An undo queued after it must reopen or reconstruct the checkout.
	d.disposeTree = func() error {
		if !hasTreeStamp(d.a.db, path) {
			return errors.New("Worktree ownership changed")
		}
		// Git drops a detached HEAD and its reflog when removing the tree.
		// Pin it before crossing that boundary. The SQLite SHA alone cannot
		// prevent collection. Never overwrite an existing reference.
		if branch == "" {
			ref := "refs/byspace/archived/" + stamp
			if _, e := localGit(source, "", "update-ref", "--no-deref", ref, head, ""); e != nil {
				return errors.New("Cannot preserve detached commit")
			}
		}
		args := []string{"worktree", "remove"}
		if force {
			args = append(args, "--force")
		}
		_, err := localGit(source, "", append(args, "--", path)...)
		if err != nil && branch == "" && hasTreeStamp(d.a.db, path) {
			localGit(source, "", "update-ref", "--no-deref", "-d", "refs/byspace/archived/"+stamp, head)
		}
		return err
	}
	return nil
}

func (d *directoryTx) recoverTree(w result, restore bool) (string, error) {
	dir := w["workspaceDirectory"].(string)
	var source, stamp string
	var plan treePlan
	for path := dir; path != filepath.Dir(path); path = filepath.Dir(path) {
		err := d.QueryRow("SELECT source,branch,head,stamp FROM managed_trees WHERE path=?", path).Scan(&source, &plan.branch, &plan.commit, &stamp)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return "", err
		}
		if _, err = os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			if d.ownsTree(path) && isDir(dir) {
				return "unarchive", nil
			}
			return "", errors.New("worktree_path: Worktree path already occupied")
		}
		if _, err = repository(source); err != nil {
			return "", err
		}
		if !restore {
			return "restore", nil
		}
		if plan.branch != "" {
			_, err = localGit(source, "", "show-ref", "--verify", "--quiet", "refs/heads/"+plan.branch)
			plan.existing = err == nil
		}
		if err = safeTreeParent(filepath.Dir(path), false); err != nil {
			return "", err
		}
		if err = os.Mkdir(path, 0700); err != nil {
			return "", err
		}
		if err = d.addTree(source, path, plan); err != nil {
			return "", err
		}
		if safeTreeParent(dir, false) != nil {
			return "", errors.New("directory_not_found: Missing project subdirectory")
		}
		w["branch"] = nullable(plan.branch)
		w["gitRuntime"] = result{"currentBranch": nullable(plan.branch), "isPaseoOwnedWorktree": true}
		if plan.branch == "" {
			d.releaseTreePin = func() {
				localGit(source, "", "update-ref", "--no-deref", "-d", "refs/byspace/archived/"+stamp, plan.commit)
			}
		}
		return "restore", d.recordTree(source, path, plan)
	}
	if isDir(dir) {
		return "unarchive", nil
	}
	return "", errors.New("directory_not_found: Missing external checkout")
}

// Older SDKs use a checkout-scoped endpoint. Limit implicit selection to one
// record. Only an explicit worktree scope can archive all records together.
func (d *directoryTx) archiveTree(r directoryRequest) (result, error) {
	failed := result{"success": false, "error": result{"code": "UNKNOWN", "message": "Worktree not found"}}
	path := expand(r.WorktreePath)
	if r.WorkspaceID != "" {
		w, err := d.loadWorkspace(r.WorkspaceID)
		if err != nil || w["workspaceKind"] != "worktree" {
			return failed, nil
		}
		path = w["workspaceDirectory"].(string)
	} else if path == "" && r.RepoRoot != "" && r.BranchName != "" {
		if err := d.QueryRow("SELECT path FROM managed_trees WHERE source=? AND branch=?", expand(r.RepoRoot), r.BranchName).Scan(&path); err != nil {
			return failed, nil
		}
	}
	if path == "" {
		return failed, nil
	}
	ids := []string{r.WorkspaceID}
	if r.WorkspaceID == "" || r.Scope == "worktree" {
		rows, err := d.Query("SELECT id FROM workspaces WHERE cwd=? AND archived IS NULL AND json_extract(descriptor,'$.workspaceKind')='worktree' ORDER BY seq DESC", path)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		ids = nil
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
		if err = rows.Err(); err != nil {
			return nil, err
		}
		if len(ids) == 0 {
			return failed, nil
		}
		if r.Scope != "worktree" {
			ids = ids[:1]
		}
	}
	for _, id := range ids {
		out, err := d.archive(directoryRequest{Type: "archive_workspace_request", WorkspaceID: id, Force: r.Force})
		if err != nil {
			return nil, err
		}
		if out["error"] != nil {
			failed["error"] = result{"code": "NOT_ALLOWED", "message": out["error"]}
			if warnings, ok := out["warnings"]; ok {
				failed["warnings"] = warnings
			}
			return failed, nil
		}
	}
	return result{"success": true, "removedDirectory": false, "error": nil}, nil
}
