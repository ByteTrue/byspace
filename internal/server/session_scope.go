package server

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/schedule"
	"github.com/ByteTrue/byspace/internal/store"
)

// scopeChecker evaluates a session's access scope against resources. It snapshots the project
// and workspace tables once so a request or broadcast that touches several resources does not
// re-read the store for each one.
type scopeChecker struct {
	server     *Server
	scope      *sessionAccessScope
	projects   []store.ProjectRecord
	workspaces []store.WorkspaceRecord
}

func (s *Server) sinkScope(sink frameSink) *sessionAccessScope {
	snapshot := s.sessionContextForSink(sink)
	return snapshot.Principal().Scope()
}

func (s *Server) sinkScopeForRequest(ctx context.Context, sink frameSink) *sessionAccessScope {
	snapshot := s.requestSessionContext(ctx, sink)
	return snapshot.Principal().Scope()
}

func (s *Server) newScopeChecker(scope *sessionAccessScope) *scopeChecker {
	if scope == nil {
		return nil
	}
	projects, _ := s.store.ListProjects()
	workspaces, _ := s.store.ListWorkspaces()
	return &scopeChecker{server: s, scope: scope, projects: projects, workspaces: workspaces}
}

func (s *Server) scopeCheckerForSink(sink frameSink) *scopeChecker {
	return s.newScopeChecker(s.sinkScope(sink))
}

func (s *Server) scopeCheckerForRequest(ctx context.Context, sink frameSink) *scopeChecker {
	return s.newScopeChecker(s.sinkScopeForRequest(ctx, sink))
}

func (c *scopeChecker) allowsProject(id string) bool {
	if id == "" {
		return true
	}
	if c.scope.ProjectIDs != nil && !accessContainsString(c.scope.ProjectIDs, id) {
		return false
	}
	var root string
	for _, project := range c.projects {
		if project.ProjectID == id {
			root = project.RootPath
			break
		}
	}
	if root == "" {
		return c.scope.WorkspaceIDs == nil && c.scope.PathPrefixes == nil
	}
	if c.scope.PathPrefixes != nil && !pathAllowedByPrefixes(c.scope.PathPrefixes, root) {
		return false
	}
	if c.scope.WorkspaceIDs != nil {
		for _, ws := range c.workspaces {
			if ws.ProjectID == id && accessContainsString(c.scope.WorkspaceIDs, ws.WorkspaceID) {
				return true
			}
		}
		return false
	}
	return true
}

func (c *scopeChecker) allowsWorkspace(id string) bool {
	if id == "" {
		return true
	}
	if c.scope.WorkspaceIDs != nil && !accessContainsString(c.scope.WorkspaceIDs, id) {
		return false
	}
	for _, workspace := range c.workspaces {
		if workspace.WorkspaceID != id {
			continue
		}
		if c.scope.ProjectIDs != nil && !accessContainsString(c.scope.ProjectIDs, workspace.ProjectID) {
			return false
		}
		if c.scope.PathPrefixes != nil && !pathAllowedByPrefixes(c.scope.PathPrefixes, workspace.Cwd) {
			return false
		}
		return true
	}
	return false
}

// allowsWorkspaceFields evaluates a workspace descriptor without requiring it to be in the
// preloaded workspace table (new or removed descriptors still carry their facts).
func (c *scopeChecker) allowsWorkspaceFields(id, projectID, cwd string) bool {
	if id == "" {
		return false
	}
	if c.scope.WorkspaceIDs != nil && !accessContainsString(c.scope.WorkspaceIDs, id) {
		return false
	}
	if c.scope.ProjectIDs != nil {
		if projectID == "" || !accessContainsString(c.scope.ProjectIDs, projectID) {
			return false
		}
	}
	if c.scope.PathPrefixes != nil {
		if strings.TrimSpace(cwd) == "" || !pathAllowedByPrefixes(c.scope.PathPrefixes, normalizeAccessScopePath(cwd)) {
			return false
		}
	}
	return true
}

func (c *scopeChecker) allowsProjectFields(id, root string) bool {
	if id == "" {
		return false
	}
	if c.scope.ProjectIDs != nil && !accessContainsString(c.scope.ProjectIDs, id) {
		return false
	}
	if c.scope.PathPrefixes != nil {
		if strings.TrimSpace(root) == "" || !pathAllowedByPrefixes(c.scope.PathPrefixes, normalizeAccessScopePath(root)) {
			return false
		}
	}
	if c.scope.WorkspaceIDs != nil {
		for _, ws := range c.workspaces {
			if ws.ProjectID == id && accessContainsString(c.scope.WorkspaceIDs, ws.WorkspaceID) {
				return true
			}
		}
		return false
	}
	return true
}

func (c *scopeChecker) allowsPath(candidate string) bool {
	if candidate == "" {
		return true
	}
	cleaned := normalizeAccessScopePath(candidate)
	if cleaned == "" {
		return false
	}
	if c.scope.PathPrefixes != nil && !pathAllowedByPrefixes(c.scope.PathPrefixes, cleaned) {
		return false
	}
	if c.scope.WorkspaceIDs != nil || c.scope.ProjectIDs != nil {
		allowed := false
		for _, ws := range c.workspaces {
			root := normalizeAccessScopePath(ws.Cwd)
			if !pathutil.IsWithin(root, cleaned) {
				continue
			}
			if c.scope.WorkspaceIDs != nil && !accessContainsString(c.scope.WorkspaceIDs, ws.WorkspaceID) {
				continue
			}
			if c.scope.ProjectIDs != nil && !accessContainsString(c.scope.ProjectIDs, ws.ProjectID) {
				continue
			}
			allowed = true
			break
		}
		if !allowed && c.scope.WorkspaceIDs == nil && c.scope.ProjectIDs != nil {
			for _, project := range c.projects {
				if !accessContainsString(c.scope.ProjectIDs, project.ProjectID) {
					continue
				}
				if pathutil.IsWithin(normalizeAccessScopePath(project.RootPath), cleaned) {
					allowed = true
					break
				}
			}
		}
		if !allowed {
			return false
		}
	}
	return true
}

func (c *scopeChecker) allowsWorkspaceLocation(workspaceID, cwd string) bool {
	if strings.TrimSpace(workspaceID) == "" && strings.TrimSpace(cwd) == "" {
		return false
	}
	if workspaceID != "" && !c.allowsWorkspace(workspaceID) {
		return false
	}
	if cwd != "" && !c.allowsPath(cwd) {
		return false
	}
	return true
}

func (c *scopeChecker) allowsAgentRecord(rec store.AgentRecord) bool {
	return rec.ID != "" && c.allowsAgentLocation(rec.WorkspaceID, rec.Cwd)
}

func (c *scopeChecker) allowsAgentLocation(workspaceID, cwd string) bool {
	// An agent's directory can be shared and cannot stand in for a workspace grant.
	if c.scope.WorkspaceIDs != nil && workspaceID == "" {
		return false
	}
	return c.allowsWorkspaceLocation(workspaceID, cwd)
}

func (c *scopeChecker) allowsAgent(id string) bool {
	if id == "" {
		return false
	}
	rec, err := c.server.store.GetAgent(id)
	if err != nil || rec == nil || rec.ID == "" {
		return false
	}
	return c.allowsAgentRecord(*rec)
}

func (c *scopeChecker) allowsAgentFields(id, workspaceID, cwd string) bool {
	if id == "" {
		return false
	}
	if rec, err := c.server.store.GetAgent(id); err == nil && rec != nil && rec.ID != "" {
		return c.allowsAgentRecord(*rec)
	}
	return c.allowsAgentLocation(workspaceID, cwd)
}

func (c *scopeChecker) allowsTerminalFields(id, workspaceID, cwd string) bool {
	if workspaceID == "" && cwd == "" && id != "" {
		c.server.mu.Lock()
		for _, term := range c.server.terminals {
			if term != nil && term.ID == id {
				workspaceID, cwd = term.WorkspaceID, term.Cwd
				break
			}
		}
		c.server.mu.Unlock()
	}
	return c.allowsWorkspaceLocation(workspaceID, cwd)
}

func (c *scopeChecker) allowsTerminal(id string) bool {
	if id == "" {
		return false
	}
	c.server.mu.Lock()
	found := false
	var workspaceID, cwd string
	for _, term := range c.server.terminals {
		if term != nil && term.ID == id {
			found = true
			workspaceID, cwd = term.WorkspaceID, term.Cwd
			break
		}
	}
	c.server.mu.Unlock()
	if !found {
		return false
	}
	return c.allowsWorkspaceLocation(workspaceID, cwd)
}

// A local schedule is addressed by path, but its runs can belong to
// different Workspaces. Filter the response without editing the run ledger.
func (c *scopeChecker) visibleScheduleRuns(runs []schedule.Run) []schedule.Run {
	if c == nil {
		return runs
	}
	visible := make([]schedule.Run, 0, len(runs))
	for _, run := range runs {
		outsideScope := run.WorkspaceID != nil && !c.allowsWorkspace(*run.WorkspaceID)
		if outsideScope {
			continue
		}
		visible = append(visible, run)
	}
	return visible
}

func (c *scopeChecker) allowsScheduleTarget(target schedule.Target) bool {
	switch target.Type {
	case "agent", "self":
		return target.AgentID != "" && c.allowsAgent(target.AgentID)
	case "new-agent":
		if target.Config == nil {
			return false
		}
		cwd := strings.TrimSpace(target.Config.Cwd)
		return cwd != "" && c.allowsPath(cwd)
	default:
		return false
	}
}

func scopeFieldString(fields map[string]any, key string) string {
	value, _ := fields[key].(string)
	return strings.TrimSpace(value)
}

// resolveScopePath resolves candidate relative to base using the same tilde/absolute rules as the
// handlers, so a scope check sees the path the operation will actually touch.
func resolveScopePath(base, candidate string) string {
	expanded := pathutil.ExpandTilde(strings.TrimSpace(candidate))
	if expanded == "" {
		return ""
	}
	if filepath.IsAbs(expanded) {
		return expanded
	}
	if strings.TrimSpace(base) != "" {
		return filepath.Join(pathutil.ExpandTilde(strings.TrimSpace(base)), expanded)
	}
	return expanded
}

func (s *Server) sinkScopeAllows(sink frameSink, msgType string, raw json.RawMessage) (bool, string) {
	return s.scopeAllowsChecker(s.scopeCheckerForSink(sink), msgType, raw)
}

func (s *Server) sinkScopeAllowsForRequest(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) (bool, string) {
	return s.scopeAllowsChecker(s.scopeCheckerForRequest(ctx, sink), msgType, raw)
}

func (s *Server) scopeAllowsChecker(checker *scopeChecker, msgType string, raw json.RawMessage) (bool, string) {
	if checker == nil {
		return true, ""
	}
	if scopeMessageUnrestricted(msgType) {
		return true, ""
	}
	return checker.requestAllowed(msgType, raw)
}

func (c *scopeChecker) requestAllowed(msgType string, raw json.RawMessage) (bool, string) {
	switch msgType {
	case "file.upload.request", "hosts.route.open.request", "network.tunnel.create_ticket.request":
		return false, "Operation is not allowed under a scoped session"
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return false, "Invalid request under a scoped session"
	}
	if msgType == "connection_heartbeat" {
		if value := scopeFieldString(fields, "focusedAgentId"); value != "" && !c.allowsAgent(value) {
			return false, "Agent " + value + " is outside session scope"
		}
		if value := scopeFieldString(fields, "focusedTerminalId"); value != "" && !c.allowsTerminal(value) {
			return false, "Terminal " + value + " is outside session scope"
		}
		return true, ""
	}
	if allowed, reason, handled := c.explicitRequestAllowed(msgType, raw, fields); handled {
		return allowed, reason
	}

	cwdValue := scopeFieldString(fields, "cwd")
	reasonFor := func(label, value string) string {
		return label + " " + value + " is outside session scope"
	}
	allowed := true
	reason := ""
	hasTarget := false

	checkIDValue := func(key string, allow func(string) bool, label string) bool {
		rawValue, present := fields[key]
		if !present || rawValue == nil {
			return true
		}
		checkOne := func(value string) bool {
			value = strings.TrimSpace(value)
			if value == "" {
				return true
			}
			hasTarget = true
			if allow(value) {
				return true
			}
			allowed, reason = false, reasonFor(label, value)
			return false
		}
		switch v := rawValue.(type) {
		case string:
			return checkOne(v)
		case []any:
			for _, item := range v {
				value, ok := item.(string)
				if ok && !checkOne(value) {
					return false
				}
			}
		}
		return true
	}

	for _, spec := range []struct {
		key   string
		allow func(string) bool
		label string
	}{
		{"projectId", c.allowsProject, "Project"},
		{"workspaceId", c.allowsWorkspace, "Workspace"},
		{"agentId", c.allowsAgent, "Agent"},
		{"parentAgentId", c.allowsAgent, "Agent"},
		{"callerAgentId", c.allowsAgent, "Agent"},
		{"targetAgentId", c.allowsAgent, "Agent"},
		{"terminalId", c.allowsTerminal, "Terminal"},
	} {
		if !checkIDValue(spec.key, spec.allow, spec.label) {
			return false, reason
		}
	}

	checkList := func(key string, allow func(string) bool, label string) bool {
		rawValue, present := fields[key]
		if !present {
			return true
		}
		items, ok := rawValue.([]any)
		if !ok {
			return true
		}
		for _, item := range items {
			value, ok := item.(string)
			value = strings.TrimSpace(value)
			if !ok || value == "" {
				continue
			}
			hasTarget = true
			if !allow(value) {
				allowed, reason = false, reasonFor(label, value)
				return false
			}
		}
		return true
	}
	for _, spec := range []struct {
		key   string
		allow func(string) bool
		label string
	}{
		{"agentIds", c.allowsAgent, "Agent"},
		{"terminalIds", c.allowsTerminal, "Terminal"},
		{"workspaceIds", c.allowsWorkspace, "Workspace"},
		{"projectIds", c.allowsProject, "Project"},
	} {
		if !checkList(spec.key, spec.allow, spec.label) {
			return false, reason
		}
	}

	for _, key := range []string{"cwd", "repoRoot", "worktreePath", "path", "parentPath", "targetDirectory", "newPath", "destination", "sourcePath"} {
		rawValue, ok := fields[key]
		if !ok {
			continue
		}
		value, ok := rawValue.(string)
		if !ok || strings.TrimSpace(value) == "" {
			continue
		}
		hasTarget = true
		candidate := strings.TrimSpace(value)
		switch key {
		case "path", "parentPath", "newPath", "destination", "sourcePath":
			candidate = resolveScopePath(cwdValue, candidate)
		default:
			candidate = resolveScopePath("", candidate)
		}
		if !c.allowsPath(candidate) {
			return false, reasonFor(key, value)
		}
	}

	if rawPaths, ok := fields["paths"].([]any); ok {
		for _, item := range rawPaths {
			value, ok := item.(string)
			if !ok || strings.TrimSpace(value) == "" {
				continue
			}
			hasTarget = true
			if !c.allowsPath(resolveScopePath(cwdValue, value)) {
				return false, reasonFor("Path", value)
			}
		}
	}

	for _, nestedKey := range []string{"config", "overrides", "source", "draftConfig"} {
		nested, ok := fields[nestedKey].(map[string]any)
		if !ok {
			continue
		}
		nestedCwd := scopeFieldString(nested, "cwd")
		for _, key := range []string{"cwd", "path", "repoRoot", "worktreePath", "parentPath", "targetDirectory"} {
			value := scopeFieldString(nested, key)
			if value == "" {
				continue
			}
			hasTarget = true
			// Scoped create binds its effective child directory in the typed handler.
			isCreateDirectory := msgType == "agent.create.request" && nestedKey == "config" && key == "cwd"
			if isCreateDirectory {
				continue
			}
			candidate := resolveScopePath(nestedCwd, value)
			if !c.allowsPath(candidate) {
				return false, reasonFor("Path", value)
			}
		}
		for _, spec := range []struct {
			key   string
			allow func(string) bool
			label string
		}{
			{"projectId", c.allowsProject, "Project"},
			{"workspaceId", c.allowsWorkspace, "Workspace"},
			{"agentId", c.allowsAgent, "Agent"},
			{"parentAgentId", c.allowsAgent, "Agent"},
			{"callerAgentId", c.allowsAgent, "Agent"},
			{"targetAgentId", c.allowsAgent, "Agent"},
			{"terminalId", c.allowsTerminal, "Terminal"},
		} {
			value := scopeFieldString(nested, spec.key)
			if value == "" {
				continue
			}
			hasTarget = true
			if !spec.allow(value) {
				return false, reasonFor(spec.label, value)
			}
		}
		if nestedKey == "source" && nested["kind"] == "managed_directory" {
			return false, "Managed directory workspace creation is not allowed under a scoped session"
		}
	}

	if labels, ok := fields["labels"].(map[string]any); ok {
		if parent, ok := labels[store.ParentAgentIDLabel].(string); ok && strings.TrimSpace(parent) != "" {
			hasTarget = true
			if !c.allowsAgent(strings.TrimSpace(parent)) {
				return false, reasonFor("Agent", parent)
			}
		}
	}

	if msgType == "agent.resume.request" {
		handle, _ := fields["handle"].(map[string]any)
		provider, _ := handle["provider"].(string)
		sessionID, _ := handle["sessionId"].(string)
		if provider == "" || sessionID == "" {
			return false, "Agent persistence handle is outside session scope"
		}
		owner, ok := c.importOwner(provider, sessionID, scopeFieldString(fields, "workspaceId"))
		matches := ok && owner != nil && owner.Persistence.SessionID == sessionID
		if !matches {
			return false, "Agent persistence handle is outside session scope"
		}
		hasTarget = true
	}

	if msgType == "project.remove.request" {
		projectID, _ := fields["projectId"].(string)
		if projectID != "" {
			for _, ws := range c.workspaces {
				if ws.ProjectID == projectID && !c.allowsWorkspace(ws.WorkspaceID) {
					return false, reasonFor("Workspace", ws.WorkspaceID)
				}
			}
		}
	}
	if msgType == "workspace.worktree.archive.request" {
		workspaceID := scopeFieldString(fields, "workspaceId")
		if workspaceID == "" {
			targets := c.server.worktreeArchiveTargets(
				scopeFieldString(fields, "worktreePath"),
				scopeFieldString(fields, "repoRoot"),
				scopeFieldString(fields, "branchName"),
				"",
				scopeFieldString(fields, "scope"),
			)
			if len(targets) == 0 {
				return false, "Workspace target is outside session scope"
			}
			for _, target := range targets {
				if !c.allowsWorkspace(target) {
					return false, reasonFor("Workspace", target)
				}
			}
		}
	}
	if allowed && scopeRequiresTarget(msgType) && !hasTarget {
		return false, "Target is outside session scope"
	}
	return allowed, reason
}

// Bind the checked physical directory to the operation. Only an ordinary
// Workspace can be inferred from a directory shared with scheduled runs.
type scopedAgentTarget struct {
	workspaceID string
	cwd         string
}

func (c *scopeChecker) agentTarget(id, cwd string) (scopedAgentTarget, bool) {
	id = strings.TrimSpace(id)
	var target scopedAgentTarget
	if cwd != "" {
		target.cwd = normalizeAccessScopePath(cwd)
		if target.cwd == "" || !c.allowsPath(target.cwd) {
			return target, false
		}
	}
	for _, ws := range c.workspaces {
		if id != "" {
			if ws.WorkspaceID != id {
				continue
			}
		} else if !ws.IsActiveOrdinary() || !pathutil.AreEquivalent(ws.Cwd, target.cwd) {
			continue
		}
		invalid := ws.WorkspaceID == "" || ws.ArchivedAt != nil || target.workspaceID != ""
		if invalid || !c.allowsWorkspace(ws.WorkspaceID) {
			return target, false
		}
		root := normalizeAccessScopePath(ws.Cwd)
		if root == "" {
			return target, false
		}
		if target.cwd == "" {
			target.cwd = root
		}
		if !pathutil.IsWithin(root, target.cwd) {
			return target, false
		}
		target.workspaceID = ws.WorkspaceID
	}
	pathOnly := c.scope.WorkspaceIDs == nil && c.scope.ProjectIDs == nil
	allowNew := pathOnly && id == "" && target.cwd != ""
	return target, target.workspaceID != "" || allowNew
}

func (c *scopeChecker) bindCreate(req *createAgentRequest) bool {
	// A new worktree would replace the checked directory after admission.
	worktreeMode := req.Worktree != nil && strings.TrimSpace(req.Worktree.Mode) != ""
	if worktreeMode || strings.TrimSpace(req.WorktreeName) != "" {
		return false
	}
	cwd := strings.TrimSpace(req.Config.Cwd)
	useWorkspaceRoot := cwd == "" && strings.TrimSpace(req.WorkspaceID) != ""
	if caller := strings.TrimSpace(req.CallerAgentID); caller != "" && !useWorkspaceRoot {
		parent := c.server.findAgentRecord(caller)
		if parent == nil || !c.allowsAgentRecord(*parent) {
			return false
		}
		cwd = resolveChildCwd(parent.Cwd, cwd)
	}
	target, ok := c.agentTarget(req.WorkspaceID, cwd)
	if !ok {
		return false
	}
	req.WorkspaceID, req.Config.Cwd = target.workspaceID, target.cwd
	return true
}

// A new handle requires a complete scan. A retired segment or multiple matches
// cannot establish the identity of an archived Agent.
func (c *scopeChecker) importOwner(provider, handle, requested string) (*store.AgentRecord, bool) {
	records, err := c.server.store.ListAgentsStrict()
	if err != nil {
		return nil, false
	}
	var owner *store.AgentRecord
	for i := range records {
		rec := &records[i]
		if !providerSessionHandleMatches(*rec, provider, handle) {
			continue
		}
		invalid := owner != nil || rec.ArchivedAt == nil || strings.TrimSpace(rec.WorkspaceID) == "" || !filepath.IsAbs(rec.Cwd)
		different := requested != "" && requested != rec.WorkspaceID
		current := nativeProviderHandleMatches(rec.Provider, rec.Persistence, provider, handle) && rec.Persistence.Provider == provider
		if invalid || different || !current {
			return nil, false
		}
		if _, ok := c.agentTarget(rec.WorkspaceID, rec.Cwd); !ok {
			return nil, false
		}
		owner = rec
	}
	return owner, true
}

func (s *Server) denyAgentTarget(ctx context.Context, sink frameSink, kind, id string) {
	s.sendAccessRPCError(ctx, sink, id, kind, newAccessError("access_denied", "Agent target is outside session scope"))
}

// File requests carry literal directory and entry names. Only absolute preview
// paths may already include cwd. Scope checks never expand or trim an entry.
func (c *scopeChecker) allowsFile(cwd, name string) bool {
	if !filepath.IsAbs(cwd) || !c.allowsPath(cwd) {
		return false
	}
	if filepath.IsAbs(name) {
		rel, err := filepath.Rel(cwd, name)
		if err != nil {
			return false
		}
		name = rel
	}
	if name == "" {
		name = "."
	}
	return filepath.IsLocal(name) && c.allowsPath(filepath.Join(cwd, name))
}

func (c *scopeChecker) scopedRequestCwd(fields map[string]any) (string, bool) {
	cwd, _ := fields["cwd"].(string)
	return cwd, filepath.IsAbs(cwd) && c.allowsPath(cwd)
}

func (c *scopeChecker) scopedExistingPath(cwd, rawPath string) (string, bool) {
	if !filepath.IsLocal(rawPath) || !c.allowsFile(cwd, rawPath) {
		return "", false
	}
	return filepath.Join(cwd, rawPath), true
}

func (c *scopeChecker) fsEntryCreateAllowed(fields map[string]any) (bool, string, bool) {
	cwd, ok := c.scopedRequestCwd(fields)
	if !ok {
		return false, "Path " + scopeFieldString(fields, "cwd") + " is outside session scope", true
	}
	parentRaw, _ := fields["parentPath"].(string)
	parent := cwd
	if parentRaw != "" {
		resolved, allowed := c.scopedExistingPath(cwd, parentRaw)
		if !allowed {
			return false, "parentPath " + parentRaw + " is outside session scope", true
		}
		parent = resolved
	}
	name, _ := fields["name"].(string)
	if !filepath.IsLocal(name) {
		return false, "Target is outside session scope", true
	}
	destination := filepath.Join(parent, name)
	if !c.allowsPath(destination) {
		return false, "Destination " + destination + " is outside session scope", true
	}
	return true, "", true
}

func (c *scopeChecker) fsEntryRenameAllowed(fields map[string]any) (bool, string, bool) {
	cwd, ok := c.scopedRequestCwd(fields)
	if !ok {
		return false, "Path " + scopeFieldString(fields, "cwd") + " is outside session scope", true
	}
	rawPath, _ := fields["path"].(string)
	source, allowed := c.scopedExistingPath(cwd, rawPath)
	if !allowed {
		return false, "Path " + rawPath + " is outside session scope", true
	}
	name := scopeFieldString(fields, "name")
	if name == "" {
		return false, "Target is outside session scope", true
	}
	destination := filepath.Join(filepath.Dir(source), name)
	if !c.allowsPath(destination) {
		return false, "Destination " + destination + " is outside session scope", true
	}
	return true, "", true
}

func (c *scopeChecker) fsEntryDuplicateAllowed(fields map[string]any) (bool, string, bool) {
	cwd, ok := c.scopedRequestCwd(fields)
	if !ok {
		return false, "Path " + scopeFieldString(fields, "cwd") + " is outside session scope", true
	}
	rawPath, _ := fields["path"].(string)
	source, allowed := c.scopedExistingPath(cwd, rawPath)
	if !allowed || !c.allowsPath(filepath.Dir(source)) {
		return false, "Path " + rawPath + " is outside session scope", true
	}
	return true, "", true
}

func (c *scopeChecker) explicitRequestAllowed(msgType string, raw json.RawMessage, fields map[string]any) (bool, string, bool) {
	switch msgType {
	case "workspace.label.update.request", "workspace.label.delete.request", "workspace.label.delete.inspect.request":
		return false, "Workspace label changes are not allowed under a scoped session", true

	case "file.explorer.request", "fs.file.subscribe.request", "fs.file.write.request", "fs.entry.delete.request", "file.download_token.request":
		cwd, _ := fields["cwd"].(string)
		name, _ := fields["path"].(string)
		if !c.allowsFile(cwd, name) {
			return false, "File is outside session scope", true
		}
		return true, "", true
	case "project.directory.suggest.request":
		cwd, _ := fields["cwd"].(string)
		if fields["includeFiles"] == true && filepath.IsAbs(cwd) {
			if !c.allowsPath(cwd) {
				return false, "Directory is outside session scope", true
			}
			return true, "", true
		}
	case "fs.entry.create.request":
		return c.fsEntryCreateAllowed(fields)
	case "fs.entry.rename.request":
		return c.fsEntryRenameAllowed(fields)
	case "fs.entry.duplicate.request":
		return c.fsEntryDuplicateAllowed(fields)

	case "project.create_directory.request":
		parentRaw := scopeFieldString(fields, "parentPath")
		name := scopeFieldString(fields, "name")
		if name == "" {
			return false, "Target is outside session scope", true
		}
		parent := resolveScopePath("", parentRaw)
		if parentRaw != "" && !c.allowsPath(parent) {
			return false, "Path " + parentRaw + " is outside session scope", true
		}
		base := parent
		if base == "" {
			base = "."
		}
		target := resolveScopePath(base, name)
		if !c.allowsPath(target) {
			return false, "Directory " + target + " is outside session scope", true
		}
		return true, "", true

	case "project.github.clone.request":
		targetDirectory := scopeFieldString(fields, "targetDirectory")
		if targetDirectory == "" {
			return false, "Target is outside session scope", true
		}
		targetParent := resolveScopePath("", targetDirectory)
		if !c.allowsPath(targetParent) {
			return false, "Path " + targetDirectory + " is outside session scope", true
		}
		repo := scopeFieldString(fields, "repo")
		if repo != "" {
			repoName := filepath.Base(strings.TrimSuffix(strings.ReplaceAll(repo, "\\", "/"), ".git"))
			if repoName != "." && repoName != "/" && !c.allowsPath(resolveScopePath(targetParent, repoName)) {
				return false, "Checkout path in " + targetDirectory + " is outside session scope", true
			}
		}
		return true, "", true

	case "schedule.create.request", "schedule.inspect.request", "schedule.logs.request", "schedule.pause.request", "schedule.resume.request", "schedule.delete.request", "schedule.run_once.request", "schedule.update.request":
		return c.scheduleRequestAllowed(msgType, raw, fields)
	}
	return false, "", false
}

func (c *scopeChecker) scheduleRequestAllowed(msgType string, raw json.RawMessage, fields map[string]any) (bool, string, bool) {
	if msgType == "schedule.create.request" {
		var req struct {
			Target *struct {
				Type    string `json:"type"`
				AgentID string `json:"agentId"`
				Config  *struct {
					Cwd       string `json:"cwd"`
					Isolation string `json:"isolation"`
				} `json:"config"`
			} `json:"target"`
		}
		if err := json.Unmarshal(raw, &req); err != nil || req.Target == nil {
			return false, "Schedule target is outside session scope", true
		}
		switch req.Target.Type {
		case "self":
			if strings.TrimSpace(req.Target.AgentID) == "" || !c.allowsAgent(strings.TrimSpace(req.Target.AgentID)) {
				return false, "Agent " + req.Target.AgentID + " is outside session scope", true
			}
		case "agent":
			if strings.TrimSpace(req.Target.AgentID) == "" || !c.allowsAgent(strings.TrimSpace(req.Target.AgentID)) {
				return false, "Agent " + req.Target.AgentID + " is outside session scope", true
			}
		case "new-agent":
			if req.Target.Config == nil || strings.TrimSpace(req.Target.Config.Cwd) == "" ||
				!c.allowsPath(strings.TrimSpace(req.Target.Config.Cwd)) {
				cwd := ""
				if req.Target.Config != nil {
					cwd = req.Target.Config.Cwd
				}
				return false, "Path " + cwd + " is outside session scope", true
			}
		default:
			return false, "Schedule target is outside session scope", true
		}
		return true, "", true
	}
	schedID := scopeFieldString(fields, "scheduleId")
	if schedID == "" {
		schedID = scopeFieldString(fields, "id")
	}
	if schedID == "" || c.server.schedules == nil {
		return false, "Schedule target is outside session scope", true
	}
	sched, err := c.server.schedules.Inspect(schedID)
	if err != nil || sched == nil {
		return false, "Schedule " + schedID + " is outside session scope", true
	}
	if !c.allowsScheduleTarget(sched.Target) {
		return false, "Schedule " + schedID + " target is outside session scope", true
	}
	if msgType == "schedule.update.request" {
		var req struct {
			NewAgentConfig *struct {
				Cwd string `json:"cwd"`
			} `json:"newAgentConfig"`
		}
		_ = json.Unmarshal(raw, &req)
		if req.NewAgentConfig != nil {
			cwd := strings.TrimSpace(req.NewAgentConfig.Cwd)
			if cwd != "" && !c.allowsPath(cwd) {
				return false, "Path " + cwd + " is outside session scope", true
			}
		}
	}
	return true, "", true
}

func scopeMessageUnrestricted(msgType string) bool {
	if strings.HasPrefix(msgType, "access.") || strings.HasPrefix(msgType, "daemon.") {
		return true
	}
	switch msgType {
	case "ping", "client_heartbeat",
		"agent.history.list.request", "agent.list.request", "workspace.list.request", "workspace.archive.list.request",
		"project.list.request", "project.discover.request",
		"provider.availability.list.request",
		"daemon.config.get.request", "diagnostics.request",
		"workspace.label.list.request", "schedule.list.request",
		"agent.skills.get_status.request", "terminal.unsubscribe.request",
		"checkout.diff.unsubscribe.request",
		"fs.file.unsubscribe.request":
		return true
	default:
		return false
	}
}

func scopeRequiresTarget(msgType string) bool {
	switch msgType {
	case "agent.create.request", "terminal.create.request",
		"workspace.create.request", "agent.import.request",
		"project.add.request", "project.open.request",
		"fs.file.write.request", "fs.entry.delete.request",
		"file.explorer.request", "fs.file.subscribe.request":
		return true
	default:
		return false
	}
}

// scopeOutboundMessage filters session messages for a scoped sink. Unscoped sessions get the
// original payload untouched. Events and directory updates are dropped or narrowed to resources
// inside the session's project/workspace/path scope.
func (s *Server) scopeOutboundMessage(sink frameSink, msgType string, payload any) (any, bool) {
	return s.scopeOutboundMessageForScope(s.sinkScope(sink), msgType, payload)
}

func (s *Server) scopeOutboundMessageForRequest(ctx context.Context, sink frameSink, msgType string, payload any) (any, bool) {
	return s.scopeOutboundMessageForScope(s.sinkScopeForRequest(ctx, sink), msgType, payload)
}

func (s *Server) scopeOutboundMessageForScope(scope *sessionAccessScope, msgType string, payload any) (any, bool) {
	if scope == nil {
		return payload, true
	}
	switch msgType {
	case "agent.subscription.update.response":
		m, ok := scopePayloadMap(payload)
		checker := s.newScopeChecker(scope)
		return payload, ok && checker.allowsAgent(firstScopeString(m, "agentId")) && checker.allowsAgent(firstScopeString(m, "targetAgentId"))
	case "agent.subscription.read.response", "agent.rewind.response", "agent.rewind.resolve.response", "agent.metadata.update.response", "agent.change_watch.set.response", "agent.queue.admit.response", "agent.queue.list.response", "agent.queue.withdraw.response", "agent.queue.promote.response", "agent.queue.reopen.response", "agent.message.get_delivery.response", "agent.provider.switch.response",
		"agent_stream", "agent.permission.requested", "agent_permission_resolved",
		"agent.timeline.replacement", "agent.timeline.search_text.list.response", "agent_attention_required", "agent_archived":
		m, ok := scopePayloadMap(payload)
		if !ok {
			return payload, true
		}
		id := firstScopeString(m, "agentId", "id")
		if id == "" {
			return payload, true
		}
		checker := s.newScopeChecker(scope)
		workspaceID := firstScopeString(m, "workspaceId")
		cwd := firstScopeString(m, "cwd")
		if !checker.allowsAgentFields(id, workspaceID, cwd) {
			return nil, false
		}
		return payload, true

	case "agent.provider_subagents.update":
		m, ok := scopePayloadMap(payload)
		if !ok {
			return payload, true
		}
		parentID := firstScopeString(m, "parentAgentId", "agentId")
		if parentID == "" {
			if sub, ok := scopeMapField(m, "subagent"); ok {
				parentID = firstScopeString(sub, "parentAgentId", "agentId", "parentId")
			}
		}
		if parentID == "" {
			return payload, true
		}
		if !s.newScopeChecker(scope).allowsAgent(parentID) {
			return nil, false
		}
		return payload, true

	case "agent_update":
		m, ok := scopePayloadMap(payload)
		if !ok {
			return payload, true
		}
		checker := s.newScopeChecker(scope)
		if m["kind"] == "remove" {
			id := firstScopeString(m, "agentId", "id")
			if id == "" || !checker.allowsAgent(id) {
				return nil, false
			}
			return payload, true
		}
		agent, ok := scopeMapField(m, "agent")
		if !ok {
			id := firstScopeString(m, "agentId", "id")
			if id != "" && !checker.allowsAgent(id) {
				return nil, false
			}
			return payload, true
		}
		id := firstScopeString(agent, "id", "agentId")
		if id == "" || !checker.allowsAgentFields(id, firstScopeString(agent, "workspaceId"), firstScopeString(agent, "cwd")) {
			return nil, false
		}
		return payload, true

	case "workspace_update":
		m, ok := scopePayloadMap(payload)
		if !ok {
			return payload, true
		}
		checker := s.newScopeChecker(scope)
		if m["kind"] == "remove" {
			id := firstScopeString(m, "id", "workspaceId")
			if id == "" {
				return nil, false
			}
			if _, found := checker.workspace(id); found {
				if !checker.allowsWorkspace(id) {
					return nil, false
				}
				return payload, true
			}
			if checker.scope.WorkspaceIDs != nil && !accessContainsString(checker.scope.WorkspaceIDs, id) {
				return nil, false
			}
			if checker.scope.WorkspaceIDs == nil {
				return nil, false
			}
			return payload, true
		}
		ws, ok := scopeMapField(m, "workspace")
		if !ok {
			return payload, true
		}
		id := firstScopeString(ws, "id", "workspaceId")
		if !checker.allowsWorkspaceFields(id, firstScopeString(ws, "projectId"), firstScopeString(ws, "workspaceDirectory", "cwd")) {
			return nil, false
		}
		return payload, true

	case "project.update":
		m, ok := scopePayloadMap(payload)
		if !ok {
			return payload, true
		}
		checker := s.newScopeChecker(scope)
		if m["kind"] == "remove" {
			id := firstScopeString(m, "projectId", "id")
			if id == "" || !checker.allowsProject(id) {
				return nil, false
			}
			return payload, true
		}
		project, ok := scopeMapField(m, "project")
		if !ok {
			return payload, true
		}
		id := firstScopeString(project, "projectId", "id")
		if !checker.allowsProjectFields(id, firstScopeString(project, "rootPath", "projectRootPath")) {
			return nil, false
		}
		return payload, true

	case "terminal_stream_exit":
		// The live index has already been retired. The pending close keeps
		// the exact location until all exit notifications have drained.
		m, ok := scopePayloadMap(payload)
		if !ok {
			return nil, false
		}
		id := firstScopeString(m, "terminalId")
		s.mu.Lock()
		pending := s.pendingTerminalCloses[id]
		s.mu.Unlock()
		if pending == nil || !s.newScopeChecker(scope).allowsTerminalFields(id, pending.session.WorkspaceID, pending.session.Cwd) {
			return nil, false
		}
		return payload, true

	case "terminals_changed":
		m, ok := scopePayloadMap(payload)
		if !ok {
			return payload, true
		}
		checker := s.newScopeChecker(scope)
		if workspaceID := firstScopeString(m, "workspaceId"); workspaceID != "" && !checker.allowsWorkspace(workspaceID) {
			return nil, false
		}
		if cwd := firstScopeString(m, "cwd"); cwd != "" && !checker.allowsPath(cwd) {
			return nil, false
		}
		rawTerminals, present := m["terminals"]
		if !present {
			return payload, true
		}
		entries := scopeInterfaceSlice(rawTerminals)
		filtered := make([]any, 0, len(entries))
		for _, rawEntry := range entries {
			entry, ok := rawEntry.(map[string]any)
			if !ok {
				continue
			}
			if checker.allowsTerminalFields(firstScopeString(entry, "id"), firstScopeString(entry, "workspaceId"), firstScopeString(entry, "cwd")) {
				filtered = append(filtered, entry)
			}
		}
		if len(entries) > 0 && len(filtered) == 0 {
			return nil, false
		}
		copied := make(map[string]any, len(m))
		for key, value := range m {
			copied[key] = value
		}
		copied["terminals"] = filtered
		return copied, true

	case "terminal_attention_required":
		m, ok := scopePayloadMap(payload)
		if !ok {
			return payload, true
		}
		checker := s.newScopeChecker(scope)
		if !checker.allowsTerminalFields(firstScopeString(m, "terminalId"), firstScopeString(m, "workspaceId"), firstScopeString(m, "cwd")) {
			return nil, false
		}
		return payload, true

	case "script_status_update", "workspace_setup_progress":
		m, ok := scopePayloadMap(payload)
		if !ok {
			return payload, true
		}
		workspaceID := firstScopeString(m, "workspaceId")
		if workspaceID != "" && !s.newScopeChecker(scope).allowsWorkspace(workspaceID) {
			return nil, false
		}
		return payload, true

	case "checkout_status_update", "fs.file.update":
		m, ok := scopePayloadMap(payload)
		if !ok {
			return payload, true
		}
		cwd := firstScopeString(m, "cwd")
		if cwd == "" {
			if version, ok := scopeMapField(m, "version"); ok {
				cwd = firstScopeString(version, "cwd")
			}
		}
		if cwd != "" && !s.newScopeChecker(scope).allowsPath(cwd) {
			return nil, false
		}
		return payload, true

	case "tunnel.exposure.changed":
		m, ok := scopePayloadMap(payload)
		if !ok {
			return nil, false
		}
		exposure, ok := scopeMapField(m, "exposure")
		if !ok {
			return nil, false
		}
		id := firstScopeString(exposure, "id")
		workspaceID, ok := workspaceIDFromScriptTunnelExposureID(id)
		if !ok || !s.newScopeChecker(scope).allowsWorkspace(workspaceID) {
			return nil, false
		}
		return payload, true

	case "agent_deleted":
		m, ok := scopePayloadMap(payload)
		if !ok {
			return nil, false
		}
		if firstScopeString(m, "requestId") != "" {
			// Direct reply to an inbound request that already passed scope validation.
			return payload, true
		}
		if !s.newScopeChecker(scope).allowsAgent(firstScopeString(m, "agentId", "id")) {
			return nil, false
		}
		return payload, true
	}
	if scopeOutboundIsResponse(msgType) || scopeOutboundIsGlobal(msgType) {
		return payload, true
	}
	// Fail closed: a scoped session must not receive a resource-bearing event type this filter
	// does not understand. Unscoped sessions returned above and are unaffected.
	return nil, false
}

func workspaceIDFromScriptTunnelExposureID(id string) (string, bool) {
	const prefix = "service:"
	if !strings.HasPrefix(id, prefix) {
		return "", false
	}
	rest := strings.TrimPrefix(id, prefix)
	idx := strings.IndexByte(rest, ':')
	if idx <= 0 {
		return "", false
	}
	return rest[:idx], true
}

func scopeOutboundIsResponse(msgType string) bool {
	if msgType == "rpc_error" || msgType == "status" || msgType == "pong" || msgType == "file.upload.accepted" {
		return true
	}
	return strings.HasSuffix(msgType, ".response")
}

func scopeOutboundIsGlobal(msgType string) bool {
	switch msgType {
	case "access.accounts.changed",
		"daemon.clients.changed",
		"daemon.update.progress",
		"hosts.changed",
		"hosts.route.frame",
		"hosts.route.closed",
		"mcp_server.status.changed",
		"mcp_server.access.changed",
		"providers_snapshot_update",
		"workspace.label.update":
		return true
	}
	return false
}

func (c *scopeChecker) workspace(id string) (store.WorkspaceRecord, bool) {
	for _, ws := range c.workspaces {
		if ws.WorkspaceID == id {
			return ws, true
		}
	}
	return store.WorkspaceRecord{}, false
}

func scopePayloadMap(payload any) (map[string]any, bool) {
	if m, ok := payload.(map[string]any); ok {
		return m, true
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, false
	}
	var m map[string]any
	if err := json.Unmarshal(encoded, &m); err != nil {
		return nil, false
	}
	return m, true
}

func scopeMapField(m map[string]any, key string) (map[string]any, bool) {
	if value, ok := m[key].(map[string]any); ok {
		return value, true
	}
	value, present := m[key]
	if !present || value == nil {
		return nil, false
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, false
	}
	var nested map[string]any
	if err := json.Unmarshal(encoded, &nested); err != nil {
		return nil, false
	}
	return nested, true
}

func firstScopeString(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := m[key].(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func scopeInterfaceSlice(raw any) []any {
	switch value := raw.(type) {
	case []any:
		return value
	case []map[string]any:
		out := make([]any, len(value))
		for i := range value {
			out[i] = value[i]
		}
		return out
	default:
		if raw == nil {
			return nil
		}
		encoded, err := json.Marshal(raw)
		if err != nil {
			return nil
		}
		var out []any
		if err := json.Unmarshal(encoded, &out); err != nil {
			return nil
		}
		return out
	}
}
