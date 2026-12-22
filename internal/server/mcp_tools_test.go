package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/authz"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func newMCPToolTestServer(t *testing.T, home string) (*Server, *httptest.Server, string, []string) {
	t.Helper()
	srv := newIsolatedTestServer(t, home)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	parsed, _ := url.Parse(ts.URL)
	srv.mu.Lock()
	srv.listenAddr = parsed.Host
	srv.mu.Unlock()
	allPerms := authz.OwnerPermissions()
	_, err := srv.configureMCPServer(mcpServerConfigPatch{Enabled: mcpTestBoolPtr(true)}, allPerms)
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := srv.mcpServer.createToken("Tool test", allPerms, nil, allPerms)
	if err != nil {
		t.Fatal(err)
	}
	return srv, ts, token, allPerms
}

func connectMCPToolClient(t *testing.T, endpoint, token string) (*mcp.ClientSession, func()) {
	t.Helper()
	header := http.Header{}
	header.Set("Content-Type", "application/json")
	if token != "" {
		header.Set("Authorization", "Bearer "+token)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "mcp-tool-test", Version: "0.0.0"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: endpoint, HTTPClient: &http.Client{Transport: mcpHeaderRoundTripper{header: header}},
		DisableStandaloneSSE: true, MaxRetries: -1,
	}, nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	return session, func() {
		_ = session.Close()
		cancel()
	}
}

func callMCPTool(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) (*mcp.CallToolResult, map[string]any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	var structured map[string]any
	if result.StructuredContent != nil {
		switch value := result.StructuredContent.(type) {
		case map[string]any:
			structured = value
		default:
			encoded, _ := json.Marshal(value)
			_ = json.Unmarshal(encoded, &structured)
		}
	}
	return result, structured
}

func mcpErrorText(result *mcp.CallToolResult) string {
	var parts []string
	for _, content := range result.Content {
		if text, ok := content.(*mcp.TextContent); ok {
			parts = append(parts, text.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func TestMCPToolSchemasAndPermissionFiltering(t *testing.T) {
	srv, ts, token, allPerms := newMCPToolTestServer(t, t.TempDir())
	session, closeSession := connectMCPToolClient(t, ts.URL+"/mcp", token)
	defer closeSession()
	listed, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	tools := map[string]*mcp.Tool{}
	for _, tool := range listed.Tools {
		tools[tool.Name] = tool
	}
	for _, name := range []string{
		"list_hosts", "list_workspaces", "inspect_workspace", "create_workspace", "archive_workspace",
		"rename_workspace", "update_workspace", "list_providers", "list_models", "list_profiles",
		"inspect_provider", "list_pending_permissions",
	} {
		tool := tools[name]
		if tool == nil {
			t.Fatalf("missing tool %s", name)
		}
		if tool.OutputSchema == nil {
			t.Fatalf("tool %s missing output schema", name)
		}
	}
	create := tools["create_workspace"]
	input, _ := json.Marshal(create.InputSchema)
	var schema map[string]any
	_ = json.Unmarshal(input, &schema)
	properties, _ := schema["properties"].(map[string]any)
	if properties["isolation"] == nil || properties["metadata"] == nil || properties["background"] == nil {
		t.Fatalf("create_workspace schema = %s", input)
	}
	enum, _ := properties["isolation"].(map[string]any)["enum"].([]any)
	if len(enum) != 3 {
		t.Fatalf("isolation enum = %#v", enum)
	}
	// A daemon.read token sees only daemon-level tools.
	_, readerToken, err := srv.mcpServer.createToken("Reader", []string{"daemon.read"}, nil, allPerms)
	if err != nil {
		t.Fatal(err)
	}
	readerSession, closeReader := connectMCPToolClient(t, ts.URL+"/mcp", readerToken)
	defer closeReader()
	readerTools, err := readerSession.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	readerNames := map[string]bool{}
	for _, tool := range readerTools.Tools {
		readerNames[tool.Name] = true
	}
	if !readerNames["list_hosts"] || !readerNames["list_providers"] || readerNames["list_workspaces"] || readerNames["create_workspace"] {
		t.Fatalf("daemon.read tools = %v", readerNames)
	}

	// The empty schema rejects unknown inputs for precise tools.
	bad, _ := callMCPTool(t, session, "list_hosts", map[string]any{"unexpected": true})
	if !bad.IsError {
		t.Fatalf("list_hosts accepted unknown input: %+v", bad)
	}
}

func TestMCPWorkspaceToolsEndToEnd(t *testing.T) {
	home := t.TempDir()
	srv, ts, token, _ := newMCPToolTestServer(t, home)
	session, closeSession := connectMCPToolClient(t, ts.URL+"/mcp", token)
	defer closeSession()

	// list_hosts exposes the local host directory.
	hostsResult, hosts := callMCPTool(t, session, "list_hosts", map[string]any{})
	if hostsResult.IsError {
		t.Fatalf("list_hosts failed: %s", mcpErrorText(hostsResult))
	}
	self, _ := hosts["self"].(map[string]any)
	if self["serverId"] != srv.serverID || self["label"] == "" {
		t.Fatalf("list_hosts self = %+v", hosts)
	}
	if got, ok := hosts["hosts"].([]any); !ok || len(got) != 0 {
		t.Fatalf("list_hosts hosts = %+v", hosts["hosts"])
	}

	dirA := t.TempDir()
	createdResult, created := callMCPTool(t, session, "create_workspace", map[string]any{
		"isolation": "local",
		"path":      dirA,
		"title":     "Meta Flow",
		"metadata": map[string]any{
			"issues":  []any{"https://github.com/ByteTrue/byspace/issues/1"},
			"body":    "initial body",
			"cleared": nil,
		},
	})
	if createdResult.IsError {
		t.Fatalf("create_workspace failed: %s", mcpErrorText(createdResult))
	}
	workspaceID, _ := created["workspaceId"].(string)
	if !strings.HasPrefix(workspaceID, "wks_") {
		t.Fatalf("workspaceId = %v", created["workspaceId"])
	}
	if created["title"] != "Meta Flow" || created["isolation"] != "local" || created["kind"] != "directory" || created["background"] != false {
		t.Fatalf("create_workspace summary = %+v", created)
	}
	metadata, _ := created["metadata"].(map[string]any)
	if metadata["body"] != "initial body" || metadata["issues"] == nil {
		t.Fatalf("create metadata = %+v", metadata)
	}
	if _, ok := metadata["cleared"]; ok {
		t.Fatalf("null metadata key was not omitted: %+v", metadata)
	}
	if created["projectId"] == nil || created["projectId"] == "" {
		t.Fatalf("projectId = %+v", created["projectId"])
	}
	if created["cwd"] == nil || !strings.HasSuffix(strings.TrimSpace(created["cwd"].(string)), filepath.Base(dirA)) {
		t.Fatalf("cwd = %v want %s", created["cwd"], dirA)
	}

	// Persisted title/metadata are visible in the store and workspace listing.
	record, ok := srv.workspaceRecord(workspaceID)
	if !ok || record.Title == nil || *record.Title != "Meta Flow" || record.Metadata["body"] != "initial body" {
		t.Fatalf("persisted workspace = %+v", record)
	}
	rawWorkspaces, err := os.ReadFile(filepath.Join(home, "projects", "workspaces.json"))
	if err != nil || !strings.Contains(string(rawWorkspaces), `"title": "Meta Flow"`) || !strings.Contains(string(rawWorkspaces), `"metadata"`) {
		t.Fatalf("workspaces.json missing metadata: %v %s", err, rawWorkspaces)
	}

	listedResult, listed := callMCPTool(t, session, "list_workspaces", map[string]any{})
	if listedResult.IsError {
		t.Fatalf("list_workspaces failed: %s", mcpErrorText(listedResult))
	}
	if listed["totalCount"].(float64) != 1 || listed["hasMore"] != false {
		t.Fatalf("list_workspaces = %+v", listed)
	}
	rows, _ := listed["workspaces"].([]any)
	row, _ := rows[0].(map[string]any)
	if row["workspaceId"] != workspaceID || row["name"] != "Meta Flow" || row["hasMetadata"] != true || row["projectId"] != created["projectId"] {
		t.Fatalf("listed row = %+v", row)
	}
	if _, has := row["metadata"]; has {
		t.Fatalf("list row carried inline metadata: %+v", row)
	}

	// Filtering: query across metadata, projectId, cwd, limit/hasMore.
	for query, want := range map[string]string{
		"issues/1":  "Meta Flow",
		"meta":      "Meta Flow",
		workspaceID: "Meta Flow",
	} {
		_, filtered := callMCPTool(t, session, "list_workspaces", map[string]any{"query": query})
		filteredRows, _ := filtered["workspaces"].([]any)
		if len(filteredRows) != 1 || filteredRows[0].(map[string]any)["name"] != want {
			t.Fatalf("query %q = %+v", query, filtered)
		}
	}
	_, byProject := callMCPTool(t, session, "list_workspaces", map[string]any{"projectId": created["projectId"]})
	if byProject["totalCount"].(float64) != 1 {
		t.Fatalf("projectId filter = %+v", byProject)
	}
	_, byCwd := callMCPTool(t, session, "list_workspaces", map[string]any{"cwd": dirA})
	if byCwd["totalCount"].(float64) != 1 {
		t.Fatalf("cwd filter = %+v", byCwd)
	}

	// Background workspaces are hidden unless includeBackground is true.
	dirB := t.TempDir()
	_, hidden := callMCPTool(t, session, "create_workspace", map[string]any{
		"isolation": "local", "path": dirB, "background": true, "title": "Hidden",
	})
	if hidden["background"] != true {
		t.Fatalf("hidden create = %+v", hidden)
	}
	_, visibleOnly := callMCPTool(t, session, "list_workspaces", map[string]any{})
	if visibleOnly["totalCount"].(float64) != 1 {
		t.Fatalf("background workspace leaked into default list: %+v", visibleOnly)
	}
	_, allVisible := callMCPTool(t, session, "list_workspaces", map[string]any{"includeBackground": true})
	if allVisible["totalCount"].(float64) != 2 {
		t.Fatalf("includeBackground list = %+v", allVisible)
	}
	_, paged := callMCPTool(t, session, "list_workspaces", map[string]any{"includeBackground": true, "limit": 1})
	if paged["totalCount"].(float64) != 2 || paged["hasMore"] != true || len(paged["workspaces"].([]any)) != 1 {
		t.Fatalf("paged list = %+v", paged)
	}

	// inspect_workspace returns the full reference shape.
	inspectResult, inspected := callMCPTool(t, session, "inspect_workspace", map[string]any{"workspaceId": workspaceID})
	if inspectResult.IsError {
		t.Fatalf("inspect_workspace failed: %s", mcpErrorText(inspectResult))
	}
	if inspected["workspaceId"] != workspaceID || inspected["title"] != "Meta Flow" || inspected["name"] != "Meta Flow" ||
		inspected["isolation"] != "local" || inspected["kind"] != "directory" || inspected["status"] != "done" ||
		inspected["background"] != false || inspected["project"] == nil {
		t.Fatalf("inspect_workspace = %+v", inspected)
	}
	if _, ok := inspected["labels"].([]any); !ok {
		t.Fatalf("labels = %+v", inspected["labels"])
	}
	inspectMetadata, _ := inspected["metadata"].(map[string]any)
	if inspectMetadata["body"] != "initial body" {
		t.Fatalf("inspect metadata = %+v", inspectMetadata)
	}
	for _, key := range []string{"activityAt", "createdAt", "updatedAt", "lastUserMessageAt", "branch", "baseBranch"} {
		if _, present := inspected[key]; !present {
			t.Fatalf("inspect missing %s: %+v", key, inspected)
		}
	}
	missingInspect, _ := callMCPTool(t, session, "inspect_workspace", map[string]any{})
	if !missingInspect.IsError {
		t.Fatal("inspect_workspace without workspaceId must fail")
	}

	// rename_workspace trims and persists the title.
	renameResult, renamed := callMCPTool(t, session, "rename_workspace", map[string]any{"workspaceId": workspaceID, "title": "  Renamed  "})
	if renameResult.IsError || renamed["success"] != true || renamed["title"] != "Renamed" {
		t.Fatalf("rename_workspace = %+v %s", renamed, mcpErrorText(renameResult))
	}
	record, _ = srv.workspaceRecord(workspaceID)
	if record.Title == nil || *record.Title != "Renamed" {
		t.Fatalf("renamed record = %+v", record)
	}

	// update_workspace patches metadata, removes null keys, and clears title with null.
	updateResult, updated := callMCPTool(t, session, "update_workspace", map[string]any{
		"workspaceId": workspaceID,
		"metadata": map[string]any{
			"issues": []any{"https://github.com/ByteTrue/byspace/issues/2"},
			"notes":  "added",
			"body":   nil,
		},
	})
	if updateResult.IsError {
		t.Fatalf("update_workspace failed: %s", mcpErrorText(updateResult))
	}
	updatedMetadata, _ := updated["metadata"].(map[string]any)
	if updatedMetadata["notes"] != "added" || updatedMetadata["body"] != nil || updatedMetadata["issues"] == nil || updated["title"] != "Renamed" {
		t.Fatalf("updated workspace = %+v", updated)
	}
	if _, stillThere := updatedMetadata["body"]; stillThere {
		t.Fatalf("body not removed: %+v", updatedMetadata)
	}
	clearedResult, cleared := callMCPTool(t, session, "update_workspace", map[string]any{
		"workspaceId": workspaceID,
		"title":       nil,
	})
	if clearedResult.IsError || cleared["title"] != nil {
		t.Fatalf("clear title = %+v %s", cleared, mcpErrorText(clearedResult))
	}
	_, listedAfterClear := callMCPTool(t, session, "list_workspaces", map[string]any{"projectId": created["projectId"]})
	clearedRow := listedAfterClear["workspaces"].([]any)[0].(map[string]any)
	if clearedRow["name"] == "Renamed" {
		t.Fatalf("cleared title still named row: %+v", clearedRow)
	}
	noFields, _ := callMCPTool(t, session, "update_workspace", map[string]any{"workspaceId": workspaceID})
	if !noFields.IsError || !strings.Contains(mcpErrorText(noFields), "Specify at least one field") {
		t.Fatalf("update with no fields = %+v %s", noFields, mcpErrorText(noFields))
	}

	// Managed workspace validation and creation.
	for _, test := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"isolation": "managed", "path": dirA}, "path cannot be set"},
		{map[string]any{"isolation": "managed", "projectId": "prj_x"}, "projectId cannot be set"},
		{map[string]any{"isolation": "managed", "mode": "branch-off"}, "Worktree options require isolation worktree"},
	} {
		res, _ := callMCPTool(t, session, "create_workspace", test.args)
		if !res.IsError || !strings.Contains(mcpErrorText(res), test.want) {
			t.Fatalf("managed validation %+v = %s", test.args, mcpErrorText(res))
		}
	}
	managedRes, managed := callMCPTool(t, session, "create_workspace", map[string]any{
		"isolation": "managed", "title": "Standalone", "metadata": map[string]any{"notes": "kept"},
	})
	if managedRes.IsError {
		t.Fatalf("managed create failed: %s", mcpErrorText(managedRes))
	}
	if managed["projectId"] != nil || managed["isolation"] != "managed" || managed["kind"] != "directory" || managed["title"] != "Standalone" {
		t.Fatalf("managed workspace = %+v", managed)
	}
	if _, statErr := os.Stat(managed["cwd"].(string)); statErr != nil {
		t.Fatalf("managed workspace directory missing: %v", statErr)
	}

	// Archive stops the workspace from listing and removes a managed directory.
	archiveResult, archived := callMCPTool(t, session, "archive_workspace", map[string]any{"workspaceId": workspaceID})
	if archiveResult.IsError {
		t.Fatalf("archive_workspace failed: %s", mcpErrorText(archiveResult))
	}
	if archived["workspaceId"] != workspaceID || archived["removedDirectory"] != false {
		t.Fatalf("archive result = %+v", archived)
	}
	if _, ok := archived["archivedAgentIds"].([]any); !ok {
		t.Fatalf("archivedAgentIds = %+v", archived["archivedAgentIds"])
	}
	_, afterArchive := callMCPTool(t, session, "list_workspaces", map[string]any{"projectId": created["projectId"]})
	if afterArchive["totalCount"].(float64) != 0 {
		t.Fatalf("archived workspace still listed: %+v", afterArchive)
	}
	inspectArchived, _ := callMCPTool(t, session, "inspect_workspace", map[string]any{"workspaceId": workspaceID})
	if !inspectArchived.IsError {
		t.Fatal("archived workspace inspect must fail")
	}
	missingArchive, _ := callMCPTool(t, session, "archive_workspace", map[string]any{"workspaceId": "wks_missing"})
	if !missingArchive.IsError || !strings.Contains(mcpErrorText(missingArchive), "not found") {
		t.Fatalf("archive missing = %s", mcpErrorText(missingArchive))
	}
	managedID := managed["workspaceId"].(string)
	managedArchive, managedArchived := callMCPTool(t, session, "archive_workspace", map[string]any{"workspaceId": managedID})
	if managedArchive.IsError || managedArchived["removedDirectory"] != true {
		t.Fatalf("managed archive = %+v %s", managedArchived, mcpErrorText(managedArchive))
	}
	if _, statErr := os.Stat(managed["cwd"].(string)); !os.IsNotExist(statErr) {
		t.Fatalf("managed directory was not removed: %v", statErr)
	}
}

func runGitForMCPTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}

func TestMCPWorkspaceWorktreeCreateAndArchiveBlocked(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	_, ts, token, _ := newMCPToolTestServer(t, t.TempDir())
	session, closeSession := connectMCPToolClient(t, ts.URL+"/mcp", token)
	defer closeSession()
	repo := t.TempDir()
	runGitForMCPTest(t, repo, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGitForMCPTest(t, repo, "add", "README.md")
	runGitForMCPTest(t, repo, "commit", "-m", "init")

	createdResult, created := callMCPTool(t, session, "create_workspace", map[string]any{
		"isolation":    "worktree",
		"path":         repo,
		"mode":         "branch-off",
		"branchName":   "feat/mcp-worktree",
		"baseBranch":   "main",
		"worktreeSlug": "mcp-worktree",
		"title":        "Worktree Flow",
		"metadata":     map[string]any{"notes": "worktree"},
	})
	if createdResult.IsError {
		t.Fatalf("worktree create failed: %s", mcpErrorText(createdResult))
	}
	if created["isolation"] != "worktree" || created["kind"] != "worktree" || created["title"] != "Worktree Flow" {
		t.Fatalf("worktree summary = %+v", created)
	}
	cwd := created["cwd"].(string)
	if !strings.Contains(cwd, "mcp-worktree") {
		t.Fatalf("worktree cwd = %s", cwd)
	}
	if err := os.WriteFile(filepath.Join(cwd, "untracked.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	workspaceID := created["workspaceId"].(string)
	blockedResult, blocked := callMCPTool(t, session, "archive_workspace", map[string]any{"workspaceId": workspaceID})
	if !blockedResult.IsError || blocked["blocked"] != true || blocked["error"] == nil {
		t.Fatalf("blocked archive = %+v %s", blocked, mcpErrorText(blockedResult))
	}
	warnings, _ := blocked["warnings"].([]any)
	if len(warnings) == 0 {
		t.Fatalf("blocked archive warnings = %+v", blocked)
	}
	if _, err := os.Stat(filepath.Join(cwd, "untracked.txt")); err != nil {
		t.Fatalf("blocked archive removed work: %v", err)
	}
	forcedResult, forced := callMCPTool(t, session, "archive_workspace", map[string]any{"workspaceId": workspaceID, "force": true})
	if forcedResult.IsError {
		t.Fatalf("forced archive failed: %s", mcpErrorText(forcedResult))
	}
	if forced["removedDirectory"] != true {
		t.Fatalf("forced archive = %+v", forced)
	}
	if _, err := os.Stat(cwd); !os.IsNotExist(err) {
		t.Fatalf("worktree still exists: %v", err)
	}
}

func TestMCPProviderProfileAndPermissionTools(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	srv, ts, token, _ := newMCPToolTestServer(t, t.TempDir())
	session, closeSession := connectMCPToolClient(t, ts.URL+"/mcp", token)
	defer closeSession()

	providersResult, providersPayload := callMCPTool(t, session, "list_providers", map[string]any{})
	if providersResult.IsError {
		t.Fatalf("list_providers failed: %s", mcpErrorText(providersResult))
	}
	providersList, _ := providersPayload["providers"].([]any)
	if len(providersList) == 0 {
		t.Fatalf("list_providers empty: %+v", providersPayload)
	}
	var mock map[string]any
	for _, raw := range providersList {
		entry := raw.(map[string]any)
		if entry["id"] == "mock" {
			mock = entry
		}
	}
	if mock == nil || mock["label"] != "Mock Load Test" || mock["enabled"] != true || mock["status"] != "available" || mock["description"] == "" {
		t.Fatalf("mock provider summary = %+v", mock)
	}
	if modes, ok := mock["modes"].([]any); !ok || len(modes) == 0 {
		t.Fatalf("mock modes = %+v", mock["modes"])
	}

	modelsResult, modelsPayload := callMCPTool(t, session, "list_models", map[string]any{"provider": "mock"})
	if modelsResult.IsError {
		t.Fatalf("list_models failed: %s", mcpErrorText(modelsResult))
	}
	if modelsPayload["provider"] != "mock" {
		t.Fatalf("list_models provider = %+v", modelsPayload)
	}
	models, _ := modelsPayload["models"].([]any)
	if len(models) == 0 {
		t.Fatalf("list_models empty: %+v", modelsPayload)
	}
	firstModel, _ := models[0].(map[string]any)
	if firstModel["provider"] != "mock" || firstModel["id"] == "" {
		t.Fatalf("model = %+v", firstModel)
	}
	disabledResult, _ := callMCPTool(t, session, "list_models", map[string]any{"provider": "does-not-exist"})
	if !disabledResult.IsError || !strings.Contains(mcpErrorText(disabledResult), "is not configured") {
		t.Fatalf("unknown provider = %s", mcpErrorText(disabledResult))
	}
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"mock": map[string]any{"enabled": false}}})
	disabledResult, _ = callMCPTool(t, session, "list_models", map[string]any{"provider": "mock"})
	if !disabledResult.IsError || !strings.Contains(mcpErrorText(disabledResult), "is disabled") {
		t.Fatalf("disabled provider = %s", mcpErrorText(disabledResult))
	}
	// Restore for inspect_provider.
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"mock": map[string]any{"enabled": true}}})

	inspectResult, inspected := callMCPTool(t, session, "inspect_provider", map[string]any{
		"provider": "mock/five-minute-stream",
		"cwd":      t.TempDir(),
	})
	if inspectResult.IsError {
		t.Fatalf("inspect_provider failed: %s", mcpErrorText(inspectResult))
	}
	if inspected["provider"] != "mock" || inspected["enabled"] != true || inspected["status"] != "available" ||
		inspected["selectedModel"] != "five-minute-stream" || inspected["label"] != "Mock Load Test" {
		t.Fatalf("inspect_provider = %+v", inspected)
	}
	if _, ok := inspected["features"].([]any); !ok {
		t.Fatalf("inspect_provider features = %+v", inspected["features"])
	}
	if _, ok := inspected["modes"].([]any); !ok {
		t.Fatalf("inspect_provider modes = %+v", inspected["modes"])
	}
	noCwd, _ := callMCPTool(t, session, "inspect_provider", map[string]any{"provider": "mock"})
	if !noCwd.IsError || !strings.Contains(mcpErrorText(noCwd), "cwd is required") {
		t.Fatalf("inspect_provider without cwd = %s", mcpErrorText(noCwd))
	}
	badFormat, _ := callMCPTool(t, session, "inspect_provider", map[string]any{"provider": "mock/", "cwd": t.TempDir()})
	if !badFormat.IsError || !strings.Contains(mcpErrorText(badFormat), "provider must be") {
		t.Fatalf("inspect_provider bad format = %s", mcpErrorText(badFormat))
	}

	// Profiles preserve configured fields and notes, supporting keyed storage.
	srv.store.SaveDaemonConfig(map[string]any{
		"agentProfiles": map[string]any{
			"Design": map[string]any{
				"provider":     "mock",
				"model":        "five-minute-stream",
				"modeId":       "approval-test",
				"notes":        "Use for UI work.",
				"systemPrompt": "Focus on layout.",
			},
		},
	})
	profilesResult, profilesPayload := callMCPTool(t, session, "list_profiles", map[string]any{})
	if profilesResult.IsError {
		t.Fatalf("list_profiles failed: %s", mcpErrorText(profilesResult))
	}
	profiles, _ := profilesPayload["profiles"].([]any)
	if len(profiles) != 1 {
		t.Fatalf("profiles = %+v", profilesPayload)
	}
	profile := profiles[0].(map[string]any)
	if profile["id"] != "Design" || profile["name"] != "Design" || profile["provider"] != "mock" ||
		profile["notes"] != "Use for UI work." || profile["systemPrompt"] != "Focus on layout." {
		t.Fatalf("profile = %+v", profile)
	}
	if _, has := profile["hasSystemPrompt"]; has {
		t.Fatalf("profile leaked hasSystemPrompt: %+v", profile)
	}
	srv.store.SaveDaemonConfig(map[string]any{"agentProfiles": []any{}})
	_, emptyProfiles := callMCPTool(t, session, "list_profiles", map[string]any{})
	if got, _ := emptyProfiles["profiles"].([]any); len(got) != 0 {
		t.Fatalf("empty profiles = %+v", emptyProfiles)
	}

	// list_pending_permissions reads live pending permissions with normalized requests.
	workspaceID := "ws_perm"
	agentID := "agent_perm"
	status := "running"
	rec := store.AgentRecord{ID: agentID, Provider: "mock", Cwd: t.TempDir(), WorkspaceID: workspaceID, LastStatus: status, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z"}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	sess := &idleStubSession{status: status}
	sess.perms = []map[string]any{{
		"id": "perm-1", "provider": "mock", "name": "MockQuestions", "kind": "question",
		"title": "Need input", "input": map[string]any{"prompt": "Pick one"}, "detail": nil,
	}}
	srv.mu.Lock()
	srv.agents[agentID] = &managedPi{record: rec, session: sess}
	srv.mu.Unlock()
	pendingResult, pendingPayload := callMCPTool(t, session, "list_pending_permissions", map[string]any{})
	if pendingResult.IsError {
		t.Fatalf("list_pending_permissions failed: %s", mcpErrorText(pendingResult))
	}
	permissions, _ := pendingPayload["permissions"].([]any)
	if len(permissions) != 1 {
		t.Fatalf("pending permissions = %+v", pendingPayload)
	}
	entry := permissions[0].(map[string]any)
	if entry["agentId"] != agentID || entry["status"] != status {
		t.Fatalf("pending entry = %+v", entry)
	}
	request := entry["request"].(map[string]any)
	if request["id"] != "perm-1" || request["title"] != "Need input" {
		t.Fatalf("pending request = %+v", request)
	}
	if _, has := request["detail"]; has {
		t.Fatalf("nil detail was not sanitized: %+v", request)
	}
}

type broadcastArchiveTestSession struct {
	*idleStubSession
}

func (s *broadcastArchiveTestSession) ArchiveNative(context.Context, bool) error { return nil }

func TestMCPToolExecutorCapturesDirectAsyncBroadcastAndErrors(t *testing.T) {
	srv, _, _, allPerms := newMCPToolTestServer(t, t.TempDir())
	runtime := srv.mcpServer
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Direct response.
	direct, err := runtime.invokeRPC(ctx, allPerms, "fetch_workspaces_request", nil, nil)
	if err != nil || direct["requestId"] == nil {
		t.Fatalf("direct invokeRPC = %+v err=%v", direct, err)
	}

	// Non-null payload error field.
	if _, err := runtime.invokeRPC(ctx, allPerms, "workspace.create.request", nil, nil); err == nil ||
		!strings.Contains(err.Error(), "workspace.create needs a directory") {
		t.Fatalf("payload error = %v", err)
	}

	// rpc_error.
	if _, err := runtime.invokeRPC(ctx, allPerms, "schedule/inspect", map[string]any{"id": "missing"}, nil); err == nil {
		t.Fatal("rpc_error must surface as a tool error")
	}

	// Async handler: archive_workspace_request answers from a background goroutine.
	dir := t.TempDir()
	_, ws, err := srv.createWorkspaceForDirectory(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	archivedPayload, err := runtime.invokeRPC(ctx, allPerms, "archive_workspace_request", map[string]any{"workspaceId": ws.WorkspaceID}, nil)
	if err != nil {
		t.Fatalf("async archive invokeRPC: %v", err)
	}
	if archivedPayload["workspaceId"] != ws.WorkspaceID || archivedPayload["archivedAt"] == nil {
		t.Fatalf("async archive payload = %+v", archivedPayload)
	}

	// Broadcast reply: archive_agent_request answers via agent_archived broadcast carrying requestId.
	agentID := "agent_broadcast"
	now := "2026-01-01T00:00:00Z"
	rec := store.AgentRecord{ID: agentID, Provider: "mock", Cwd: t.TempDir(), LastStatus: "idle", CreatedAt: now, UpdatedAt: now}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	srv.mu.Lock()
	srv.agents[agentID] = &managedPi{record: rec, session: &broadcastArchiveTestSession{idleStubSession: &idleStubSession{status: "idle"}}}
	srv.mu.Unlock()
	broadcastPayload, err := runtime.invokeRPC(ctx, allPerms, "archive_agent_request", map[string]any{"agentId": agentID}, nil)
	if err != nil {
		t.Fatalf("broadcast archive invokeRPC: %v", err)
	}
	if broadcastPayload["agentId"] != agentID || broadcastPayload["requestId"] == nil {
		t.Fatalf("broadcast reply = %+v", broadcastPayload)
	}

	// No-response handler (terminal_input) completes without hanging or offering a false error.
	noReplyCtx, noReplyCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer noReplyCancel()
	if _, err := runtime.invokeRPC(noReplyCtx, allPerms, "terminal_input", map[string]any{
		"terminalId": "missing", "message": map[string]any{"type": "input", "data": "x"},
	}, nil); err != nil {
		t.Fatalf("no-response invokeRPC: %v", err)
	}

	// A synthetic sink without any reply reports a missing response instead of hanging.
	sink := newMCPCaptureSink()
	if _, err := sink.resultForRequest("unknown"); err == nil || !strings.Contains(err.Error(), "did not receive") {
		t.Fatalf("missing response = %v", err)
	}
}
