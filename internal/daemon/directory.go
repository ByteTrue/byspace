package daemon

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ByteTrue/byspace/internal/local"
)

type directoryRequest struct {
	localWorkspaceLookup bool // Set only by the authorized local metadata handler.

	listRows            bool
	Providers           []string
	Since               string
	IncludeBackground   bool
	Background          *bool
	CallerAgentID       string
	BaseRef             string
	CustomName          json.RawMessage
	autoMergedURL       string
	iconSource          avatarSource
	WorktreePath, Scope string
	RepoRoot            string
	workspaceSource
	Repo, CloneProtocol, TargetDirectory string
	Label                                struct{ Name, Color string }
	NewName                              *string
	Color                                string
	Assigned                             bool
	WorkspaceIDs                         []string
	Before                               *struct{ ArchivedAt, WorkspaceID string }
	Force                                bool
	WorkspaceID, ProjectID, Title        string
	Source                               workspaceSource
	Agent, Subscribe                     json.RawMessage
	Metadata, Patch                      metadataObject
	Pinned                               bool
	Sync                                 *struct {
		Generation string
		AfterSeq   int64
	}
	Filter workspaceFilter
	Page   struct {
		Limit  int
		Cursor string
	}
	Sort []workspaceSort

	Type, RequestID, Cwd, Query, ParentPath, Name, MatchMode string
	IncludeFiles                                             bool
	IncludeDirectories                                       *bool
	Limit                                                    int
}

var directoryPermissions = map[string]string{
	"workspace.github.search_repositories.request": "workspace.read",
	"workspace.base_branch.set.request":            "workspace.manage",
	"project.remove.request":                       "workspace.manage",
	"project.rename.request":                       "workspace.manage",
	"project_icon_request":                         "workspace.read", "project.icon.get.request": "workspace.read", "project.icon.set.request": "workspace.manage",
	"paseo_worktree_archive_request":         "workspace.manage",
	"checkout.worktrees.list.request":        "workspace.read",
	"paseo_worktree_list_request":            "workspace.read",
	"create_paseo_worktree_request":          "workspace.manage",
	"project.github.clone.request":           "workspace.manage",
	"workspace.label.list.request":           "workspace.read",
	"workspace.label.assignment.set.request": "workspace.manage",
	"workspace.label.update.request":         "workspace.manage",
	"workspace.label.delete.inspect.request": "workspace.read",
	"workspace.label.delete.request":         "workspace.manage",

	"archive_workspace_request":          "workspace.manage",
	"workspace.archive.list.request":     "workspace.read",
	"workspace.archive.undo.request":     "workspace.manage",
	"workspace.archive.inspect.request":  "workspace.read",
	"workspace.recovery.inspect.request": "workspace.read",
	"workspace.recovery.restore.request": "workspace.manage",

	"workspace.create.request": "workspace.manage", "open_project_request": "workspace.manage", "fetch_workspaces_request": "workspace.read", "fetch_workspace_request": "workspace.read",
	"workspace.pin.set.request": "workspace.manage", "workspace.title.set.request": "workspace.manage", "workspace.metadata.update.request": "workspace.manage",

	"directory_suggestions_request":    "workspace.read",
	"project.add.request":              "workspace.manage",
	"project.list.request":             "workspace.read",
	"project.create_directory.request": "workspace.manage",
}

func (a *access) directoryFrame(p *peer, raw []byte) bool {
	var hdr struct{ Type, RequestID string }
	if json.Unmarshal(raw, &hdr) != nil {
		return false
	}
	if hdr.Type == "workspace.archive.sync.request" || hdr.Type == "agent.archive.sync.request" {
		a.archiveRequest(p, hdr.Type, hdr.RequestID, raw)
		return true
	}
	permission, ok := directoryPermissions[hdr.Type]
	// Project history is available only through the existing private desktop pipe.
	if hdr.Type == "project.suggestions.request" && p.private && p.account == "owner" {
		permission, ok = "workspace.read", true
	}
	if !ok {
		return false
	}
	var r directoryRequest
	var out result
	var err error
	if !a.caller(p).can(permission) {
		err = denied
	} else if json.Unmarshal(raw, &r) != nil || r.RequestID == "" {
		err = errors.New("invalid_request: Invalid request")
	} else {
		if r.Type == "fetch_workspaces_request" && r.IncludeBackground {
			r.Filter.IncludeBackground = true
		}
		if r.Type == "fetch_workspace_request" || r.Type == "open_project_request" {
			r.localWorkspaceLookup = p.localConnection() && p.account == "owner" && a.caller(p).can("workspace.read")
		}
		if r.Type == "project.icon.set.request" {
			var icon struct{ Source avatarSource }
			json.Unmarshal(raw, &icon)
			r.iconSource = icon.Source
		}
		if r.Type == "create_paseo_worktree_request" {
			r.Source = r.workspaceSource
			r.Source.Kind = "worktree"
			r.Source.Cwd = r.Cwd
			r.Source.ProjectID = r.ProjectID
		}
		if r.Type == "project.github.clone.request" {
			out, err = a.cloneProject(p, r)
		} else {
			out, err = a.directory(p, r)
		}
	}
	if err != nil {
		code, msg, found := strings.Cut(err.Error(), ": ")
		if (r.Type == "workspace.create.request" || r.Type == "create_paseo_worktree_request") && r.Source.Kind == "worktree" && found && !strings.ContainsAny(code, " /\\") && err != denied {
			p.emit(strings.TrimSuffix(r.Type, "request")+"response", result{"requestId": hdr.RequestID, "workspace": nil, "error": msg, "errorCode": code, "setupTerminalId": nil})
			return true
		}
		if !found || strings.ContainsAny(code, " /\\") {
			code, msg = "directory_error", "Directory operation failed"
		}
		p.emit("rpc_error", result{"requestId": hdr.RequestID, "requestType": hdr.Type, "code": strings.ToLower(code), "error": msg})
	} else {
		out["requestId"] = r.RequestID
		typ := strings.TrimSuffix(r.Type, "request") + "response"
		p.emit(typ, out)
	}
	return true
}

type directoryTx struct {
	releaseTreePin         func()
	copyAllowed            bool
	projectHead, labelHead int64
	*sql.Tx
	a             *access
	labelEvent    result
	events        []result
	changes       []result
	abortTree     func()
	createdDir    string
	projectFolder os.FileInfo
	disposeID     string
	disposeTree   func() error
	treePath      string
	treeID        string
	generation    string
	head          int64
}

// Called only for the leaf created by this request. Rmdir never removes a file
// or a nonempty directory, even if a writer arrived during registration.
func (d *directoryTx) registrationFailure(path string) result {
	msg := "Failed to register project. Directory retained."
	if current, err := os.Lstat(path); err == nil && current.IsDir() && d.projectFolder != nil && os.SameFile(d.projectFolder, current) && syscall.Rmdir(path) == nil {
		msg = "Failed to register project"
	}
	return result{"error": msg, "errorCode": "registration_failed", "directoryPath": path, "project": nil}
}

func (a *access) directory(p *peer, r directoryRequest) (result, error) {
	if r.Type == "project.suggestions.request" {
		if p == nil || !p.private || p.account != "owner" || !a.caller(p).can("workspace.read") {
			return nil, denied
		}
		return a.localProjectSuggestions(r, time.Now())
	}
	if len(a.cleaningTree) > 0 && directoryPermissions[r.Type] == "workspace.manage" {
		return nil, errors.New("cleanup_in_progress: Wait for worktree cleanup")
	}
	if r.Type == "workspace.github.search_repositories.request" {
		// Checkout-specific grants cannot authorize account-wide discovery.
		if _, err := exec.LookPath("gh"); err != nil {
			return result{"status": "unavailable", "available": false, "reason": "gh_missing", "repositories": []result{}, "error": "GitHub CLI is unavailable"}, nil
		}
		return result{"status": "unauthenticated", "available": false, "repositories": []result{}, "error": "GitHub repository search is not authorized for this host"}, nil
	}
	if r.Type == "directory_suggestions_request" {
		if r.Cwd != "" {
			return a.searchEntries(r), nil
		}
		return suggestions(r), nil
	}
	storageFailure := func(err error) (result, error) {
		var field, msg string
		switch r.Type {
		case "fetch_workspace_request":
			if r.localWorkspaceLookup {
				return nil, errors.New("fetch_workspace_failed: Failed to fetch workspace")
			}
			return nil, err
		case "workspace.title.set.request":
			field, msg = "title", "Failed to set workspace title"
		case "workspace.pin.set.request":
			field, msg = "pinnedAt", "Failed to pin workspace"
		case "workspace.metadata.update.request":
			field, msg = "metadata", "Failed to update workspace metadata"
		default:
			return nil, err
		}
		return result{"workspaceId": r.WorkspaceID, "accepted": false, field: nil, "error": msg}, nil
	}
	tx, err := a.db.Begin()
	if err != nil {
		return storageFailure(err)
	}
	defer tx.Rollback()
	d := directoryTx{Tx: tx, a: a, copyAllowed: p != nil && p.account == "owner" && a.caller(p).can("workspace.read") && a.caller(p).can("workspace.write")}
	if err = tx.QueryRow("SELECT generation,head,project_head,label_head FROM directory_state").Scan(&d.generation, &d.head, &d.projectHead, &d.labelHead); err != nil {
		return storageFailure(err)
	}
	defer func() {
		if d.abortTree != nil {
			d.abortTree()
		}
		if d.createdDir != "" {
			os.Remove(d.createdDir)
		}
	}()
	out, err := d.run(r)
	if err != nil {
		// Return the typed failure without committing a partially registered project.
		if r.Type == "project.create_directory.request" && out["errorCode"] == "registration_failed" {
			return out, nil
		}
		if r.Type == "project.add.request" && out != nil {
			out["error"] = "Failed to add project"
			return out, nil
		}
		return storageFailure(err)
	}
	if r.Type == "paseo_worktree_archive_request" && out["success"] != true {
		return out, nil
	}
	if err = tx.Commit(); err != nil {
		if r.Type == "project.create_directory.request" && d.projectFolder != nil {
			return d.registrationFailure(str(out["directoryPath"])), nil
		}
		return storageFailure(err)
	}
	createdTree := d.abortTree != nil
	d.abortTree = nil
	if d.releaseTreePin != nil {
		d.releaseTreePin()
	}
	d.createdDir = ""
	// Both archive paths commit record-scoped removals. Shared worktrees
	// can contain other active workspaces with independent terminal owners.
	for _, change := range d.changes {
		if change["kind"] == "remove" {
			id := change["id"].(string)
			if cancel := a.setupCancel[id]; cancel != nil {
				cancel()
			}
			a.suspendRuntimes(id)
			a.archiveTerminals(id)
		}
	}
	if d.disposeTree != nil {
		if a.cleaningTree == nil {
			a.cleaningTree = map[string]bool{}
		}
		a.cleaningTree[d.treePath] = true
		err = a.teardown(p, d.treeID, d.treePath)
		delete(a.cleaningTree, d.treePath)
		if err == nil {
			err = d.disposeTree()
		}
		if err != nil {
			out["directoryLeftBehind"] = result{"path": d.treePath, "reason": err.Error()}
		} else {
			out["removedDirectory"] = true
		}
	}
	if d.disposeID != "" {
		if err := removeManagedDirectory(a.home, d.disposeID); err == nil {
			out["removedDirectory"] = true
		} else if !errors.Is(err, os.ErrNotExist) {
			out["directoryLeftBehind"] = result{"path": filepath.Join(a.home, "workspaces", d.disposeID), "reason": err.Error()}
		}
	}
	if p != nil && r.Type == "fetch_workspaces_request" && len(r.Subscribe) > 0 {
		p.subscribe(out, "workspaces")
		if p.workspaceViews == nil {
			p.workspaceViews = make(map[string]*workspaceView)
		}
		view := &workspaceView{filter: r.Filter, visible: map[string]bool{}}
		for _, w := range out["entries"].([]result) {
			view.visible[w["id"].(string)] = true
		}
		p.workspaceViews[out["subscriptionId"].(string)] = view
	}
	if p != nil && r.Type == "workspace.label.list.request" && len(r.Subscribe) > 0 {
		p.subscribe(out, "labels")
	}
	if d.labelEvent != nil {
		for peer := range a.peers {
			if !a.caller(peer).can("workspace.read") {
				continue
			}
			for id, topic := range peer.subscriptions {
				if topic == "labels" {
					payload := maps.Clone(d.labelEvent)
					payload["subscriptionId"] = id
					peer.emit("workspace.label.update", payload)
				}
			}
		}
	}
	if createdTree {
		if w, ok := out["workspace"].(result); ok {
			id, path := str(w["id"]), str(w["workspaceDirectory"])
			a.beginSetup(p, id, path)
			if state := a.lifecycleSnapshot(id, "setup"); state != nil {
				w["setupStatus"] = state["status"]
			}
		}
	}
	if w, ok := out["workspace"].(result); ok {
		a.scriptDescriptor(w)
	}
	if entries, ok := out["entries"].([]result); ok && r.Type == "fetch_workspaces_request" && !r.listRows {
		for _, w := range entries {
			a.scriptDescriptor(w)
		}
	}
	a.publishWorkspaces(d.changes)
	switch r.Type {
	case "archive_workspace_request", "workspace.archive.undo.request", "workspace.recovery.restore.request", "project.remove.request", "project.rename.request", "paseo_worktree_archive_request":
		a.refreshArchiveViews()
	}
	for _, event := range d.events {
		for peer := range a.peers {
			if a.caller(peer).can("workspace.read") {
				peer.emitEvent("project.update", "project.update", event)
			}
		}
	}
	return out, nil
}

func (d *directoryTx) run(r directoryRequest) (result, error) {
	switch r.Type {
	case "workspace.base_branch.set.request":
		return d.setWorkspaceBase(r)
	case "project.remove.request":
		return d.removeProject(r)
	case "project.rename.request":
		return d.renameProject(r)
	case "project_icon_request", "project.icon.get.request", "project.icon.set.request":
		return d.projectIcon(r)
	case "paseo_worktree_archive_request":
		return d.archiveTree(r)
	case "checkout.worktrees.list.request", "paseo_worktree_list_request":
		return d.listTrees(r)
	case "create_paseo_worktree_request":
		return d.createWorkspace(r)
	case "project.list.request":
		after := int64(0)
		sync := result{"generation": d.generation, "headSeq": d.projectHead, "mode": "snapshot", "removals": []result{}}
		if r.Sync != nil && r.Sync.Generation == d.generation && r.Sync.AfterSeq >= 0 && r.Sync.AfterSeq <= d.projectHead {
			after = r.Sync.AfterSeq
			sync["mode"] = "changes"
			removed, err := d.Query("SELECT id,seq FROM project_removals WHERE seq>? ORDER BY seq", after)
			if err != nil {
				return nil, err
			}
			defer removed.Close()
			for removed.Next() {
				var id string
				var seq int64
				if err = removed.Scan(&id, &seq); err != nil {
					return nil, err
				}
				sync["removals"] = append(sync["removals"].([]result), result{"id": id, "seq": seq})
			}
			if err = removed.Err(); err != nil {
				return nil, err
			}
		}
		query := "SELECT descriptor FROM projects WHERE seq>? ORDER BY seq"
		if r.listRows && r.Sync == nil {
			// Registration inserts a row. Renaming updates it in place and advances
			// seq for synchronization, without changing its registration order.
			query = "SELECT descriptor FROM projects WHERE seq>? ORDER BY rowid"
		}
		rows, err := d.Query(query, after)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []json.RawMessage{}
		for rows.Next() {
			var b []byte
			if err = rows.Scan(&b); err != nil {
				return nil, err
			}
			items = append(items, b)
		}
		out := result{"projects": items}
		if r.Sync != nil {
			out["sync"] = sync
		}
		return out, rows.Err()
	case "project.add.request", "project.create_directory.request":
		path := selectedDirectory(r.Cwd)
		out := result{"project": nil, "error": nil, "errorCode": nil}
		if r.Type == "project.create_directory.request" {
			out["directoryPath"] = nil
			parent := selectedDirectory(strings.TrimSpace(r.ParentPath))
			if !filepath.IsLocal(r.Name) || filepath.Base(r.Name) != r.Name || strings.TrimSpace(r.Name) == "" || r.Name != strings.TrimSpace(r.Name) || strings.ContainsRune(r.Name, 0) || r.Name == "." || strings.ContainsAny(r.Name, "/\\:") {
				out["error"], out["errorCode"] = "Invalid folder name", "invalid_name"
				return out, nil
			}
			if info, e := os.Stat(parent); e != nil || !info.IsDir() {
				out["error"], out["errorCode"] = "Parent directory not found", "parent_directory_not_found"
				if errors.Is(e, os.ErrPermission) {
					out["error"], out["errorCode"] = "Permission denied reading parent directory", "permission_denied"
				}
				return out, nil
			}
			path = filepath.Join(parent, r.Name)
			out["directoryPath"] = path
			if err := os.Mkdir(path, 0755); err != nil {
				code := "filesystem_error"
				if errors.Is(err, os.ErrExist) {
					code = "directory_exists"
				} else if errors.Is(err, os.ErrNotExist) {
					code = "parent_directory_not_found"
				} else if errors.Is(err, os.ErrPermission) {
					code = "permission_denied"
				}
				out["error"], out["errorCode"] = err.Error(), code
				return out, nil
			}
			// Only roll back the empty directory created by this request.
			created, statErr := os.Lstat(path)
			var project result
			var e error
			// Windows loads file IDs lazily. Resolve it now, before registering.
			if statErr == nil && created.IsDir() && os.SameFile(created, created) {
				d.projectFolder = created
				project, e = d.project(path)
			} else {
				e = errors.New("new project directory unavailable")
			}
			if e != nil {
				return d.registrationFailure(path), e
			}
			out["project"] = project
			return out, nil
		}
		if !isDir(path) {
			out["error"], out["errorCode"] = "Directory not found: "+path, "directory_not_found"
			return out, nil
		}
		project, err := d.project(path)
		out["project"] = project
		return out, err
	}
	if strings.HasPrefix(r.Type, "workspace.label.") {
		return d.labels(r)
	}
	if strings.HasPrefix(r.Type, "workspace.archive.") || strings.HasPrefix(r.Type, "workspace.recovery.") || r.Type == "archive_workspace_request" {
		return d.archive(r)
	}
	return d.workspace(r)
}

func opaque(prefix string) string {
	var b [8]byte
	rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

func (d *directoryTx) project(path string) (result, error) {
	var data []byte
	err := d.QueryRow("SELECT descriptor FROM projects WHERE root=?", path).Scan(&data)
	if err == nil {
		var p result
		err = json.Unmarshal(data, &p)
		return p, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	id := opaque("prj")
	p := result{"projectId": id, "projectKind": "non_git", "projectDisplayName": filepath.Base(path), "projectRootPath": path, "projectCustomName": nil, "projectKey": fmt.Sprintf("host:%s:%s", d.a.serverID, path)}
	identifyCheckout(p, path)
	d.projectHead++
	p["syncSeq"] = d.projectHead
	if _, err = d.Exec("UPDATE directory_state SET project_head=?", d.projectHead); err != nil {
		return nil, err
	}
	data, err = json.Marshal(p)
	if err != nil {
		return nil, err
	}
	if _, err = d.Exec("INSERT INTO projects VALUES(?,?,?,?)", id, path, d.projectHead, string(data)); err != nil {
		return nil, err
	}
	d.events = append(d.events, result{"kind": "upsert", "project": p, "generation": d.generation, "seq": d.projectHead})
	return p, nil
}

// Resolve an explicitly selected directory before recording its identity.
// Never re-resolve stored workspace roots or paths inside them on access.
func selectedDirectory(raw string) string {
	path := expand(raw)
	if path == "" {
		return ""
	}
	resolved, err := local.SelectedDirectory(path)
	if err != nil {
		return ""
	}
	return resolved
}

func expand(path string) string {
	home, _ := os.UserHomeDir()
	if path == "~" {
		path = home
	} else if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, "~\\") {
		path = filepath.Join(home, path[2:])
	}
	if path == "" {
		return ""
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	return abs
}
func isDir(path string) bool { info, err := os.Stat(path); return err == nil && info.IsDir() }
func suggestions(r directoryRequest) result {
	// Without a workspace, a blank search has no matches. Return before
	// expanding paths or reading the home directory.
	if strings.TrimSpace(r.Query) == "" {
		return result{"directories": []string{}, "entries": []result{}, "error": nil}
	}
	base := expand(r.Cwd)
	if base == "" {
		base, _ = os.UserHomeDir()
	}
	path := r.Query
	if !filepath.IsAbs(path) && !strings.HasPrefix(path, "~") {
		path = filepath.Join(base, path)
	}
	path = expand(path)
	dir, query := filepath.Split(path)
	if r.Query == "~" || strings.HasSuffix(r.Query, "/") || strings.HasSuffix(r.Query, "\\") {
		dir, query = path, ""
	}
	dirs, entries := []string{}, []result{}
	out := result{"directories": dirs, "entries": entries, "error": nil}
	files, err := os.ReadDir(dir)
	if err != nil {
		out["error"] = err.Error()
		return out
	}
	if r.Limit < 1 || r.Limit > 100 {
		r.Limit = 50
	}
	for _, file := range files {
		name := file.Name()
		if strings.HasPrefix(name, ".") && !strings.HasPrefix(query, ".") {
			continue
		}
		if !strings.Contains(strings.ToLower(name), strings.ToLower(query)) {
			continue
		}
		item := filepath.Join(dir, name)
		kind := "file"
		if file.IsDir() || file.Type()&os.ModeSymlink != 0 && isDir(item) {
			if r.IncludeDirectories != nil && !*r.IncludeDirectories {
				continue
			}
			kind = "directory"
			dirs = append(dirs, item)
		} else if !r.IncludeFiles {
			continue
		}
		entries = append(entries, result{"kind": kind, "path": item})
		if len(entries) >= r.Limit {
			break
		}
	}
	out["entries"], out["directories"] = entries, dirs
	return out
}

func (a *access) publishWorkspaces(changes []result) {
	for _, change := range changes {
		for peer := range a.peers {
			if !a.caller(peer).can("workspace.read") {
				continue
			}
			for id, topic := range peer.subscriptions {
				if topic == "workspaces" {
					payload := peer.workspaceViews[id].apply(change)
					if payload == nil {
						continue
					}
					payload["subscriptionId"] = id
					peer.emit("workspace_update", payload)
				}
			}
		}
	}
}
