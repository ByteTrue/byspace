package providers

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/execres"
)

// ManagedSession is the unified runtime interface implemented by every agent provider host
// (Pi, Claude Code, Codex app-server, OpenCode, and any ACP agent).
type ManagedSession interface {
	Status() string
	Timeline() []sdk.TimelineEntry
	SeedTimeline(entries []sdk.TimelineEntry)
	StreamSeq() int
	Usage(ctx context.Context) *sdk.AgentUsage
	// TurnToken identifies the turn that currently owns the session, so a late completion
	// event from a previous turn can be discarded instead of ending the new one.
	TurnToken() string
	LastError() string
	ActiveTurn() (string, string)
	LastAssistantText() string
	SetNextOptimisticMessageID(id string)
	Prompt(ctx context.Context, message string, images []sdk.ImageContent) error
	Steer(ctx context.Context, message string, images []sdk.ImageContent) error
	Abort(ctx context.Context) error
	WaitForFinish(ctx context.Context) error
	GetState(ctx context.Context) (*sdk.SessionState, error)
	SetModel(ctx context.Context, provider, modelID string) (*sdk.Model, error)
	SetThinkingLevel(ctx context.Context, level string) error
	GetCommands(ctx context.Context) ([]sdk.SlashCommand, error)
	PendingPermissions() []map[string]any
	RespondToPermission(requestID string, resp map[string]any) error
	ListSubagents(parentAgentID string) []sdk.SubagentDescriptor
	GetSubagent(parentAgentID, subagentID string) (sdk.SubagentDescriptor, bool)
	OnEvent(fn func(map[string]any)) func()
	// AppendTimelineItem stores one item in the session's own timeline and returns the entry, without
	// broadcasting it. The daemon emits the timeline event itself, so this cannot re-enter the event
	// loop. The entry carries no turn id: the daemon uses it for rows that belong to no turn, such as
	// the system-error row a failed turn leaves behind.
	AppendTimelineItem(item sdk.TimelineItem) sdk.TimelineEntry
	Close() error
}

// ModeDefinition describes a selectable provider mode (e.g. plan, default, auto, build).
type ModeDefinition = sdk.ModeDefinition

// DecorateModes preserves the runtime inventory and inherits metadata only for matching IDs.
func DecorateModes(modes, definitions []ModeDefinition) []ModeDefinition {
	decorated := append([]ModeDefinition{}, modes...)
	for i := range decorated {
		mode := &decorated[i]
		for _, definition := range definitions {
			if mode.ID != definition.ID {
				continue
			}
			if mode.Icon == "" {
				mode.Icon = definition.Icon
			}
			if mode.ColorTier == "" {
				mode.ColorTier = definition.ColorTier
			}
			if mode.PermissionTier == "" {
				mode.PermissionTier = definition.PermissionTier
			}
			if !mode.UnattendedExplicit && !mode.IsUnattended {
				mode.IsUnattended = definition.IsUnattended
			}
			break
		}
	}
	return decorated
}

// FeatureDefinition describes a provider toggle/select feature.
type FeatureDefinition struct {
	ID           string               `json:"id"`
	Label        string               `json:"label"`
	Description  string               `json:"description,omitempty"`
	Kind         string               `json:"type"` // "toggle" | "select"
	DefaultValue any                  `json:"value"`
	Options      []sdk.ThinkingOption `json:"options,omitempty"`
}

type CatalogRefreshMode string

const (
	CatalogRefreshBackground CatalogRefreshMode = "background"
	CatalogRefreshOnDemand   CatalogRefreshMode = "on_demand"
)

// ProviderSpec defines a built-in or custom agent provider.
type ProviderSpec struct {
	ID             string
	Label          string
	Description    string
	Binary         string
	DefaultArgs    []string
	Protocol       sdk.Protocol
	CatalogRefresh CatalogRefreshMode // Empty means background.
	DefaultModeID  any
	Modes          []ModeDefinition
	Features       []FeatureDefinition
	Models         []sdk.CatalogModel
	// genericACP marks the placeholder spec used until a real ACP adapter is resolved.
	genericACP bool
	acpPreset  string // Behavior of the resolved base, never the public selection.
}

func (spec ProviderSpec) CatalogRefreshPolicy() CatalogRefreshMode {
	if spec.CatalogRefresh == "" {
		return CatalogRefreshBackground
	}
	return spec.CatalogRefresh
}

// isProviderLaunchAvailable checks presence without executing a launcher before discovery.
func isProviderLaunchAvailable(cfg LaunchConfig) bool {
	spec, command, _, err := ProviderCommandForLaunch(cfg)
	if err != nil {
		return false
	}
	if spec.Protocol == "opencode-http" {
		if strings.HasPrefix(command, "http://") || strings.HasPrefix(command, "https://") {
			return true
		}
		command = strings.TrimSuffix(command, " acp")
	}
	resolved := execres.LookupEnv(command, launchEnvironment(cfg))
	if resolved == "" {
		return false
	}
	info, err := os.Stat(resolved)
	return err == nil && !info.IsDir()
}

// ResolveProviderCommand gives process launches the same executable as availability checks.
// An explicit path remains literal; a bare command also searches the standard install locations
// that a desktop app's OS-provided PATH omits.
func ResolveProviderCommand(ctx context.Context, command string) string {
	if resolved := execres.Lookup(command); resolved != "" {
		return resolved
	}
	// Preserve the launch error for a missing command instead of turning it into "empty command".
	return command
}

// LaunchConfig holds the parameters needed to start any provider session.
type LaunchConfig struct {
	CodexSource string // Set only after checking the native setup lease.
	// NoSession starts a provider session without writing or resuming native conversation history.
	NoSession       bool
	Provider        string
	CommandOverride string
	// PiCommand is the daemon override, scoped to the built-in Pi RPC adapter only.
	PiCommand string
	// PiSessionDir is the host's configured Pi history directory override, scoped to the
	// built-in Pi RPC adapter only.
	PiSessionDir     string
	Cwd              string
	Model            string
	ModelProvider    string
	ModeID           string
	ThinkingOptionID string
	SessionHandle    string
	// ApplyResumeOverrides marks selections as explicitly requested for this
	// resume, rather than saved observations. ACP otherwise preserves native state.
	ApplyResumeOverrides bool
	// Env is authoritative when non-nil, including an empty slice. Nil resolves provider inheritance.
	Env []string
	// ProviderOptions is structured provider configuration the user set in the provider sheet
	// (codex's sandbox_mode / approval_policy, opencode's model provider). Passed through to the
	// adapter; it is not environment variables.
	ProviderOptions map[string]any
	// FeatureValues are the provider's own feature toggles, set by the client at create time. They
	// are a separate protocol field from ProviderOptions, not a key inside it.
	FeatureValues map[string]any
	// HandoffContext is a pending private attachment, used only to validate
	// transport support at launch. Its text is sent through the first explicit
	// Prompt context, never through system/developer instructions or startup.
	HandoffContext string
	// SystemPrompt is the daemon-side prompt appended to the provider's own.
	SystemPrompt string
	MCPServers   map[string]sdk.MCPServerConfig
	// HomeDir is where materialised provider images land. Empty disables image output rather
	// than writing somewhere arbitrary.
	HomeDir string
	// ProviderConfig is this provider's entry from the daemon config, if any. It decides `extends`
	// (which runtime the provider inherits: protocol, binary, modes) and the launch argv, which a
	// profile may set to `[interpreter, script]`.
	ProviderConfig map[string]any
	// DisableTools asks for a session with no tools at all. Only pi can enforce it (the
	// generated extension empties the active tool set and blocks every tool call), so any other
	// protocol is refused instead of being asked in words.
	DisableTools bool
	// RequireToolGuard verifies this Agent's generated guard before each turn.
	RequireToolGuard bool
	// ProtectedPaths are runtime-owned files the session may read but never write. The pi
	// integration extension blocks a tool call that would write one of them.
	ProtectedPaths []string
	// ToolPolicy narrows the session to a fixed set of tools and writable paths. Only pi can
	// enforce it (the generated extension narrows the active tool set and blocks every other
	// call), so any other protocol is refused instead of being asked in words. It takes
	// precedence over DisableTools and ProtectedPaths, which it subsumes: a policy states the
	// tools and paths the session may use, and DisableTools is the policy that allows none.
	ToolPolicy *pi.ToolPolicy
}

// piExtensionOptionsFor maps a launch onto the per-agent pieces of the pi integration extension.
func piExtensionOptionsFor(cfg LaunchConfig) pi.ExtensionOptions {
	return pi.ExtensionOptions{
		SystemPrompt:   cfg.SystemPrompt,
		MCPServers:     cfg.MCPServers,
		DisableTools:   cfg.DisableTools,
		ProtectedPaths: cfg.ProtectedPaths,
		ToolPolicy:     cfg.ToolPolicy,
	}
}

// ProviderCommandForLaunch selects the configured command without starting a process.
// Cache identity uses this too, including while holding the catalog lock.
func ProviderCommandForLaunch(cfg LaunchConfig) (ProviderSpec, string, []string, error) {
	p, err := resolveLaunchEntry(cfg.Provider, cfg.ProviderConfig)
	if err != nil {
		return p.spec, "", nil, err
	}
	spec, argv := p.launchSpec()
	if _, err := effectiveOptions(spec, p.config, cfg.ProviderOptions); err != nil {
		return spec, "", nil, err
	}
	command := p.command(cfg)
	if invalidExecutable(command) && !(spec.Protocol == sdk.ProtocolMockNative && command == "") {
		return spec, "", nil, fmt.Errorf("providers.%s.command: invalid executable override", spec.ID)
	}
	return spec, command, argv, nil
}

// ResolveProviderLaunch applies the same executable resolution as session launch.
func ResolveProviderLaunch(cfg LaunchConfig) (ProviderSpec, string, []string, error) {
	return resolveProviderLaunch(cfg)
}

func resolveProviderLaunch(cfg LaunchConfig) (ProviderSpec, string, []string, error) {
	spec, cmd, argv, err := ProviderCommandForLaunch(cfg)
	if err != nil {
		return spec, "", nil, err
	}
	return spec, resolveExecutable(spec, cmd, cfg), argv, nil
}

func resolveExecutable(spec ProviderSpec, cmd string, cfg LaunchConfig) string {
	if cmd != "" {
		resolveCommand := cmd
		if spec.Protocol == "opencode-http" && strings.HasSuffix(cmd, " acp") {
			resolveCommand = strings.TrimSuffix(cmd, " acp")
		}
		if !strings.HasPrefix(resolveCommand, "http://") && !strings.HasPrefix(resolveCommand, "https://") {
			resolved := execres.LookupEnv(resolveCommand, launchEnvironment(cfg))
			if resolved == "" {
				resolved = resolveCommand
			}
			if resolveCommand != cmd {
				resolved += " acp"
			}
			cmd = resolved
		}
	}
	return cmd
}

// PiCatalogLaunch uses the same interpreter, script and flags as a normal Pi session.
func PiCatalogLaunch(cfg LaunchConfig) (pi.LaunchOptions, error) {
	spec, command, argv, err := resolveProviderLaunch(cfg)
	if err != nil {
		return pi.LaunchOptions{}, err
	}
	if spec.Protocol != sdk.ProtocolPiRPC {
		return pi.LaunchOptions{}, fmt.Errorf("provider %q does not speak Pi RPC", spec.ID)
	}
	options, err := EffectiveProviderOptions(cfg.Provider, cfg.ProviderConfig, cfg.ProviderOptions)
	if err != nil {
		return pi.LaunchOptions{}, err
	}
	runtimeOptions, err := resolvePiRuntimeOptions(cfg.Provider, options)
	if err != nil {
		return pi.LaunchOptions{}, err
	}
	return pi.LaunchOptions{
		Command: command, Args: argv[min(1, len(argv)):], Cwd: cfg.Cwd, Env: cfg.Env,
		RPCTimeout: runtimeOptions.rpcTimeout, ExtensionTimeout: runtimeOptions.extensionTimeout,
	}, nil
}

// StartProviderSession launches the appropriate host session for any built-in or custom provider.
func StartProviderSession(cfg LaunchConfig) (ManagedSession, error) {
	cfg, err := effectiveLaunchConfig(cfg)
	if err != nil {
		return nil, err
	}
	cfg.Env = launchEnvironment(cfg)
	spec, cmd, argv, err := ProviderCommandForLaunch(cfg)
	if err != nil {
		return nil, err
	}
	// Fail closed before anything is resolved or spawned: a session that must not touch the
	// workspace cannot run on a protocol with no way to enforce that.
	if !CapabilitiesForProtocol(spec.Protocol).ToolPolicy {
		if cfg.DisableTools {
			return nil, fmt.Errorf("provider %q cannot start a session with every tool disabled: only pi can enforce it", spec.ID)
		}
		if cfg.ToolPolicy != nil {
			return nil, fmt.Errorf("provider %q cannot start a session under a tool policy: only pi can enforce it", spec.ID)
		}
	}
	cmd = resolveExecutable(spec, cmd, cfg)
	// A profile's command may name an interpreter plus the script to run. Dropping the tail started
	// the interpreter with the provider's flags instead of the program the user configured.
	var providerArgs []string
	if len(argv) > 1 {
		providerArgs = argv[1:]
	}
	// Keep the inherited daemon environment intact, but let a resolved JS CLI find its
	// interpreter through /usr/bin/env as well. Nil means "inherit the daemon environment".
	if cfg.Env != nil {
		cfg.Env = execres.AppendStandardDirs(cfg.Env)
	}

	adapter, ok := DriverForProtocol(spec.Protocol)
	if !ok {
		return nil, fmt.Errorf("provider %q uses unsupported protocol %q", spec.ID, spec.Protocol)
	}
	return adapter.Launch(DriverLaunch{Config: cfg, Spec: spec, Command: cmd, Args: providerArgs})
}
