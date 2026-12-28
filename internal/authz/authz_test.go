package authz

import (
	"slices"
	"strings"
	"testing"
)

// Permissions are semantic, not namespaced: a new RPC inherits the right requirement by what it
// does rather than by where its name starts.
func TestSemanticPermissions(t *testing.T) {
	reader := New([]string{"workspace.read"})
	if !reader.AllowsInbound("chief.inbox.list.request") || !reader.AllowsOutbound("chief.inbox.list.response") {
		t.Fatal("workspace.read should allow reading the Chief inbox")
	}
	empty := New(nil)
	if empty.AllowsInbound("chief.inbox.list.request") || empty.AllowsOutbound("chief.inbox.list.response") {
		t.Fatal("Chief inbox requires workspace.read")
	}
	workspaceWriter := New([]string{"workspace.write"})
	if reader.AllowsInbound("chief.inbox.ack.request") || reader.AllowsOutbound("chief.inbox.ack.response") || !workspaceWriter.AllowsInbound("chief.inbox.ack.request") || !workspaceWriter.AllowsOutbound("chief.inbox.ack.response") {
		t.Fatal("only workspace.write can acknowledge Chief inbox reviews")
	}
	if !workspaceWriter.AllowsInbound("agent.create.request") {
		t.Fatal("workspace.write should allow creating an agent")
	}
	if workspaceWriter.AllowsInbound("daemon.config.get.request") {
		t.Fatal("workspace.write must not allow reading daemon configuration")
	}
}

func TestProviderCatalogReadableWithWorkspaceRead(t *testing.T) {
	workspace := New([]string{"workspace.read"})
	daemon := New([]string{"daemon.read"})
	for _, messageType := range []string{
		"provider.availability.list.request",
		"provider.models.list.request",
	} {
		if !workspace.AllowsInbound(messageType) || !daemon.AllowsInbound(messageType) {
			t.Errorf("workspace.read and daemon.read should allow %s", messageType)
		}
	}
	for _, messageType := range []string{
		"provider.availability.list.response",
		"provider.models.list.response",
	} {
		if !workspace.AllowsOutbound(messageType) || !daemon.AllowsOutbound(messageType) {
			t.Errorf("workspace.read and daemon.read should allow %s", messageType)
		}
	}
	for _, messageType := range []string{
		"daemon.config.get.request",
		"daemon.update.get_state.request",
		"daemon.get_status.request",
		"diagnostics.request",
		"provider.snapshot.get.request",
		"provider.modes.list.request",
		"provider.features.list.request",
	} {
		if workspace.AllowsInbound(messageType) {
			t.Errorf("workspace.read must not allow %s", messageType)
		}
		if !daemon.AllowsInbound(messageType) {
			t.Errorf("daemon.read should still allow %s", messageType)
		}
	}
	for _, messageType := range []string{
		"daemon.config.get.response",
		"daemon.update.get_state.response",
		"daemon.get_status.response",
		"diagnostics.response",
		"provider.snapshot.get.response",
		"provider.modes.list.response",
		"provider.features.list.response",
	} {
		if workspace.AllowsOutbound(messageType) {
			t.Errorf("workspace.read must not allow %s", messageType)
		}
		if !daemon.AllowsOutbound(messageType) {
			t.Errorf("daemon.read should still allow %s", messageType)
		}
	}
}

func TestAgentProfileDiscoveryRequiresLaunchOrConfigAccess(t *testing.T) {
	for _, tc := range []struct {
		permission string
		allow      bool
	}{
		{"workspace.read", false},
		{"workspace.write", true},
		{"daemon.read", true},
	} {
		a := New([]string{tc.permission})
		if a.AllowsInbound("agent.profile.list.request") != tc.allow || a.AllowsOutbound("agent.profile.list.response") != tc.allow {
			t.Errorf("profile discovery with %s: want access %t", tc.permission, tc.allow)
		}
	}
}

// The owner holds everything, which is what keeps a local connection working unchanged.
func TestOwnerAllowsEverything(t *testing.T) {
	owner := NewOwner()
	for messageType := range InboundPermission {
		if !owner.AllowsInbound(messageType) {
			t.Fatalf("owner denied %q", messageType)
		}
	}
	for messageType := range OutboundPermission {
		if !owner.AllowsOutbound(messageType) {
			t.Fatalf("owner denied outbound %q", messageType)
		}
	}
}

// Denying unknown operations is deliberate: an unclassified message type is either a new RPC
// nobody classified or a typo, and defaulting to "allowed" turns either into an open door.
func TestUnknownOperationIsDenied(t *testing.T) {
	owner := NewOwner()
	if owner.AllowsInbound("some.unknown.request") {
		t.Fatal("an unknown inbound type must be denied")
	}
	if owner.AllowsOutbound("some.unknown.response") {
		t.Fatal("an unknown outbound type must be denied")
	}
}

// A principal with no permissions can still render: the unrestricted messages are exactly the
// ones a client needs to connect, query state and keep itself alive.
func TestEmptyPermissionsStillAllowsUnrestricted(t *testing.T) {
	empty := New(nil)
	for _, messageType := range []string{"ping", "connection_heartbeat"} {
		if !InboundUnrestricted[messageType] {
			continue
		}
		if !empty.AllowsInbound(messageType) {
			t.Fatalf("%q must be unrestricted", messageType)
		}
	}
	if empty.AllowsInbound("agent.create.request") {
		t.Fatal("creating an agent requires workspace.write")
	}
}

func TestParsePermissions(t *testing.T) {
	got, err := ParsePermissions([]string{"workspace.read", "workspace.read", "daemon.read"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("expected dedupe, got %v", got)
	}
	if _, err := ParsePermissions([]string{"workspace.read", "not.a.permission"}); err == nil {
		t.Fatal("an unknown permission must be rejected, not ignored")
	}
}

func TestPermissionAdmissionUsesWorkspaceWriteForBothDirections(t *testing.T) {
	for _, tc := range []struct {
		name        string
		permissions []string
		canRespond  bool
		canList     bool
	}{
		{name: "none"},
		{name: "reader", permissions: []string{"workspace.read"}, canList: true},
		{name: "writer-only CLI", permissions: []string{"workspace.write"}, canRespond: true},
		{name: "agent CLI", permissions: []string{"workspace.read", "workspace.write"}, canRespond: true, canList: true},
		{name: "daemon manager", permissions: []string{"daemon.manage"}},
		{name: "owner CLI", permissions: OwnerPermissions(), canRespond: true, canList: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := New(tc.permissions)
			if got := a.AllowsInbound("agent.permission.respond.request"); got != tc.canRespond {
				t.Errorf("permission response request allowed=%v, want %v", got, tc.canRespond)
			}
			if got := a.AllowsOutbound("agent.permission.respond.response"); got != tc.canRespond {
				t.Errorf("permission admission ACK allowed=%v, want %v", got, tc.canRespond)
			}
			if got := a.AllowsInbound("agent.list.request"); got != tc.canList {
				t.Errorf("permit ls request allowed=%v, want %v", got, tc.canList)
			}
			if got := a.AllowsOutbound("agent.list.response"); got != tc.canList {
				t.Errorf("permit ls response allowed=%v, want %v", got, tc.canList)
			}
		})
	}
}

func TestPermissionClassificationTablesAreConsistent(t *testing.T) {
	requireValid := func(t *testing.T, table string, messageType string, permissions []string) {
		t.Helper()
		if len(permissions) == 0 {
			t.Errorf("%s[%q] has no permission requirement", table, messageType)
		}
		for _, permission := range permissions {
			if !IsDaemonPermission(permission) {
				t.Errorf("%s[%q] uses unknown permission %q", table, messageType, permission)
			}
		}
	}
	for messageType, permissions := range InboundPermission {
		requireValid(t, "InboundPermission", messageType, permissions)
	}
	for messageType, permissions := range OutboundPermission {
		requireValid(t, "OutboundPermission", messageType, permissions)
	}

	// Inbound requests, responses, and unsolicited events have distinct classifications.
	tables := []struct {
		name string
		keys map[string]bool
	}{
		{"InboundPermission", mapKeys(InboundPermission)},
		{"InboundUnrestricted", mapKeys(InboundUnrestricted)},
		{"OutboundPermission", mapKeys(OutboundPermission)},
		{"OutboundUnrestricted", mapKeys(OutboundUnrestricted)},
	}
	for i := 0; i < len(tables); i++ {
		for j := i + 1; j < len(tables); j++ {
			for messageType := range tables[i].keys {
				if tables[j].keys[messageType] {
					t.Errorf("%q appears in both %s and %s", messageType, tables[i].name, tables[j].name)
				}
			}
		}
	}

	// Requests meant to answer with a response type must keep the same authority in both
	// directions. One-way requests and status-ack requests are listed explicitly.
	noPairedResponse := map[string]bool{
		"connection_heartbeat":      true,
		"hosts.link.ack.request":    true,
		"hosts.route.close.request": true,
		"hosts.route.frame.request": true,
	}
	responseExtras := map[string][]string{
		// An explicit quota refresh is authorized by daemon.manage before dispatch; the
		// same caller must also receive the refreshed report.
		"provider.usage.list.response": {"daemon.manage"},
	}
	for requestType := range InboundPermission {
		responseType, hasPair := pairedResponseType(requestType)
		if !hasPair {
			if !noPairedResponse[requestType] {
				t.Errorf("request %q has no paired response rule; map its response type or list it as one-way", requestType)
			}
			continue
		}
		if noPairedResponse[requestType] {
			if _, exists := OutboundPermission[responseType]; exists {
				t.Errorf("request %q is listed as one-way but has classified response %q", requestType, responseType)
			}
			continue
		}
		requestPermissions := InboundPermission[requestType]
		responsePermissions, ok := OutboundPermission[responseType]
		if !ok {
			t.Errorf("request %q is classified but its response %q is not", requestType, responseType)
			continue
		}
		for _, permission := range requestPermissions {
			if !slices.Contains(responsePermissions, permission) {
				t.Errorf("response %q permissions %v are missing request %q permission %q", responseType, responsePermissions, requestType, permission)
			}
		}
		for _, permission := range responsePermissions {
			if slices.Contains(requestPermissions, permission) || slices.Contains(responseExtras[responseType], permission) {
				continue
			}
			t.Errorf("response %q adds unrelated permission %q beyond request %q permissions %v", responseType, permission, requestType, requestPermissions)
		}
	}
}

func pairedResponseType(requestType string) (string, bool) {
	switch requestType {
	case "ping":
		return "pong", true
	case "push.register.request":
		return "push.register.response", true
	case "agent.clear_attention.request":
		return "agent.clear_attention.response", true
	case "push.unregister.request":
		return "push.unregister.response", true
	}
	if strings.HasSuffix(requestType, ".request") {
		return strings.TrimSuffix(requestType, ".request") + ".response", true
	}
	return "", false
}

func mapKeys[T any](values map[string]T) map[string]bool {
	out := make(map[string]bool, len(values))
	for key := range values {
		out[key] = true
	}
	return out
}

func TestResolvedPermissionEventStaysReadableByWorkspaceReaders(t *testing.T) {
	for _, messageType := range []string{"agent.permission.requested", "agent_permission_resolved"} {
		reader := New([]string{"workspace.read"})
		if !reader.AllowsOutbound(messageType) {
			t.Errorf("workspace.read must receive %s", messageType)
		}
	}
}

func TestStashResponsesUseWriteAuthority(t *testing.T) {
	writer := New([]string{"workspace.write"})
	reader := New([]string{"workspace.read"})
	for _, messageType := range []string{"checkout.stash.save.response", "checkout.stash.pop.response"} {
		if !writer.AllowsOutbound(messageType) {
			t.Errorf("workspace.write must receive %s", messageType)
		}
		if reader.AllowsOutbound(messageType) {
			t.Errorf("workspace.read must not receive %s", messageType)
		}
	}
}

func TestMCPChangedEventsUseOutboundAuthority(t *testing.T) {
	owner := NewOwner()
	for _, messageType := range []string{"mcp_server.status.changed", "mcp_server.access.changed"} {
		if owner.AllowsInbound(messageType) {
			t.Errorf("outbound event %s must not be classified inbound", messageType)
		}
	}
	reader := New([]string{"workspace.read"})
	if reader.AllowsOutbound("mcp_server.status.changed") || reader.AllowsOutbound("mcp_server.access.changed") {
		t.Fatal("workspace.read must not receive MCP Server status or access events")
	}
	daemonReader := New([]string{"daemon.read"})
	if !daemonReader.AllowsOutbound("mcp_server.status.changed") || daemonReader.AllowsOutbound("mcp_server.access.changed") {
		t.Fatal("daemon.read should receive MCP Server status, not access changes")
	}
	tunnelManager := New([]string{"tunnel.manage"})
	if !tunnelManager.AllowsOutbound("mcp_server.status.changed") || tunnelManager.AllowsOutbound("mcp_server.access.changed") {
		t.Fatal("tunnel.manage should receive MCP Server status, not access changes")
	}
	accessManager := New([]string{"access.manage"})
	if accessManager.AllowsOutbound("mcp_server.status.changed") || !accessManager.AllowsOutbound("mcp_server.access.changed") {
		t.Fatal("access.manage should receive MCP Server access changes, not status")
	}
}

func TestProviderUsageRefreshResponseAllowsManager(t *testing.T) {
	manager := New([]string{"daemon.manage"})
	if !manager.AllowsRequest("provider.usage.list.request", []byte(`{"refresh":true}`)) {
		t.Fatal("daemon.manage should allow explicit quota refresh")
	}
	if !manager.AllowsOutbound("provider.usage.list.response") {
		t.Fatal("daemon.manage should receive the refreshed quota response")
	}
	workspaceReader := New([]string{"workspace.read"})
	if workspaceReader.AllowsOutbound("provider.usage.list.response") {
		t.Fatal("workspace.read must not receive provider quota data")
	}
}

func TestPasswordChangeRequiresBothManagementGrants(t *testing.T) {
	const request = "daemon.auth.password.set.request"
	for _, tc := range []struct {
		name   string
		grants []string
		allow  bool
	}{
		{"neither", nil, false},
		{"daemon only", []string{"daemon.manage"}, false},
		{"access only", []string{"access.manage"}, false},
		{"both", []string{"daemon.manage", "access.manage"}, true},
		{"owner", OwnerPermissions(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := New(tc.grants)
			if a.AllowsInbound(request) != tc.allow {
				t.Errorf("AllowsInbound: want allowed=%t", tc.allow)
			}
			if a.AllowsRequest(request, nil) != tc.allow {
				t.Errorf("AllowsRequest: want allowed=%t", tc.allow)
			}
			if a.AllowsOutbound("daemon.auth.password.set.response") != tc.allow {
				t.Errorf("password response: want allowed=%t", tc.allow)
			}
		})
	}
}

func TestListIsStable(t *testing.T) {
	a := New([]string{"workspace.write", "daemon.read"})
	got := a.List()
	if len(got) != 2 {
		t.Fatalf("got %v", got)
	}
	// Protocol order, not insertion order: two runs must agree.
	if got[0] != "daemon.read" || got[1] != "workspace.write" {
		t.Fatalf("unstable order: %v", got)
	}
}
