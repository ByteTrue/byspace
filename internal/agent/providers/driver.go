package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/ByteTrue/byspace/internal/execres"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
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

// BuildSnapshotEntries builds the `entries` array for `get_providers_snapshot_response`,
// including the 4 built-in providers plus any custom/derived providers configured in config.json.
//
// discoverCatalog is called only for an enabled provider whose binary resolved, and may be nil.
// Runtime metadata wins over the static spec list; a failed or empty probe keeps the configured fallback.
func BuildSnapshotEntries(discoverCatalog func(providerID string) ProviderCatalog, piCommandOverride string, customProviders map[string]any) []map[string]any {
	return buildSnapshotEntries(discoverCatalog, piCommandOverride, customProviders, nil, isProviderLaunchAvailable, ClaudeModelsWithSettings)
}

// BuildSnapshotEntriesFor probes only the requested providers, leaving unrelated entries to the caller's cache.
func BuildSnapshotEntriesFor(discoverCatalog func(providerID string) ProviderCatalog, piCommandOverride string, customProviders map[string]any, only []string) []map[string]any {
	return buildSnapshotEntries(discoverCatalog, piCommandOverride, customProviders, only, isProviderLaunchAvailable, ClaudeModelsWithSettings)
}

// BuildSnapshotMetadata uses executable presence and local settings without executing provider commands.
// It supplies a preliminary catalog while runtime discovery runs independently.
func BuildSnapshotMetadata(piCommandOverride string, customProviders map[string]any) []map[string]any {
	claudeModels := func(cfg map[string]any) []sdk.CatalogModel {
		return ClaudeModelsWithSettingsVersion(cfg, "", map[string]struct{}{})
	}
	effective := EffectiveProviderConfigs(customProviders)
	entries := buildSnapshotEntries(nil, piCommandOverride, effective, nil, isProviderLaunchAvailable, claudeModels)
	for _, entry := range entries {
		id, _ := entry["provider"].(string)
		config, _ := effective[id].(map[string]any)
		spec, _, err := ProviderSpecForLaunch(id, config)
		if err != nil || !HasDynamicModes(spec) {
			continue
		}
		// Only explicit ACP overrides of the core built-ins have an accepted placeholder
		// metadata shape. Other dynamic providers stay unknown until their workspace session
		// advertises models and modes; explicit empty runtime inventories remain explicit.
		if spec.genericACP && configStringField(config, "extends") == "acp" && isCoreBuiltinProvider(id) {
			continue
		}
		delete(entry, "models")
		delete(entry, "modes")
	}
	return entries
}

func buildSnapshotEntries(discoverCatalog func(providerID string) ProviderCatalog, piCommandOverride string, customProviders map[string]any, only []string, available func(LaunchConfig) bool, claudeModels func(map[string]any) []sdk.CatalogModel) []map[string]any {
	customProviders = EffectiveProviderConfigs(customProviders)
	selected := func(id string) bool { return len(only) == 0 || slices.Contains(only, id) }
	now := time.Now().UTC().Format(time.RFC3339Nano)
	builtins := append(BuiltinProviders(), registeredTestProviders()...)
	entries := make([]map[string]any, 0, len(builtins)+len(customProviders))
	catalog := snapshotBuilder{now: now, piCommand: piCommandOverride, discover: discoverCatalog, available: available, claudeModels: claudeModels}
	for _, spec := range builtins {
		if selected(spec.ID) {
			cfg, _ := customProviders[spec.ID].(map[string]any)
			entries = append(entries, catalog.entry(spec.ID, cfg, "builtin"))
		}
	}
	for id, raw := range customProviders {
		if !selected(id) || IsKnownProvider(id) {
			continue
		}
		if cfg, ok := raw.(map[string]any); ok {
			entries = append(entries, catalog.entry(id, cfg, "custom"))
		}
	}
	return entries
}

type snapshotBuilder struct {
	now          string
	piCommand    string
	discover     func(string) ProviderCatalog
	available    func(LaunchConfig) bool
	claudeModels func(map[string]any) []sdk.CatalogModel
}

func (b snapshotBuilder) entry(id string, cfg map[string]any, source string) map[string]any {
	launch := LaunchConfig{Provider: id, ProviderConfig: cfg, PiCommand: b.piCommand}
	spec, _, _, err := ProviderCommandForLaunch(launch)
	if spec.ID == "" {
		spec = applySpecOverrides(ProviderSpec{}, id, cfg, nil)
	}
	// Enabled is a user preference, not executable availability: even an uninstalled
	// provider can have history to import.
	enabled := cfg["enabled"] != false
	entry := withShownModels(map[string]any{
		"provider": id, "label": spec.Label, "description": spec.Description, "source": source,
		"status": "unavailable", "enabled": enabled, "fetchedAt": b.now,
		"supportsChief": spec.SupportsChief(), "defaultModeId": spec.DefaultModeID,
	}, cfg)
	if err != nil {
		entry["status"] = "error"
		entry["error"] = err.Error()
		return entry
	}
	scripted := spec.Protocol == sdk.ProtocolMockNative || (id == MockSlowProviderID && source == "builtin" && !spec.genericACP)
	if !enabled || (!scripted && !b.available(launch)) {
		return entry
	}
	entry["status"] = "ready"
	models, modes := spec.Models, spec.Modes
	modesKnown := !HasDynamicModes(spec) || b.discover == nil || (spec.Protocol == sdk.ProtocolACP && !spec.genericACP && len(spec.Modes) > 0)
	if !scripted && !hasConfiguredCatalog(spec, cfg) {
		var observed ProviderCatalog
		if b.discover != nil {
			observed = b.discover(id)
		} else if spec.Protocol == sdk.ProtocolClaudeStream {
			observed.Models, observed.ModelsProvided = b.claudeModels(cfg), true
		}
		if observed.Error != "" {
			entry["status"], entry["error"] = "error", observed.Error
			// Claude discovery returns a curated fallback alongside a probe error.
			if spec.Protocol != sdk.ProtocolClaudeStream {
				return entry
			}
		}
		if observed.ModelsProvided || len(observed.Models) > 0 {
			models = MergeProviderModels(id, cfg, observed.Models)
		}
		if observed.ModesProvided || len(observed.Modes) > 0 {
			modes, modesKnown = observed.Modes, true
		}
		if observed.DefaultModeID != "" {
			entry["defaultModeId"] = observed.DefaultModeID
		}
	}
	entry["models"] = models
	if modesKnown {
		entry["modes"] = DecorateModes(modes, spec.Modes)
	}
	return entry
}

// Only native runtimes with static modes can supply a complete configured catalog.
// OpenCode agents and explicit ACP overrides still negotiate their modes at runtime.
func hasConfiguredCatalog(spec ProviderSpec, cfg map[string]any) bool {
	if HasDynamicModes(spec) || configStringField(cfg, "extends") == "acp" {
		return false
	}
	return len(spec.Modes) > 0 && len(catalogModelsFromConfig(cfg["models"], spec.ID)) > 0
}

func withShownModels(entry map[string]any, cfg map[string]any) map[string]any {
	if shown := shownModelsFromConfig(cfg); len(shown) > 0 {
		entry["shownModels"] = shown
	}
	return entry
}

func shownModelsFromConfig(cfg map[string]any) []string {
	if cfg == nil {
		return nil
	}
	raw := cfg["shownModels"]
	if raw == nil {
		return nil
	}
	seen := make(map[string]bool)
	out := make([]string, 0)
	add := func(id string) {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" || seen[trimmed] {
			return
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}
	switch list := raw.(type) {
	case []string:
		for _, id := range list {
			add(id)
		}
	case []any:
		for _, item := range list {
			if id, ok := item.(string); ok {
				add(id)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// LaunchConfig holds the parameters needed to start any provider session.
type LaunchConfig struct {
	// NoSession starts a provider session without writing or resuming native conversation history.
	NoSession       bool
	Provider        string
	CommandOverride string
	// PiCommand is the daemon override, scoped to the built-in Pi RPC adapter only.
	PiCommand        string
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
	return spec, p.command(cfg), argv, nil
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

	switch spec.Protocol {
	case "pi-rpc":
		// The integration extension is what makes rewind possible: pi exposes entry capture and
		// tree navigation only through extensions, so without it `agent.rewind` has no way to
		// reach the provider.
		extPath, extCleanup, extErr := pi.WriteIntegrationExtension(piExtensionOptionsFor(cfg))
		if extErr != nil {
			return nil, extErr
		}
		launchModel := cfg.Model
		if cfg.ModelProvider != "" && cfg.Model != "" {
			launchModel = cfg.ModelProvider + "/" + cfg.Model
		}
		runtimeOptions, optionsErr := resolvePiRuntimeOptions(cfg.Provider, cfg.ProviderOptions)
		if optionsErr != nil {
			extCleanup()
			return nil, optionsErr
		}
		sess, err := pi.StartSession(pi.LaunchOptions{
			Command:          cmd,
			Args:             providerArgs,
			Cwd:              cfg.Cwd,
			Env:              cfg.Env,
			Model:            launchModel,
			ThinkingOptionID: cfg.ThinkingOptionID,
			Session:          cfg.SessionHandle,
			ExtensionPaths:   []string{extPath},
			HomeDir:          cfg.HomeDir,
			NoSession:        cfg.NoSession,
			RequireStop:      cfg.NoSession,
			RPCTimeout:       runtimeOptions.rpcTimeout,
			ExtensionTimeout: runtimeOptions.extensionTimeout,
		})
		if err != nil {
			extCleanup()
			return nil, err
		}
		sess.SetCleanup(extCleanup)
		return sess, nil
	case "opencode-http":
		return startOpenCodeSessionWithArgs(cfg, cmd, providerArgs)
	case "claude-stream":
		return StartClaudeSession(cfg, cmd)
	case "codex-rpc":
		return startCodexSessionWithArgs(cfg, cmd, providerArgs)
	case "mock-native":
		// Scripted provider: no subprocess, no binary. It exists so the end-to-end specs have something that
		// streams deterministically without a model.
		return StartMockSession(MockLaunchOptions{
			Cwd:           cfg.Cwd,
			Model:         cfg.Model,
			ModeID:        cfg.ModeID,
			ThinkingID:    cfg.ThinkingOptionID,
			SessionID:     cfg.SessionHandle,
			FeatureValues: cfg.FeatureValues,
		}), nil
	case "omp-rpc":
		return StartOMPSession(cfg, cmd, providerArgs)
	case "msp":
		return StartMuseSession(cfg, cmd, providerArgs)
	default:
		return StartACPSession(cfg, spec, cmd)
	}
}

// imageBlocksForClaude renders composer images as Anthropic stream-json base64 image blocks.
func imageBlocksForClaude(images []sdk.ImageContent) []map[string]any {
	blocks := make([]map[string]any, 0, len(images))
	for _, img := range images {
		if img.Data == "" {
			continue
		}
		mimeType := img.MimeType
		if mimeType == "" {
			mimeType = "image/png"
		}
		blocks = append(blocks, map[string]any{
			"type": "image",
			"source": map[string]any{
				"type":       "base64",
				"media_type": mimeType,
				"data":       img.Data,
			},
		})
	}
	return blocks
}

// imageBlocksForCodex renders composer images as codex app-server data-URL image inputs.
func imageBlocksForCodex(images []sdk.ImageContent) []map[string]any {
	blocks := make([]map[string]any, 0, len(images))
	for _, img := range images {
		if img.Data == "" {
			continue
		}
		mimeType := img.MimeType
		if mimeType == "" {
			mimeType = "image/png"
		}
		blocks = append(blocks, map[string]any{
			"type": "image",
			"url":  "data:" + mimeType + ";base64," + img.Data,
		})
	}
	return blocks
}

// imageBlocksForACP renders composer images as ACP prompt image blocks.
func imageBlocksForACP(images []sdk.ImageContent) []map[string]any {
	blocks := make([]map[string]any, 0, len(images))
	for _, img := range images {
		if img.Data == "" {
			continue
		}
		mimeType := img.MimeType
		if mimeType == "" {
			mimeType = "image/png"
		}
		blocks = append(blocks, map[string]any{
			"type":     "image",
			"data":     img.Data,
			"mimeType": mimeType,
		})
	}
	return blocks
}

// imageBlocksForOpenCode renders composer images as OpenCode file parts (data URLs).
func imageBlocksForOpenCode(images []sdk.ImageContent) []map[string]any {
	blocks := make([]map[string]any, 0, len(images))
	for _, img := range images {
		if img.Data == "" {
			continue
		}
		mimeType := img.MimeType
		if mimeType == "" {
			mimeType = "image/png"
		}
		blocks = append(blocks, map[string]any{
			"type": "file",
			"mime": mimeType,
			"url":  "data:" + mimeType + ";base64," + img.Data,
		})
	}
	return blocks
}

// BuildCompactSnapshot dedupes thinking option sets so the catalog can be sent without
// repeating the same 7-entry option list on every model of a provider.
//
// Mirrors CompactProviderSnapshotSchema: models drop `provider` (inherited from the entry) and
// `thinkingOptions` (replaced by an index into `thinkingSets`). The app's provider cache reads
// compactSnapshot and rehydrates it; without it every snapshot re-downloads full option lists.
func BuildCompactSnapshot(entries []map[string]any) map[string]any {
	thinkingSets := make([]map[string]any, 0)
	index := make(map[string]int)

	compactEntries := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		out := make(map[string]any, len(entry))
		for k, v := range entry {
			if k == "models" {
				continue
			}
			out[k] = v
		}
		models, _ := entry["models"].([]pi.CatalogModel)
		if len(models) > 0 {
			compact := make([]map[string]any, 0, len(models))
			for _, model := range models {
				m := map[string]any{
					"id":           model.ID,
					"label":        model.Label,
					"isSelectable": model.IsSelectable,
					"isDefault":    model.IsDefault,
				}
				// Aliases are how the client resolves a remembered model id (findModelByReference), so
				// dropping them here lost the mapping for every client that read the compact snapshot.
				if len(model.Aliases) > 0 {
					m["aliases"] = model.Aliases
				}
				if model.Legacy {
					m["legacy"] = true
				}
				if model.Description != "" {
					m["description"] = model.Description
				}
				if model.ContextWindowMaxTokens > 0 {
					m["contextWindowMaxTokens"] = model.ContextWindowMaxTokens
				}
				if len(model.Metadata) > 0 {
					m["metadata"] = model.Metadata
				}
				if len(model.ThinkingOptions) > 0 {
					key := thinkingSetKey(model.ThinkingOptions, model.DefaultThinkingOptionID)
					idx, ok := index[key]
					if !ok {
						idx = len(thinkingSets)
						index[key] = idx
						thinkingSets = append(thinkingSets, map[string]any{
							"options":         model.ThinkingOptions,
							"defaultOptionId": model.DefaultThinkingOptionID,
						})
					}
					m["thinkingSet"] = idx
				}
				compact = append(compact, m)
			}
			out["models"] = compact
		}
		compactEntries = append(compactEntries, out)
	}

	return map[string]any{
		"entries":      compactEntries,
		"thinkingSets": thinkingSets,
	}
}

func thinkingSetKey(options []pi.ThinkingOption, defaultID string) string {
	b, err := json.Marshal(options)
	if err != nil {
		return defaultID
	}
	return defaultID + "|" + string(b)
}
