package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// DriverLaunch is a launch whose provider, protocol, command and argv have been resolved.
// The adapter owns only what happens after that resolution.
type DriverLaunch struct {
	Config  LaunchConfig
	Spec    ProviderSpec
	Command string
	Args    []string
}

// DriverProbe discovers a disposable catalog for one resolved provider.
type DriverProbe struct {
	Launch  LaunchConfig
	Spec    ProviderSpec
	Command string
	Args    []string
}

// DriverHistory lists importable native sessions for one resolved provider.
type DriverHistory struct {
	Launch  LaunchConfig
	Spec    ProviderSpec
	Command string
	Args    []string
	Limit   int
}

// DriverArchive archives or restores one provider-owned session.
type DriverArchive struct {
	Launch   LaunchConfig
	Spec     ProviderSpec
	Command  string
	Args     []string
	Archived bool
}

// DriverVersion carries the resolved provider arguments used by availability and diagnostic probes.
type DriverVersion struct {
	Spec ProviderSpec
	Args []string
}

// DriverAdapter owns the protocol-specific operations registered for one wire protocol.
// A hook that is nil records that the protocol does not implement that operation; shared
// entry points therefore fail or report unsupported instead of guessing another protocol.
type DriverAdapter struct {
	protocol               sdk.Protocol
	launch                 func(DriverLaunch) (ManagedSession, error)
	probeCatalog           func(context.Context, DriverProbe) (ProviderCatalog, error)
	listHistory            func(context.Context, DriverHistory) ([]sdk.ImportableSession, error)
	archiveNative          func(context.Context, DriverArchive) (bool, error)
	normalizeOptions       func(map[string]any) map[string]any
	validateOptions        func(ProviderSpec, map[string]any) error
	featureKeys            []string
	normalizeFeatureValues func(map[string]any) map[string]any
	resolveModelIdentity   func(ProviderSpec, string, map[string]any) (string, string, error)
	resolveMetadataModel   func(ProviderSpec, string) (string, string, error)
	encodeImages           func([]sdk.ImageContent) []map[string]any
	supportsAvailability   bool
	prepareAvailability    func(string) (string, error)
	versionPrefix          func(DriverVersion) []string
}

// DriverForProtocol returns the registered adapter for a wire protocol.
func DriverForProtocol(protocol sdk.Protocol) (DriverAdapter, bool) {
	if adapter, ok := driverAdapters[protocol]; ok {
		return adapter, true
	}
	return DriverAdapter{protocol: protocol}, false
}

func (a DriverAdapter) Protocol() sdk.Protocol { return a.protocol }

func (a DriverAdapter) Launch(req DriverLaunch) (ManagedSession, error) {
	if a.launch == nil {
		return nil, fmt.Errorf("protocol %q does not support session launch", a.protocol)
	}
	return a.launch(req)
}

func (a DriverAdapter) ProbeCatalog(ctx context.Context, req DriverProbe) (ProviderCatalog, error) {
	if a.probeCatalog == nil {
		return ProviderCatalog{}, fmt.Errorf("protocol %q does not support catalog probes", a.protocol)
	}
	return a.probeCatalog(ctx, req)
}

func (a DriverAdapter) SupportsSessionListing() bool { return a.listHistory != nil }

func (a DriverAdapter) ListHistory(ctx context.Context, req DriverHistory) ([]sdk.ImportableSession, error) {
	if a.listHistory == nil {
		return nil, fmt.Errorf("protocol %q does not support session listing", a.protocol)
	}
	return a.listHistory(ctx, req)
}

func (a DriverAdapter) SupportsNativeArchive() bool { return a.archiveNative != nil }

func (a DriverAdapter) ArchiveNative(ctx context.Context, req DriverArchive) (bool, error) {
	if a.archiveNative == nil {
		return false, nil
	}
	return a.archiveNative(ctx, req)
}

func (a DriverAdapter) NormalizeOptions(_ ProviderSpec, options map[string]any) map[string]any {
	normalized := normalizeModelSelectors(options)
	if a.normalizeOptions == nil {
		return normalized
	}
	return a.normalizeOptions(normalized)
}

func (a DriverAdapter) ValidateOptions(spec ProviderSpec, options map[string]any) error {
	if a.validateOptions == nil {
		return nil
	}
	return a.validateOptions(spec, options)
}

func (a DriverAdapter) FeatureKeys() []string { return slices.Clone(a.featureKeys) }

func (a DriverAdapter) NormalizeFeatureValues(values map[string]any) map[string]any {
	if a.normalizeFeatureValues == nil {
		return values
	}
	return a.normalizeFeatureValues(values)
}

func (a DriverAdapter) ResolveModelIdentity(spec ProviderSpec, combined string, options map[string]any) (string, string, error) {
	if a.resolveModelIdentity == nil {
		return "", "", fmt.Errorf("protocol %q does not resolve model identities", a.protocol)
	}
	return a.resolveModelIdentity(spec, combined, options)
}

func (a DriverAdapter) ResolveMetadataModel(spec ProviderSpec, model string) (string, string, error) {
	if a.resolveMetadataModel != nil {
		return a.resolveMetadataModel(spec, model)
	}
	return a.ResolveModelIdentity(spec, model, nil)
}

func (a DriverAdapter) EncodeImages(images []sdk.ImageContent) []map[string]any {
	if a.encodeImages == nil {
		return nil
	}
	return a.encodeImages(images)
}

func (a DriverAdapter) SupportsAvailability() bool { return a.supportsAvailability }

func (a DriverAdapter) PrepareAvailability(command string) (string, error) {
	if a.prepareAvailability == nil {
		return command, nil
	}
	return a.prepareAvailability(command)
}

func (a DriverAdapter) VersionPrefix(req DriverVersion) []string {
	if a.versionPrefix == nil {
		return slices.Clone(req.Args)
	}
	return a.versionPrefix(req)
}

// ProbeProviderCatalog dispatches a disposable catalog probe by the resolved protocol.
// Provider overrides and derived aliases use their inherited adapter, never their public ID.
// LaunchConfig.Env is authoritative when non-nil; Cwd selects the workspace scope and HomeDir
// owns local helper processes such as OpenCode. Resolution or transport failures return an error;
// protocols whose existing probe reports failures through ProviderCatalog.Error keep that shape.
func ProbeProviderCatalog(ctx context.Context, cfg LaunchConfig) (ProviderCatalog, error) {
	cfg.Env = launchEnvironment(cfg)
	spec, command, argv, err := resolveProviderLaunch(cfg)
	if err != nil {
		return ProviderCatalog{}, err
	}
	adapter, ok := DriverForProtocol(spec.Protocol)
	if !ok {
		return ProviderCatalog{}, fmt.Errorf("provider %q uses unsupported protocol %q", spec.ID, spec.Protocol)
	}
	return adapter.ProbeCatalog(ctx, DriverProbe{Launch: cfg, Spec: spec, Command: command, Args: argv[min(1, len(argv)):]})
}

// ListProviderSessions dispatches native session listing by the resolved protocol. Returned rows
// carry the resolved provider identity and label. PiSessionDir applies only to the built-in pi ID.
func ListProviderSessions(ctx context.Context, cfg LaunchConfig, limit int) ([]sdk.ImportableSession, error) {
	cfg.Env = launchEnvironment(cfg)
	spec, command, argv, err := resolveProviderLaunch(cfg)
	if err != nil {
		return nil, err
	}
	adapter, ok := DriverForProtocol(spec.Protocol)
	if !ok {
		return nil, fmt.Errorf("provider %q uses unsupported protocol %q", spec.ID, spec.Protocol)
	}
	return adapter.ListHistory(ctx, DriverHistory{
		Launch: cfg, Spec: spec, Command: command, Args: argv[min(1, len(argv)):], Limit: limit,
	})
}

// EncodeImages encodes composer images with the adapter registered for the resolved protocol.
func (spec ProviderSpec) EncodeImages(images []sdk.ImageContent) []map[string]any {
	adapter, ok := DriverForProtocol(spec.Protocol)
	if !ok {
		return nil
	}
	return adapter.EncodeImages(images)
}

func encodeImagesForProtocol(protocol sdk.Protocol, images []sdk.ImageContent) []map[string]any {
	adapter, ok := DriverForProtocol(protocol)
	if !ok {
		return nil
	}
	return adapter.EncodeImages(images)
}

func normalizeNativeOptions(protocol sdk.Protocol, options map[string]any) map[string]any {
	adapter, ok := DriverForProtocol(protocol)
	if !ok {
		return normalizeModelSelectors(options)
	}
	return adapter.NormalizeOptions(ProviderSpec{Protocol: protocol}, options)
}

func resolveDriverModelIdentity(spec ProviderSpec, combined string, options map[string]any) (string, string, error) {
	adapter, ok := DriverForProtocol(spec.Protocol)
	if !ok {
		return "", "", fmt.Errorf("protocol %q does not resolve model identities", spec.Protocol)
	}
	return adapter.ResolveModelIdentity(spec, combined, options)
}

func resolveDriverMetadataModel(spec ProviderSpec, model string) (string, string, error) {
	adapter, ok := DriverForProtocol(spec.Protocol)
	if !ok {
		return "", "", fmt.Errorf("protocol %q does not resolve model identities", spec.Protocol)
	}
	return adapter.ResolveMetadataModel(spec, model)
}

func launchPiDriver(req DriverLaunch) (ManagedSession, error) {
	extPath, extCleanup, extErr := pi.WriteIntegrationExtension(piExtensionOptionsFor(req.Config))
	if extErr != nil {
		return nil, extErr
	}
	launchModel := req.Config.Model
	if req.Config.ModelProvider != "" && req.Config.Model != "" {
		launchModel = req.Config.ModelProvider + "/" + req.Config.Model
	}
	runtimeOptions, optionsErr := resolvePiRuntimeOptions(req.Config.Provider, req.Config.ProviderOptions)
	if optionsErr != nil {
		extCleanup()
		return nil, optionsErr
	}
	sess, err := pi.StartSession(pi.LaunchOptions{
		Command:          req.Command,
		Args:             req.Args,
		Cwd:              req.Config.Cwd,
		Env:              req.Config.Env,
		Model:            launchModel,
		ThinkingOptionID: req.Config.ThinkingOptionID,
		Session:          req.Config.SessionHandle,
		ExtensionPaths:   []string{extPath},
		RequireToolGuard: req.Config.RequireToolGuard,
		HomeDir:          req.Config.HomeDir,
		NoSession:        req.Config.NoSession,
		RequireStop:      req.Config.NoSession,
		RPCTimeout:       runtimeOptions.rpcTimeout,
		ExtensionTimeout: runtimeOptions.extensionTimeout,
	})
	if err != nil {
		extCleanup()
		return nil, err
	}
	sess.SetCleanup(extCleanup)
	return sess, nil
}

func probePiCatalog(ctx context.Context, req DriverProbe) (ProviderCatalog, error) {
	if req.Launch.ProviderConfig["enabled"] == false {
		return ProviderCatalog{}, nil
	}
	options, err := PiCatalogLaunch(req.Launch)
	if err != nil {
		return ProviderCatalog{}, err
	}
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	models, _, err := pi.ProbeCatalog(probeCtx, options)
	if err != nil || len(models) == 0 {
		fallback := ProviderCatalog{Models: stampCatalogModels(pi.DefaultFallbackModels(), req.Spec.ID)}
		if err != nil {
			// Keep the driver's cold fallback, but do not report a failed check as a fresh inventory.
			fallback.Error = "Model discovery failed"
		}
		return fallback, nil
	}
	return stampCatalogProvider(ProviderCatalog{Models: models}, req.Spec.ID), nil
}

func listPiHistory(req DriverHistory, limit int) ([]sdk.ImportableSession, error) {
	options, err := PiHistoryOptionsFor(req.Launch, req.Spec, limit)
	if err != nil {
		return nil, err
	}
	sessions, err := pi.ListImportableSessions(options)
	if err != nil {
		return nil, err
	}
	out := make([]sdk.ImportableSession, 0, len(sessions))
	for _, session := range sessions {
		out = append(out, sdk.ImportableSession{
			SessionID:          session.SessionID,
			MessageCount:       session.MessageCount,
			Provider:           req.Spec.ID,
			ProviderLabel:      req.Spec.Label,
			ProviderHandleID:   session.ProviderHandleID,
			Cwd:                session.Cwd,
			Title:              valueOrEmpty(session.Title),
			FirstPromptPreview: session.FirstPromptPreview,
			LastPromptPreview:  session.LastPromptPreview,
			LastActivityAt:     session.LastActivityAt,
		})
	}
	return out, nil
}

func stampCatalogModels(models []sdk.CatalogModel, providerID string) []sdk.CatalogModel {
	if providerID == "" {
		return models
	}
	for index := range models {
		models[index].Provider = providerID
	}
	return models
}

func valueOrEmpty(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// PiHistoryOptionsFor resolves the same history path for listing and Chief.
func PiHistoryOptionsFor(launch LaunchConfig, spec ProviderSpec, limit int) (pi.HistoryOptions, error) {
	options, err := EffectiveProviderOptions(spec.ID, launch.ProviderConfig, launch.ProviderOptions)
	if err != nil {
		return pi.HistoryOptions{}, err
	}
	runtimeOptions, err := resolvePiRuntimeOptions(spec.ID, options)
	if err != nil {
		return pi.HistoryOptions{}, err
	}
	explicit := strings.TrimSpace(runtimeOptions.sessionDir)
	if explicit == "" && spec.ID == "pi" {
		explicit = strings.TrimSpace(launch.PiSessionDir)
	}
	env := launchEnvironment(launch)
	home := historyEnvHome(env)
	if explicit == "" {
		explicit = strings.TrimSpace(providerEnvironmentValue(env, "PI_CODING_AGENT_SESSION_DIR"))
	}
	agentDir := strings.TrimSpace(providerEnvironmentValue(env, "PI_CODING_AGENT_DIR"))
	if agentDir == "" && home != "" {
		agentDir = filepath.Join(home, ".pi", "agent")
	}
	if resolved, resolveErr := resolvePiHistoryConfigPath(agentDir, launch.Cwd, home); resolveErr == nil {
		agentDir = resolved
	}
	if explicit == "" {
		var settingsFiles []string
		if strings.TrimSpace(launch.Cwd) != "" {
			settingsFiles = append(settingsFiles, filepath.Join(launch.Cwd, ".pi", "settings.json"))
		}
		if agentDir != "" {
			settingsFiles = append(settingsFiles, filepath.Join(agentDir, "settings.json"))
		}
		for _, settingsPath := range settingsFiles {
			if configured := readPiSessionDirSetting(settingsPath); configured != "" {
				explicit = configured
				break
			}
		}
	}
	if explicit == "" {
		if agentDir == "" {
			return pi.HistoryOptions{}, fmt.Errorf("provider %q has no configured history directory or home", spec.ID)
		}
		explicit = filepath.Join(agentDir, "sessions")
	}
	resolved, err := resolvePiHistoryConfigPath(explicit, launch.Cwd, home)
	if err != nil {
		return pi.HistoryOptions{}, err
	}
	return pi.HistoryOptions{SessionDir: resolved, AgentDir: agentDir, Cwd: launch.Cwd, Limit: limit}, nil
}

func historyEnvHome(env []string) string {
	if home := providerEnvironmentValue(env, "USERPROFILE"); home != "" && runtime.GOOS == "windows" {
		return home
	}
	return providerEnvironmentValue(env, "HOME")
}

func resolvePiHistoryConfigPath(value, cwd, home string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if value == "~" || strings.HasPrefix(value, "~/") || strings.HasPrefix(value, `~\`) {
		if home == "" {
			return "", fmt.Errorf("cannot resolve history directory %q without a home directory", value)
		}
		if value == "~" {
			return home, nil
		}
		return filepath.Join(home, value[2:]), nil
	}
	if filepath.IsAbs(value) || strings.TrimSpace(cwd) == "" {
		return value, nil
	}
	return filepath.Join(cwd, value), nil
}

func readPiSessionDirSetting(settingsPath string) string {
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		return ""
	}
	var parsed map[string]any
	if json.Unmarshal(raw, &parsed) != nil {
		return ""
	}
	if value, ok := parsed["sessionDir"].(string); ok {
		return strings.TrimSpace(value)
	}
	return ""
}

func stampCatalogProvider(catalog ProviderCatalog, providerID string) ProviderCatalog {
	if providerID == "" {
		return catalog
	}
	for index := range catalog.Models {
		catalog.Models[index].Provider = providerID
	}
	return catalog
}

func stampHistoryIdentity(entries []sdk.ImportableSession, spec ProviderSpec) {
	for index := range entries {
		entries[index].Provider = spec.ID
		entries[index].ProviderLabel = spec.Label
	}
}

// ClaudeHistoryRoot resolves the same history path for listing and import.
func ClaudeHistoryRoot(cfg LaunchConfig) string {
	env := launchEnvironment(cfg)
	if root := strings.TrimSpace(providerEnvironmentValue(env, "CLAUDE_CONFIG_DIR")); root != "" {
		return root
	}
	home := historyEnvHome(env)
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".claude")
}

func listClaudeHistory(req DriverHistory) ([]sdk.ImportableSession, error) {
	root := ClaudeHistoryRoot(req.Launch)
	if root == "" {
		return nil, fmt.Errorf("provider %q has no configured history directory or home", req.Spec.ID)
	}
	entries, err := ListClaudeSessions(root, req.Launch.Cwd, req.Limit)
	if err != nil {
		return nil, err
	}
	stampHistoryIdentity(entries, req.Spec)
	return entries, nil
}

func probeClaudeCatalog(ctx context.Context, req DriverProbe) (ProviderCatalog, error) {
	launchConfig := make(map[string]any, len(req.Launch.ProviderConfig)+1)
	for key, value := range req.Launch.ProviderConfig {
		launchConfig[key] = value
	}
	command := make([]any, 0, len(req.Args)+1)
	command = append(command, req.Command)
	for _, arg := range req.Args {
		command = append(command, arg)
	}
	launchConfig["command"] = command
	version := ProbeClaudeCodeVersion(ctx, launchConfig)
	discovered, err := ProbeClaudeModels(ctx, launchConfig)
	catalog := ProviderCatalog{
		Models:         ClaudeModelsWithSettingsVersion(req.Launch.ProviderConfig, version, discovered),
		ModelsProvided: true,
	}
	if err != nil {
		catalog.Error = err.Error()
		catalog.Models = ClaudeModelsWithSettingsVersion(req.Launch.ProviderConfig, version, map[string]struct{}{})
	}
	return stampCatalogProvider(catalog, req.Spec.ID), nil
}

func probeCodexCatalog(ctx context.Context, req DriverProbe) (ProviderCatalog, error) {
	env := launchEnvironment(req.Launch)
	models, err := ProbeCodexModels(ctx, req.Command, req.Launch.Cwd, env, req.Args...)
	if err != nil {
		return ProviderCatalog{}, err
	}
	return stampCatalogProvider(ProviderCatalog{Models: models, ModelsProvided: true}, req.Spec.ID), nil
}

func probeOpenCodeDriverCatalog(ctx context.Context, req DriverProbe) (ProviderCatalog, error) {
	env := launchEnvironment(req.Launch)
	return stampCatalogProvider(ProbeOpenCodeCatalog(ctx, req.Launch.HomeDir, req.Command, req.Args, req.Launch.Cwd, env), req.Spec.ID), nil
}

func listCodexHistory(ctx context.Context, req DriverHistory) ([]sdk.ImportableSession, error) {
	return ListCodexSessions(ctx, req.Launch, req.Limit)
}

func listOpenCodeHistory(ctx context.Context, req DriverHistory) ([]sdk.ImportableSession, error) {
	entries, err := ListOpenCodeSessions(ctx, req.Launch, req.Command, req.Launch.Cwd, req.Limit, req.Args...)
	if err != nil {
		return nil, err
	}
	stampHistoryIdentity(entries, req.Spec)
	return entries, nil
}

func listOMPHistory(req DriverHistory) ([]sdk.ImportableSession, error) {
	entries, err := ListOMPProviderSessions(req.Launch, req.Launch.Cwd, req.Limit)
	if err != nil {
		return nil, err
	}
	stampHistoryIdentity(entries, req.Spec)
	return entries, nil
}

func listMuseHistory(ctx context.Context, req DriverHistory) ([]sdk.ImportableSession, error) {
	entries, err := ListMuseSessions(ctx, req.Launch, req.Command, req.Args, req.Limit)
	if err != nil {
		return nil, err
	}
	stampHistoryIdentity(entries, req.Spec)
	return entries, nil
}

func listACPHistory(ctx context.Context, req DriverHistory) ([]sdk.ImportableSession, error) {
	if len(req.Args) > 0 {
		req.Spec.DefaultArgs = req.Args
	}
	return ListACPSessions(ctx, req.Launch, req.Spec, req.Command, req.Launch.Cwd, req.Limit)
}

func archiveCodexNative(ctx context.Context, req DriverArchive) (bool, error) {
	command := req.Command
	if command == "" {
		command = "codex"
	}
	env := req.Launch.Env
	if len(env) == 0 {
		env = os.Environ()
	}
	session, err := probeCodexSessionWithArgs(ctx, command, req.Args, req.Launch.Cwd, env)
	if err != nil {
		return true, err
	}
	defer session.Close()
	method := "thread/unarchive"
	if req.Archived {
		method = "thread/archive"
	}
	_, err = session.rpcCall(ctx, method, map[string]any{"threadId": req.Launch.SessionHandle})
	return true, err
}

func archiveOpenCodeNative(ctx context.Context, req DriverArchive) (bool, error) {
	session, err := startOpenCodeSessionWithArgs(req.Launch, req.Command, req.Args)
	if err != nil {
		return true, err
	}
	defer session.Close()
	return true, archiveOpenCodeNativeSession(ctx, session, req.Archived)
}
