package daemon

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func treeStamp(path string) (string, error) {
	admin, err := localGit(path, "", "rev-parse", "--absolute-git-dir")
	if err != nil || filepath.Base(filepath.Dir(admin)) != "worktrees" {
		return "", errors.New("invalid_worktree: Missing Git registration")
	}
	return filepath.Join(admin, "byspace-owner"), nil
}

func (d *directoryTx) recordTree(root, path string, plan treePlan) error {
	stamp, err := treeStamp(path)
	if err != nil {
		return err
	}
	id := opaque("tree")
	f, err := os.OpenFile(stamp, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(id)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	_, err = d.Exec("INSERT INTO managed_trees VALUES(?,?,?,?,?) ON CONFLICT(path) DO UPDATE SET stamp=excluded.stamp,branch=excluded.branch,head=excluded.head", path, root, id, plan.branch, plan.commit)
	return err
}

func (d *directoryTx) ownsTree(path string) bool {
	return hasTreeStamp(d.Tx, path)
}
func hasTreeStamp(db interface{ QueryRow(string, ...any) *sql.Row }, path string) bool {
	var token string
	if db.QueryRow("SELECT stamp FROM managed_trees WHERE path=?", path).Scan(&token) != nil {
		return false
	}
	name, err := treeStamp(path)
	if err != nil {
		return false
	}
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(token)) {
		return false
	}
	data, err := os.ReadFile(name)
	return err == nil && string(data) == token
}

type treeEntry struct{ path, branch, head string }

func registeredTrees(root string) ([]treeEntry, error) {
	data, err := localGit(root, "", "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	var trees []treeEntry
	for block := range strings.SplitSeq(data, "\x00\x00") {
		var tree treeEntry
		for line := range strings.SplitSeq(block, "\x00") {
			k, v, _ := strings.Cut(line, " ")
			switch k {
			case "worktree":
				tree.path = filepath.Clean(v)
			case "branch":
				tree.branch = strings.TrimPrefix(v, "refs/heads/")
			case "HEAD":
				tree.head = v
			}
		}
		if tree.path != "" {
			trees = append(trees, tree)
		}
	}
	return trees, nil
}

func (d *directoryTx) listTrees(r directoryRequest) (result, error) {
	cwd := r.Cwd
	if cwd == "" {
		cwd = r.RepoRoot
	}
	list := []result{}
	out := result{"cwd": cwd, "worktrees": list, "error": nil}
	root, err := repository(expand(cwd))
	if err != nil || cwd == "" {
		out["error"] = result{"code": "NOT_GIT_REPO", "message": "Git checkout required"}
		return out, nil
	}
	trees, err := registeredTrees(root)
	if err != nil {
		return nil, err
	}
	for _, tree := range trees {
		info, err := os.Lstat(tree.path)
		if err != nil || !info.IsDir() {
			continue
		}
		item := result{"path": tree.path, "createdAt": info.ModTime().UTC().Format(time.RFC3339Nano), "branchName": nullable(tree.branch), "head": nullable(tree.head), "containsCwd": tree.path == root}
		if r.Type == "paseo_worktree_list_request" {
			if !d.ownsTree(tree.path) {
				continue
			}
			item["worktreePath"] = tree.path
		}
		list = append(list, item)
	}
	out["worktrees"] = list
	return out, nil
}

// A linked checkout keeps the selected project's identity. Never adopt an
// arbitrary directory just because the caller supplied a project ID.
func (d *directoryTx) checkoutProject(path, id string, w result) (result, error) {
	root, e := repository(path)
	if e != nil {
		return d.project(path)
	}
	trees, e := registeredTrees(root)
	if e != nil || len(trees) == 0 {
		return d.project(path)
	}
	for i, tree := range trees {
		if tree.path != root {
			continue
		}
		w["branch"] = nullable(tree.branch)
		w["gitRuntime"] = result{"currentBranch": nullable(tree.branch), "isPaseoOwnedWorktree": d.ownsTree(root)}
		if i == 0 {
			break
		}
		w["workspaceKind"] = "worktree"
		rel, _ := filepath.Rel(root, path)
		source := filepath.Join(trees[0].path, rel)
		if id != "" {
			var project string
			if d.QueryRow("SELECT root FROM projects WHERE id=?", id).Scan(&project) != nil {
				return nil, errors.New("project_not_found: Project not found")
			}
			for _, entry := range trees {
				if filepath.Join(entry.path, rel) == project {
					return d.project(project)
				}
			}
			return nil, errors.New("project_mismatch: Project root mismatch")
		}
		if isDir(source) {
			return d.project(source)
		}
	}
	return d.project(path)
}
