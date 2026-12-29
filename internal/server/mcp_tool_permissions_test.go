package server

import (
	"context"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/authz"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The real /mcp catalog, the definitions compiled into the server, the permission rules and the
// authorization table must describe the same tools and authority. A tool added without a rule,
// a rule left behind after a tool is removed, or a permission/read-only classification that
// disagrees with the operation's authorization entry all fail here.
func TestMCPToolPermissionsMatchAuthorizationTable(t *testing.T) {
	srv, ts, token, _ := newMCPToolTestServer(t, t.TempDir())
	session, closeSession := connectMCPToolClient(t, ts.URL+"/mcp", token)
	listed, err := session.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	registered := make([]string, 0, len(listed.Tools))
	registeredReadOnly := make(map[string]bool, len(listed.Tools))
	for _, tool := range listed.Tools {
		registered = append(registered, tool.Name)
		registeredReadOnly[tool.Name] = tool.Annotations != nil && tool.Annotations.ReadOnlyHint
	}
	closeSession()
	sort.Strings(registered)

	problems := validateMCPToolPermissions(registered, mcpToolDefs(), mcpToolPermissionRules, authz.InboundPermission, authz.DaemonPermissions)
	if len(problems) != 0 {
		t.Fatalf("MCP tool permission mapping drift:\n  %s", strings.Join(problems, "\n  "))
	}
	for _, def := range mcpToolDefs() {
		if registeredReadOnly[def.name] != def.readOnly {
			t.Fatalf("registered tool %q readOnly=%t, want %t", def.name, registeredReadOnly[def.name], def.readOnly)
		}
	}

	// Every permission filters the real endpoint down to exactly the tools declared for it.
	for _, permission := range authz.DaemonPermissions {
		_, permissionToken, err := srv.mcpServer.createToken("audit-"+permission, []string{permission}, nil, authz.OwnerPermissions())
		if err != nil {
			t.Fatal(err)
		}
		permissionSession, closePermission := connectMCPToolClient(t, ts.URL+"/mcp", permissionToken)
		got := mcpToolNames(t, permissionSession)
		closePermission()
		want := make([]string, 0)
		for _, def := range mcpToolDefs() {
			if def.permission == permission && def.name != "respond_to_permission" {
				want = append(want, def.name)
			}
		}
		sort.Strings(want)
		if !slices.Equal(got, want) {
			t.Fatalf("%s tools = %v, want %v", permission, got, want)
		}
	}
}

func TestMCPToolPermissionGuardRejectsCounterexamples(t *testing.T) {
	registered := make([]string, 0, len(mcpToolPermissionRules))
	for name := range mcpToolPermissionRules {
		registered = append(registered, name)
	}
	sort.Strings(registered)
	defs := mcpToolDefs()
	base := validateMCPToolPermissions(registered, defs, mcpToolPermissionRules, authz.InboundPermission, authz.DaemonPermissions)
	if len(base) != 0 {
		t.Fatalf("valid catalog reported problems: %v", base)
	}

	missing := cloneMCPPermissionRules(mcpToolPermissionRules)
	delete(missing, "list_workspaces")
	if problems := validateMCPToolPermissions(registered, defs, missing, authz.InboundPermission, authz.DaemonPermissions); !containsProblem(problems, "missing permission mapping") {
		t.Fatalf("missing mapping was not rejected: %v", problems)
	}

	orphan := cloneMCPPermissionRules(mcpToolPermissionRules)
	orphan["orphan_tool"] = mcpToolPermissionRule{permission: "workspace.read", operations: []string{"workspace.list.request"}}
	if problems := validateMCPToolPermissions(registered, defs, orphan, authz.InboundPermission, authz.DaemonPermissions); !containsProblem(problems, "orphan permission mapping") {
		t.Fatalf("orphan mapping entry was not rejected: %v", problems)
	}

	wrongPermission := cloneMCPPermissionRules(mcpToolPermissionRules)
	wrongPermission["create_workspace"] = mcpToolPermissionRule{permission: "workspace.write", operations: []string{"workspace.create.request"}}
	if problems := validateMCPToolPermissions(registered, defs, wrongPermission, authz.InboundPermission, authz.DaemonPermissions); !containsProblem(problems, "classification mismatch") {
		t.Fatalf("permission change was not rejected: %v", problems)
	}

	wrongReadOnly := append([]mcpToolDefinition(nil), defs...)
	for i := range wrongReadOnly {
		if wrongReadOnly[i].name == "list_workspaces" {
			wrongReadOnly[i].readOnly = false
		}
	}
	if problems := validateMCPToolPermissions(registered, wrongReadOnly, mcpToolPermissionRules, authz.InboundPermission, authz.DaemonPermissions); !containsProblem(problems, "classification mismatch") {
		t.Fatalf("read-only classification change was not rejected: %v", problems)
	}

	unknownPermission := cloneMCPPermissionRules(mcpToolPermissionRules)
	unknownPermission["list_hosts"] = mcpToolPermissionRule{permission: "daemon.owner", operations: []string{"hosts.list.request"}}
	if problems := validateMCPToolPermissions(registered, defs, unknownPermission, authz.InboundPermission, authz.DaemonPermissions); !containsProblem(problems, "classification mismatch") {
		t.Fatalf("unknown permission was not rejected: %v", problems)
	}

	opMismatch := append([]mcpToolDefinition(nil), defs...)
	for i := range opMismatch {
		if opMismatch[i].name == "list_hosts" {
			opMismatch[i].permission = "workspace.read"
		}
	}
	if problems := validateMCPToolPermissions(registered, opMismatch, mcpToolPermissionRules, authz.InboundPermission, authz.DaemonPermissions); !containsProblem(problems, "classification mismatch") {
		t.Fatalf("definition permission mismatch was not rejected: %v", problems)
	}

	// Both the definition and the mapping agree on a valid permission, but the operation's
	// authorization entry still requires daemon.read.
	authzRules := cloneMCPPermissionRules(mcpToolPermissionRules)
	authzRules["list_hosts"] = mcpToolPermissionRule{permission: "workspace.read", operations: []string{"hosts.list.request"}, readOnly: true}
	authzDefs := append([]mcpToolDefinition(nil), defs...)
	for i := range authzDefs {
		if authzDefs[i].name == "list_hosts" {
			authzDefs[i].permission = "workspace.read"
		}
	}
	if problems := validateMCPToolPermissions(registered, authzDefs, authzRules, authz.InboundPermission, authz.DaemonPermissions); !containsProblem(problems, "not accepted by authorization") {
		t.Fatalf("authorization table mismatch was not rejected: %v", problems)
	}
}

func cloneMCPPermissionRules(source map[string]mcpToolPermissionRule) map[string]mcpToolPermissionRule {
	out := make(map[string]mcpToolPermissionRule, len(source))
	for name, rule := range source {
		out[name] = mcpToolPermissionRule{
			permission: rule.permission,
			operations: slices.Clone(rule.operations),
			readOnly:   rule.readOnly,
		}
	}
	return out
}

func containsProblem(problems []string, need string) bool {
	for _, problem := range problems {
		if strings.Contains(problem, need) {
			return true
		}
	}
	return false
}

func TestMCPCredentialPermissionValidationMirrorsAuthz(t *testing.T) {
	for _, permission := range authz.DaemonPermissions {
		if !isValidMCPPermission(permission) {
			t.Error("MCP credential validation rejects daemon permission", permission)
		}
	}
	for _, permission := range []string{"", "workspace", "workspace.owner", "daemon.read;access.manage"} {
		if isValidMCPPermission(permission) {
			t.Errorf("MCP credential validation accepts unknown permission %q", permission)
		}
	}
}
