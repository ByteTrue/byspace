package protocoldto

import (
	"encoding/json"
	"testing"
)

type generatedDTOExpectation struct {
	name   string
	target any
	raw    string
	check  func(t *testing.T)
}

func TestGeneratedRequestDTOsDecodeWireFields(t *testing.T) {
	policySet := &AccessPolicySetRequest{}
	renameNull := &ProjectRenameRequest{}
	renameAbsent := &ProjectRenameRequest{}
	renameName := &ProjectRenameRequest{}
	hostsList := &HostsListRequest{}
	hostsAbsent := &HostsListRequest{}
	trigger := &ChiefTriggerRequest{}
	tunnelOpen := &TunnelExposureOpenRequest{}
	capture := &CaptureTerminalRequest{}
	captureDefault := &CaptureTerminalRequest{}
	mcpStatus := &McpServerGetStatusRequest{}
	clients := &DaemonClientsListRequest{}
	heartbeatNull := &ConnectionHeartbeatMessage{}
	heartbeatOmitted := &ConnectionHeartbeatMessage{}
	ping := &PingMessage{}
	worktreeList := &BySpaceWorktreeListRequest{}
	terminalList := &ListTerminalsRequest{}
	pin := &WorkspacePinSetRequest{}
	remove := &ProjectRemoveRequest{}

	cases := []generatedDTOExpectation{
		{
			name:   "access policy set optionals",
			target: policySet,
			raw:    `{"type":"access.policy.set.request","requestId":"req_1","mode":"open","relayRequiresAuth":true}`,
			check: func(t *testing.T) {
				if policySet.RequestId != "req_1" || policySet.Mode == nil || *policySet.Mode != "open" ||
					policySet.RelayRequiresAuth == nil || !*policySet.RelayRequiresAuth {
					t.Fatalf("decoded access policy set: %+v", policySet)
				}
			},
		},
		{
			name:   "project rename explicit null",
			target: renameNull,
			raw:    `{"type":"project.rename.request","requestId":"req_2","projectId":"p","customName":null}`,
			check: func(t *testing.T) {
				if renameNull.ProjectId != "p" || !renameNull.CustomName.Present || renameNull.CustomName.Value != nil {
					t.Fatalf("decoded explicit null rename: %+v", renameNull)
				}
			},
		},
		{
			name:   "project rename absent nullable",
			target: renameAbsent,
			raw:    `{"type":"project.rename.request","requestId":"req_3","projectId":"p"}`,
			check: func(t *testing.T) {
				if renameAbsent.CustomName.Present || renameAbsent.CustomName.Value != nil {
					t.Fatalf("decoded absent rename nullable: %+v", renameAbsent)
				}
			},
		},
		{
			name:   "project rename string",
			target: renameName,
			raw:    `{"type":"project.rename.request","requestId":"req_4","projectId":"p","customName":"  New  "}`,
			check: func(t *testing.T) {
				if renameName.CustomName.Value == nil || *renameName.CustomName.Value != "  New  " {
					t.Fatalf("decoded string rename: %+v", renameName.CustomName)
				}
			},
		},
		{
			name:   "hosts list observe",
			target: hostsList,
			raw:    `{"type":"hosts.list.request","requestId":"req_5","observe":true}`,
			check: func(t *testing.T) {
				if hostsList.Observe == nil || !*hostsList.Observe {
					t.Fatalf("decoded observe: %+v", hostsList)
				}
			},
		},
		{
			name:   "hosts list absent observe",
			target: hostsAbsent,
			raw:    `{"type":"hosts.list.request","requestId":"req_6"}`,
			check: func(t *testing.T) {
				if hostsAbsent.Observe != nil {
					t.Fatalf("absent observe should be nil: %+v", hostsAbsent)
				}
			},
		},
		{
			name:   "chief trigger action",
			target: trigger,
			raw:    `{"type":"chief.trigger.request","requestId":"req_7","action":"heartbeat","wait":true}`,
			check: func(t *testing.T) {
				if string(trigger.Action) != "heartbeat" || trigger.Wait == nil || !*trigger.Wait {
					t.Fatalf("decoded chief trigger: %+v", trigger)
				}
			},
		},
		{
			name:   "tunnel exposure open optionals",
			target: tunnelOpen,
			raw:    `{"type":"tunnel.exposure.open.request","requestId":"req_8","providerId":"cloudflare","host":"localhost","port":8080,"label":"web"}`,
			check: func(t *testing.T) {
				if tunnelOpen.ProviderId != "cloudflare" || tunnelOpen.Host != "localhost" || tunnelOpen.Port != 8080 ||
					tunnelOpen.Id != nil || tunnelOpen.Label == nil || *tunnelOpen.Label != "web" || tunnelOpen.Slug != nil {
					t.Fatalf("decoded tunnel open: %+v", tunnelOpen)
				}
			},
		},
		{
			name:   "terminal capture explicit false",
			target: capture,
			raw:    `{"type":"terminal.capture.request","requestId":"req_9","terminalId":"term_1","start":2,"end":4,"stripAnsi":false}`,
			check: func(t *testing.T) {
				if capture.TerminalId != "term_1" || capture.Start == nil || *capture.Start != 2 ||
					capture.End == nil || *capture.End != 4 || capture.StripAnsi == nil || *capture.StripAnsi {
					t.Fatalf("decoded capture: %+v", capture)
				}
			},
		},
		{
			name:   "terminal capture omitted default pointer",
			target: captureDefault,
			raw:    `{"type":"terminal.capture.request","requestId":"req_10","terminalId":"term_1"}`,
			check: func(t *testing.T) {
				if captureDefault.StripAnsi != nil || captureDefault.Start != nil || captureDefault.End != nil {
					t.Fatalf("absent capture optionals should be nil: %+v", captureDefault)
				}
			},
		},
		{
			name:   "mcp server status observe",
			target: mcpStatus,
			raw:    `{"type":"mcp_server.get_status.request","requestId":"req_11","observe":true}`,
			check: func(t *testing.T) {
				if mcpStatus.Observe == nil || !*mcpStatus.Observe {
					t.Fatalf("decoded mcp status: %+v", mcpStatus)
				}
			},
		},
		{
			name:   "daemon clients list flags",
			target: clients,
			raw:    `{"type":"daemon.clients.list.request","requestId":"req_12","observe":true,"includeInternal":true}`,
			check: func(t *testing.T) {
				if clients.Observe == nil || !*clients.Observe || clients.IncludeInternal == nil || !*clients.IncludeInternal {
					t.Fatalf("decoded daemon clients: %+v", clients)
				}
			},
		},
		{
			name:   "connection heartbeat explicit nulls",
			target: heartbeatNull,
			raw:    `{"type":"connection_heartbeat","focusedAgentId":null,"focusedTerminalId":null,"lastActivityAt":"now","appVisible":false}`,
			check: func(t *testing.T) {
				if !heartbeatNull.FocusedAgentId.Present || heartbeatNull.FocusedAgentId.Value != nil ||
					!heartbeatNull.FocusedTerminalId.Present || heartbeatNull.FocusedTerminalId.Value != nil ||
					heartbeatNull.AppVisible {
					t.Fatalf("decoded heartbeat nulls: %+v", heartbeatNull)
				}
			},
		},
		{
			name:   "connection heartbeat omitted terminal",
			target: heartbeatOmitted,
			raw:    `{"type":"connection_heartbeat","focusedAgentId":"agent_1","lastActivityAt":"now","appVisible":true}`,
			check: func(t *testing.T) {
				if !heartbeatOmitted.FocusedAgentId.Present || heartbeatOmitted.FocusedAgentId.Value == nil ||
					*heartbeatOmitted.FocusedAgentId.Value != "agent_1" ||
					heartbeatOmitted.FocusedTerminalId.Present ||
					heartbeatOmitted.FocusedTerminalId.Value != nil || !heartbeatOmitted.AppVisible {
					t.Fatalf("decoded heartbeat omitted terminal: %+v", heartbeatOmitted)
				}
			},
		},
		{
			name:   "ping timestamp",
			target: ping,
			raw:    `{"type":"ping","requestId":"req_13","connectionSentAt":1234}`,
			check: func(t *testing.T) {
				if ping.ConnectionSentAt == nil || *ping.ConnectionSentAt != 1234 {
					t.Fatalf("decoded ping: %+v", ping)
				}
			},
		},
		{
			name:   "worktree list optional cwd",
			target: worktreeList,
			raw:    `{"type":"workspace.worktree.list.request","requestId":"req_14","repoRoot":"/repo"}`,
			check: func(t *testing.T) {
				if worktreeList.Cwd != nil || worktreeList.RepoRoot == nil || *worktreeList.RepoRoot != "/repo" {
					t.Fatalf("decoded worktree list: %+v", worktreeList)
				}
			},
		},
		{
			name:   "terminal list optional cwd",
			target: terminalList,
			raw:    `{"type":"terminal.list.request","requestId":"req_15","cwd":"/repo","workspaceId":"ws_1"}`,
			check: func(t *testing.T) {
				if terminalList.Cwd == nil || *terminalList.Cwd != "/repo" ||
					terminalList.WorkspaceId == nil || *terminalList.WorkspaceId != "ws_1" {
					t.Fatalf("decoded terminal list: %+v", terminalList)
				}
			},
		},
		{
			name:   "workspace pin",
			target: pin,
			raw:    `{"type":"workspace.pin.set.request","requestId":"req_16","workspaceId":"ws_1","pinned":true}`,
			check: func(t *testing.T) {
				if pin.WorkspaceId != "ws_1" || !pin.Pinned || pin.RequestId != "req_16" {
					t.Fatalf("decoded workspace pin: %+v", pin)
				}
			},
		},
		{
			name:   "project remove",
			target: remove,
			raw:    `{"type":"project.remove.request","requestId":"req_17","projectId":"prj_1"}`,
			check: func(t *testing.T) {
				if remove.ProjectId != "prj_1" || remove.RequestId != "req_17" {
					t.Fatalf("decoded project remove: %+v", remove)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := json.Unmarshal([]byte(tc.raw), tc.target); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			tc.check(t)
		})
	}
}
