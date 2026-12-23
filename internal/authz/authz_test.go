package authz

import "testing"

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
	if !workspaceWriter.AllowsInbound("create_agent_request") {
		t.Fatal("workspace.write should allow creating an agent")
	}
	if workspaceWriter.AllowsInbound("get_daemon_config_request") {
		t.Fatal("workspace.write must not allow reading daemon configuration")
	}
}

func TestProviderCatalogReadableWithWorkspaceRead(t *testing.T) {
	workspace := New([]string{"workspace.read"})
	daemon := New([]string{"daemon.read"})
	for _, messageType := range []string{
		"list_available_providers_request",
		"list_provider_models_request",
	} {
		if !workspace.AllowsInbound(messageType) || !daemon.AllowsInbound(messageType) {
			t.Errorf("workspace.read and daemon.read should allow %s", messageType)
		}
	}
	for _, messageType := range []string{
		"list_available_providers_response",
		"list_provider_models_response",
	} {
		if !workspace.AllowsOutbound(messageType) || !daemon.AllowsOutbound(messageType) {
			t.Errorf("workspace.read and daemon.read should allow %s", messageType)
		}
	}
	for _, messageType := range []string{
		"get_daemon_config_request",
		"daemon.update.get_state.request",
		"daemon.get_status.request",
		"diagnostics.request",
		"get_providers_snapshot_request",
		"list_provider_modes_request",
		"list_provider_features_request",
	} {
		if workspace.AllowsInbound(messageType) {
			t.Errorf("workspace.read must not allow %s", messageType)
		}
		if !daemon.AllowsInbound(messageType) {
			t.Errorf("daemon.read should still allow %s", messageType)
		}
	}
	for _, messageType := range []string{
		"get_daemon_config_response",
		"daemon.update.get_state.response",
		"daemon.get_status.response",
		"diagnostics.response",
		"get_providers_snapshot_response",
		"list_provider_modes_response",
		"list_provider_features_response",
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
	if empty.AllowsInbound("create_agent_request") {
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
			if got := a.AllowsInbound("fetch_agents_request"); got != tc.canList {
				t.Errorf("permit ls request allowed=%v, want %v", got, tc.canList)
			}
			if got := a.AllowsOutbound("fetch_agents_response"); got != tc.canList {
				t.Errorf("permit ls response allowed=%v, want %v", got, tc.canList)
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
