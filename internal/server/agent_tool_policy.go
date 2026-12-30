package server

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"os"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/protocol/protocoldto"
	"github.com/ByteTrue/byspace/internal/store"
)

const (
	executionNone     = "none"
	executionReadOnly = "read-only"
)

func piToolRestrictionsAvailable() bool {
	return strings.TrimSpace(os.Getenv("BYSPACE_PI_EXTENSION_PATH")) == ""
}

// These are execution limits, not permission decisions. Never translate
// preapproval or unmatched permission requests into a tool allowlist.
func (req createAgentRequest) toolExecution() (string, error) {
	if req.BadToolPolicy != nil || (req.LaunchSelection != nil && req.LaunchSelection.BadToolPolicy != nil) {
		return "", errors.New("tool policy must be supplied in config.toolPolicy")
	}
	raw := req.Config.ToolPolicy
	if raw == nil {
		return "", nil
	}
	var policy protocoldto.ToolPolicy
	if err := jsonv2.Unmarshal(raw, &policy, jsonv2.RejectUnknownMembers(true)); err != nil || (policy.Execution != executionNone && policy.Execution != executionReadOnly) {
		return "", errors.New("invalid or unsupported tool policy: expected only execution none or read-only")
	}
	if req.OutputSchema != nil || len(req.Config.MCPServers) > 0 || len(req.Env) > 0 {
		return "", errors.New("tool policy cannot be combined with an output schema, MCP servers or environment overrides")
	}
	return policy.Execution, nil
}

func checkToolPolicyProvider(protocol sdk.Protocol) error {
	if protocol != sdk.ProtocolPiRPC || !providers.CapabilitiesForProtocol(protocol).ToolPolicy || !piToolRestrictionsAvailable() {
		return errors.New("tool policy requires Pi RPC with the built-in BySpace guard")
	}
	return nil
}

func toolExecution(rec store.AgentRecord) string {
	if rec.Config == nil {
		return ""
	}
	return rec.Config.ToolExecution
}
