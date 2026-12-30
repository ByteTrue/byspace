package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/omp"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

type ompTransport interface {
	Request(context.Context, map[string]any) (map[string]any, error)
	Send(map[string]any) error
	Done() <-chan struct{}
	Err() error
	Close() error
}

// OMPManagedSession maps OMP's native command/event stream into the daemon session contract.
type OMPManagedSession struct {
	mu                      sync.Mutex
	transport               ompTransport
	providerID              string
	status                  string
	lastError               string
	turnError               error
	turnID                  string
	turnToken               string
	turnCounter             int
	seq                     int
	timeline                []sdk.TimelineEntry
	frames                  *sdk.StreamFrames
	activeTextIdx           int
	activeThinkIdx          int
	activeMessageID         string
	activePromptRequestID   string
	nextOptimisticMessageID string
	pendingPromptResults    map[string]map[string]any
	toolIndex               map[string]int
	toolArgs                map[string]any
	pendingPermissions      map[string]map[string]any
	subagents               map[string]sdk.SubagentDescriptor
	subagentTimelines       map[string][]sdk.TimelineEntry
	commands                []sdk.SlashCommand
	usage                   *sdk.AgentUsage
	featureValues           map[string]any
	model                   string
	modelInput              []string
	promptImages            sdk.PromptImages
	thinking                string
	activeCompactionIdx     int
	compactionActive        bool
	turnStartedEmitted      bool
	sessionName             string
	modeID                  string
	finish                  chan struct{}
	subs                    map[int]func(map[string]any)
	nextSub                 int
	closed                  bool
	idleActivity            nativeIdleActivity
	noSession               bool
	sessionID               string
	sessionFile             string
	backgroundWork          ompBackgroundWorkState
	backgroundCleanup       func()
	backgroundControlDir    string
	backgroundStopMu        sync.Mutex
	hostTools               *ompHostTools
}

func subscribeOMPSubagents(ctx context.Context, transport ompTransport) error {
	_, err := transport.Request(ctx, map[string]any{"type": "set_subagent_subscription", "level": "events"})
	if err == nil {
		return nil
	}
	_, fallbackErr := transport.Request(ctx, map[string]any{"type": "set_subagent_subscription", "level": "progress"})
	if fallbackErr != nil {
		return errors.Join(err, fallbackErr)
	}
	return nil
}

func StartOMPSession(cfg LaunchConfig, command string, args []string) (*OMPManagedSession, error) {
	if _, _, err := ProviderSpecForLaunch(cfg.Provider, cfg.ProviderConfig); err != nil {
		return nil, err
	}
	if cfg.SessionHandle != "" && strings.TrimSpace(cfg.SessionHandle) == "" {
		return nil, errors.New("OMP session handle is blank")
	}
	cfg, err := effectiveLaunchConfig(cfg)
	if err != nil {
		return nil, err
	}
	runtimeOptions, err := resolveOMPRuntimeOptions(cfg.Provider, cfg.ProviderOptions)
	if err != nil {
		return nil, err
	}
	model := cfg.Model
	if cfg.ModelProvider != "" && model != "" {
		model = cfg.ModelProvider + "/" + model
	}
	extra, err := ompApprovalArgs(cfg.ModeID)
	if err != nil {
		return nil, err
	}
	extra = append(extra, ompConfiguredExtraArgs(cfg.ProviderConfig)...)
	extra = append(extra, ompModelRoleArgs(cfg.ProviderOptions)...)
	extension, cleanup, err := writeOMPBackgroundExtension(cfg.SystemPrompt)
	if err != nil {
		return nil, err
	}
	started := false
	defer func() {
		if !started {
			cleanup()
		}
	}()
	extra = append(extra, "--extension", extension)
	transport, err := omp.StartWithTimeouts(context.Background(), command, args, cfg.Cwd, cfg.Env, cfg.SessionHandle, cfg.NoSession, model, cfg.ThinkingOptionID, extra, runtimeOptions.readyTimeout, runtimeOptions.rpcTimeout)
	if err != nil {
		return nil, err
	}
	s := &OMPManagedSession{transport: transport, providerID: cfg.Provider, status: "idle", model: model, thinking: cfg.ThinkingOptionID, modeID: cfg.ModeID, featureValues: cfg.FeatureValues, finish: closedSignal(), subs: make(map[int]func(map[string]any))}
	s.noSession = cfg.NoSession
	s.backgroundCleanup = cleanup
	s.backgroundControlDir = filepath.Dir(extension)
	s.sessionFile = cfg.SessionHandle
	s.transport = &ompIdleTransport{ompTransport: transport, activity: &s.idleActivity}
	if s.providerID == "" {
		s.providerID = "omp"
	}
	s.activeTextIdx = -1
	s.activeThinkIdx = -1
	if value, present := launchFeatureValue(cfg, "fast_mode"); present {
		enabled, _ := value.(bool)
		_, explicitOption := cfg.ProviderOptions["fast_mode"].(bool)
		// A legacy Agent false reset matches OMP's native default and needs no startup RPC;
		// configured/explicit Fast selections still go through native acknowledgement.
		if enabled || explicitOption {
			result, requestErr := transport.Request(context.Background(), map[string]any{"type": "set_fast_mode", "enabled": enabled})
			if requestErr != nil {
				_ = transport.Close()
				return nil, fmt.Errorf("configure OMP fast mode: %w", requestErr)
			}
			actual, hasActual := result["enabled"].(bool)
			if !hasActual {
				_ = transport.Close()
				return nil, errors.New("configure OMP fast mode: response omitted enabled state")
			}
			if actual != enabled {
				_ = transport.Close()
				return nil, fmt.Errorf("configure OMP fast mode: requested %t, provider enabled %t", enabled, actual)
			}
			s.featureValues = map[string]any{"fast_mode": actual}
		}
	}
	s.frames = sdk.NewStreamFrames(s.flushFramesOnTimer)
	s.toolIndex = make(map[string]int)
	s.toolArgs = make(map[string]any)
	s.pendingPermissions = make(map[string]map[string]any)
	s.pendingPromptResults = make(map[string]map[string]any)
	s.subagents = make(map[string]sdk.SubagentDescriptor)
	s.subagentTimelines = make(map[string][]sdk.TimelineEntry)
	if len(cfg.MCPServers) > 0 {
		bridge, definitions, bridgeErr := connectOMPHostTools(context.Background(), cfg.MCPServers, cfg.Cwd, currentOMPEnvironment(cfg.Env))
		if bridgeErr != nil {
			_ = transport.Close()
			return nil, bridgeErr
		}
		s.hostTools = bridge
		result, setupErr := transport.Request(context.Background(), map[string]any{"type": "set_host_tools", "tools": definitions})
		if setupErr == nil {
			if names, ok := result["toolNames"].([]any); !ok || len(names) != len(definitions) {
				setupErr = fmt.Errorf("OMP host tool registration returned an incomplete tool list")
			}
		}
		if setupErr != nil {
			bridge.close()
			_ = transport.Close()
			return nil, fmt.Errorf("configure OMP host tools: %w", setupErr)
		}
	}
	if err := subscribeOMPSubagents(context.Background(), transport); err != nil {
		_ = transport.Close()
		return nil, fmt.Errorf("configure OMP subagent events: %w", err)
	}
	transport.OnEvent(func(event map[string]any) {
		if !s.hostTools.handle(context.Background(), s.transport, event) {
			s.handleEvent(event)
		}
	})
	started = true
	go func() {
		<-transport.Done()
		s.handleOMPProcessExit(transport.Err())
		cleanup()
	}()
	return s, nil
}

func (s *OMPManagedSession) handleOMPProcessExit(processErr error) {
	_ = s.promptImages.Close()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.status = "closed"
	s.hostTools.close()
	if processErr != nil {
		s.lastError = processErr.Error()
	} else if s.lastError == "" {
		s.lastError = "OMP process exited"
	}
	pending := make([]string, 0, len(s.pendingPermissions))
	for id := range s.pendingPermissions {
		pending = append(pending, id)
		delete(s.pendingPermissions, id)
	}
	s.turnError = errors.New(s.lastError)
	s.finishLocked()
	callbacks := s.copySubscribersLocked()
	turnID := s.turnID
	s.mu.Unlock()
	for _, fn := range callbacks {
		for _, id := range pending {
			fn(map[string]any{"type": "permission_resolved", "requestId": id, "resolution": map[string]any{"behavior": "deny", "message": "OMP process exited"}, "turnId": turnID})
		}
	}
}
func ProbeOMPCatalog(ctx context.Context, cfg LaunchConfig) ProviderCatalog {
	cfg, err := effectiveLaunchConfig(cfg)
	if err != nil {
		return ProviderCatalog{Error: err.Error()}
	}
	spec, command, argv, err := resolveProviderLaunch(cfg)
	if err != nil {
		return ProviderCatalog{Error: err.Error()}
	}
	args := append([]string(nil), spec.DefaultArgs...)
	if len(argv) > 1 {
		args = append(argv[1:], args...)
	}
	cfg.Provider = spec.ID
	session, err := StartOMPSession(cfg, command, args)
	if err != nil {
		return ProviderCatalog{Error: err.Error()}
	}
	defer session.Close()
	models, err := session.GetAvailableModels(ctx)
	if err != nil {
		return ProviderCatalog{Error: err.Error()}
	}
	return ProviderCatalog{Models: models, ModelsProvided: true}
}

func ompApprovalArgs(modeID string) ([]string, error) {
	if modeID == "" {
		modeID = "full"
	}
	switch modeID {
	case "full":
		return []string{"--approval-mode", "yolo"}, nil
	case "write":
		return []string{"--approval-mode", "write"}, nil
	case "ask":
		return []string{"--approval-mode", "always-ask"}, nil
	default:
		return nil, fmt.Errorf("unsupported OMP mode %q", modeID)
	}
}

func (s *OMPManagedSession) refreshUsageEventForTurn(turnID string) {
	if s.transport == nil {
		return
	}
	s.mu.Lock()
	before := s.usage
	if before != nil {
		copy := *before
		before = &copy
	}
	s.mu.Unlock()
	usage := s.Usage(context.Background())
	if usage == nil || (before != nil && ompUsageEqual(before, usage)) {
		return
	}
	s.mu.Lock()
	callbacks := s.copySubscribersLocked()
	s.mu.Unlock()
	event := map[string]any{"type": "usage_updated", "provider": s.providerID, "usage": usage, "turnId": turnID}
	for _, fn := range callbacks {
		fn(event)
	}
}

func ompUsageEqual(a, b *sdk.AgentUsage) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.InputTokens == b.InputTokens && a.OutputTokens == b.OutputTokens && a.CachedInputTokens == b.CachedInputTokens && a.TotalCostUSD == b.TotalCostUSD && pointersEqual(a.ContextWindowUsedTokens, b.ContextWindowUsedTokens) && pointersEqual(a.ContextWindowMaxTokens, b.ContextWindowMaxTokens)
}
func pointersEqual(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func (s *OMPManagedSession) startUsagePoller(finish <-chan struct{}, turnID string) {
	s.scheduleOMPActivity(func() {
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				s.refreshUsageEventForTurn(turnID)
			case <-finish:
				return
			}
		}
	})
}

func ompModelRoleArgs(options map[string]any) []string {
	args := make([]string, 0, 6)
	for _, role := range []struct{ key, flag string }{{"smolModel", "--smol"}, {"slowModel", "--slow"}, {"planModel", "--plan"}} {
		if value, ok := options[role.key].(string); ok && strings.TrimSpace(value) != "" {
			args = append(args, role.flag, strings.TrimSpace(value))
		}
	}
	return args
}
func ompConfiguredExtraArgs(config map[string]any) []string {
	value, ok := config["extraArgs"]
	if !ok {
		return nil
	}
	var raw []any
	switch value := value.(type) {
	case []any:
		raw = value
	case []string:
		out := append([]string(nil), value...)
		return out
	default:
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
			out = append(out, text)
		}
	}
	return out
}
func (s *OMPManagedSession) ApplyFeatureValues(ctx context.Context, values map[string]any) error {
	done := s.idleActivity.begin()
	defer done()
	for key, value := range values {
		if key != "fast_mode" {
			return fmt.Errorf("unsupported OMP feature %q", key)
		}
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("OMP Fast mode requires a boolean")
		}
	}
	if enabled, ok := values["fast_mode"].(bool); ok {
		result, err := s.transport.Request(ctx, map[string]any{"type": "set_fast_mode", "enabled": enabled})
		if err != nil {
			return err
		}
		actual, confirmed := result["enabled"].(bool)
		if !confirmed || actual != enabled {
			return fmt.Errorf("OMP Fast mode response did not confirm requested state %t", enabled)
		}
	}
	s.mu.Lock()
	updated := make(map[string]any, len(s.featureValues)+len(values))
	for key, value := range s.featureValues {
		updated[key] = value
	}
	for key, value := range values {
		updated[key] = value
	}
	s.featureValues = updated
	s.mu.Unlock()
	return nil
}

// Kept for callers using the infallible per-turn setter. Daemon controls use
// ApplyFeatureValues so native errors reach the request that caused them.
func (s *OMPManagedSession) SetFeatureValues(values map[string]any) {
	done := s.idleActivity.begin()
	defer done()
	if err := s.ApplyFeatureValues(context.Background(), values); err != nil {
		s.mu.Lock()
		s.lastError = err.Error()
		s.mu.Unlock()
	}
}

func (s *OMPManagedSession) SetMode(_ context.Context, modeID string) error {
	if _, err := ompApprovalArgs(modeID); err != nil {
		return err
	}
	return fmt.Errorf("%w: OMP approval mode is fixed at launch", ErrSettingNeedsRestart)
}

func (s *OMPManagedSession) Status() string { s.mu.Lock(); defer s.mu.Unlock(); return s.status }
func (s *OMPManagedSession) Timeline() []sdk.TimelineEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdk.TimelineEntry(nil), s.timeline...)
}
func (s *OMPManagedSession) SeedTimeline(entries []sdk.TimelineEntry) {
	s.mu.Lock()
	s.timeline = append([]sdk.TimelineEntry(nil), entries...)
	for _, entry := range entries {
		if entry.SeqEnd > s.seq {
			s.seq = entry.SeqEnd
		}
	}
	s.mu.Unlock()
}
func (s *OMPManagedSession) StreamSeq() int { s.mu.Lock(); defer s.mu.Unlock(); return s.seq }
func (s *OMPManagedSession) Usage(ctx context.Context) *sdk.AgentUsage {
	done := s.idleActivity.begin()
	defer done()
	result, err := s.transport.Request(ctx, map[string]any{"type": "get_session_stats"})
	if err == nil {
		stats, _ := result["tokens"].(map[string]any)
		usage := &sdk.AgentUsage{}
		usage.InputTokens, _ = stats["input"].(int)
		if value, ok := stats["input"].(float64); ok {
			usage.InputTokens = int(value)
		}
		usage.OutputTokens, _ = stats["output"].(int)
		if value, ok := stats["output"].(float64); ok {
			usage.OutputTokens = int(value)
		}
		usage.CachedInputTokens, _ = stats["cacheRead"].(int)
		if value, ok := stats["cacheRead"].(float64); ok {
			usage.CachedInputTokens = int(value)
		}
		usage.TotalCostUSD, _ = result["cost"].(float64)
		if contextUsage, ok := result["contextUsage"].(map[string]any); ok {
			if value, ok := contextUsage["tokens"].(float64); ok {
				used := int(value)
				usage.ContextWindowUsedTokens = &used
			}
			if value, ok := contextUsage["contextWindow"].(float64); ok {
				max := int(value)
				usage.ContextWindowMaxTokens = &max
			}
		}
		s.mu.Lock()
		s.usage = usage
		s.mu.Unlock()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.usage == nil {
		return nil
	}
	copy := *s.usage
	return &copy
}
func (s *OMPManagedSession) TurnToken() string { s.mu.Lock(); defer s.mu.Unlock(); return s.turnToken }
func (s *OMPManagedSession) LastError() string { s.mu.Lock(); defer s.mu.Unlock(); return s.lastError }
func (s *OMPManagedSession) ActiveTurn() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status != "running" {
		return "", ""
	}
	return s.turnID, ""
}
func (s *OMPManagedSession) LastAssistantText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.timeline) - 1; i >= 0; i-- {
		if s.timeline[i].Item.Type == "assistant_message" {
			return s.timeline[i].Item.Text
		}
	}
	return ""
}
func (s *OMPManagedSession) SetNextOptimisticMessageID(id string) {
	s.mu.Lock()
	s.nextOptimisticMessageID = strings.TrimSpace(id)
	s.mu.Unlock()
}

func (s *OMPManagedSession) Prompt(ctx context.Context, message string, images []sdk.ImageContent) error {
	done := s.idleActivity.begin()
	defer done()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("OMP session is closed")
	}
	if s.status == "running" {
		s.mu.Unlock()
		return errors.New("OMP turn is already running")
	}
	s.mu.Unlock()
	if sdk.ChatHistoryText(ctx) == "" {
		if handled, commandErr := s.handleSlashCommand(ctx, message); handled {
			return commandErr
		}
	}
	message, images = s.promptImages.Prepare(message, images, s.supportsImageInput())
	s.mu.Lock()
	s.turnCounter++
	s.turnID = fmt.Sprintf("turn_%d", s.turnCounter)
	s.turnToken = fmt.Sprintf("omp-%d", time.Now().UnixNano())
	s.lastError = ""
	s.status = "running"
	s.finish = make(chan struct{})
	turnID := s.turnID
	optimisticID := s.nextOptimisticMessageID
	s.nextOptimisticMessageID = ""
	userEntry := s.appendLocked(sdk.TimelineItem{Type: "user_message", Text: message, OptimisticMessageID: optimisticID})
	callbacks := s.copySubscribersLocked()
	finish := s.finish
	s.mu.Unlock()
	s.startUsagePoller(finish, turnID)
	for _, fn := range callbacks {
		fn(ompTimelineEvent(userEntry))
	}
	command := map[string]any{"type": "prompt", "message": sdk.ChatPromptText(ctx, message)}
	if len(images) > 0 {
		command["images"] = images
	}
	result, err := s.transport.Request(ctx, command)
	if err != nil {
		s.mu.Lock()
		if s.turnID == turnID && s.status == "running" {
			s.status = "idle"
			s.lastError = err.Error()
			s.finishLocked()
		}
		s.mu.Unlock()
		return err
	}
	if requestID := stringValue(result["requestId"]); requestID != "" {
		s.mu.Lock()
		s.activePromptRequestID = requestID
		pending := s.pendingPromptResults[requestID]
		delete(s.pendingPromptResults, requestID)
		if pending != nil && stringValue(pending["status"]) == "error" {
			s.status = "idle"
			s.lastError = stringValue(pending["error"])
			s.finishLocked()
			s.mu.Unlock()
			return errors.New(s.lastError)
		}
		if invoked, ok := result["agentInvoked"].(bool); ok && !invoked {
			s.status = "idle"
			s.finishLocked()
		}
		s.mu.Unlock()
	}
	return nil
}

func (s *OMPManagedSession) handlePromptResultLocked(event map[string]any) {
	requestID := stringValue(event["id"])
	if requestID == "" {
		return
	}
	result := map[string]any{"status": stringValue(event["status"]), "error": stringValue(event["error"])}
	if invoked, ok := event["agentInvoked"].(bool); ok {
		result["agentInvoked"] = invoked
	}
	if requestID != s.activePromptRequestID {
		s.pendingPromptResults[requestID] = result
		return
	}
	if stringValue(result["status"]) == "error" || result["agentInvoked"] == false {
		s.status = "idle"
		s.lastError = stringValue(result["error"])
		if s.lastError == "" && result["agentInvoked"] == false {
			s.lastError = "OMP prompt did not invoke an agent"
		}
		s.finishLocked()
	}
}
func (s *OMPManagedSession) Steer(ctx context.Context, message string, images []sdk.ImageContent) error {
	done := s.idleActivity.begin()
	defer done()
	message, images = s.promptImages.Prepare(message, images, s.supportsImageInput())
	command := map[string]any{"type": "steer", "message": message}
	if len(images) > 0 {
		command["images"] = images
	}
	_, err := s.transport.Request(ctx, command)
	return err
}

func (s *OMPManagedSession) supportsImageInput() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, input := range s.modelInput {
		if input == "image" {
			return true
		}
	}
	return false
}

func ompModelInput(model map[string]any) []string {
	input, _ := model["input"].([]any)
	kinds := make([]string, 0, len(input))
	for _, value := range input {
		if kind, ok := value.(string); ok {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

func (s *OMPManagedSession) Abort(ctx context.Context) error {
	done := s.idleActivity.begin()
	defer done()
	s.mu.Lock()
	ids := make([]string, 0, len(s.pendingPermissions))
	for id := range s.pendingPermissions {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	for _, id := range ids {
		if err := s.transport.Send(map[string]any{"type": "extension_ui_response", "id": id, "cancelled": true}); err != nil {
			return err
		}
	}
	_, err := s.transport.Request(ctx, map[string]any{"type": "abort"})
	if err != nil {
		return err
	}
	s.mu.Lock()
	for _, id := range ids {
		delete(s.pendingPermissions, id)
	}
	if s.status == "running" {
		s.status = "idle"
		s.lastError = "OMP turn aborted"
		s.turnError = errors.New(s.lastError)
		s.finishLocked()
	}
	turnID := s.turnID
	callbacks := s.copySubscribersLocked()
	s.mu.Unlock()
	for _, fn := range callbacks {
		for _, id := range ids {
			fn(map[string]any{"type": "permission_resolved", "requestId": id, "resolution": map[string]any{"behavior": "deny", "message": "OMP turn aborted"}, "turnId": turnID})
		}
	}
	return nil
}
func (s *OMPManagedSession) WaitForFinish(ctx context.Context) error {
	s.mu.Lock()
	ch := s.finish
	s.mu.Unlock()
	select {
	case <-ch:
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.lastError != "" {
			return errors.New(s.lastError)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *OMPManagedSession) GetAvailableModels(ctx context.Context) ([]sdk.CatalogModel, error) {
	done := s.idleActivity.begin()
	defer done()
	result, err := s.transport.Request(ctx, map[string]any{"type": "get_available_models"})
	if err != nil {
		return nil, err
	}
	rows, _ := result["models"].([]any)
	models := make([]sdk.CatalogModel, 0, len(rows))
	for _, raw := range rows {
		model, _ := raw.(map[string]any)
		provider := stringValue(model["provider"])
		id := stringValue(model["id"])
		if provider == "" || id == "" {
			continue
		}
		label := stringValue(model["name"])
		if label == "" {
			label = id
		}
		entry := sdk.CatalogModel{
			ID: provider + "/" + id, Label: label, Description: provider + "/" + id,
			Provider: s.providerID, IsSelectable: true,
			Metadata: map[string]any{"provider": provider, "modelId": id},
		}
		if contextWindow, ok := model["contextWindow"].(float64); ok && contextWindow > 0 {
			entry.ContextWindowMaxTokens = int(contextWindow)
		}
		if reasoning, _ := model["reasoning"].(bool); reasoning {
			entry.ThinkingOptions, entry.DefaultThinkingOptionID = ompThinkingOptions(model)
		}
		models = append(models, entry)
	}
	return models, nil
}

func ompThinkingOptions(model map[string]any) ([]sdk.ThinkingOption, string) {
	labels := map[string]string{"auto": "Auto", "off": "Off", "minimal": "Minimal", "low": "Low", "medium": "Medium", "high": "High", "xhigh": "XHigh", "max": "Max", "persistent": "Persistent"}
	thinking, _ := model["thinking"].(map[string]any)
	efforts, _ := thinking["efforts"].([]any)
	if len(efforts) == 0 {
		efforts = []any{"off", "minimal", "low", "medium", "high", "xhigh", "max"}
	}
	defaultID := stringValue(thinking["defaultLevel"])
	options := []sdk.ThinkingOption{{ID: "auto", Label: "Auto", Description: "OMP picks the effort each turn"}}
	seen := map[string]bool{"auto": true}
	for _, raw := range efforts {
		id, _ := raw.(string)
		if id == "" || seen[id] || id == "auto" {
			continue
		}
		seen[id] = true
		if defaultID == "" {
			defaultID = id
		}
		options = append(options, sdk.ThinkingOption{ID: id, Label: labels[id]})
	}
	if defaultID == "" {
		defaultID = "medium"
	}
	for i := range options {
		options[i].IsDefault = options[i].ID == defaultID
	}
	return options, defaultID
}

func ompBool(value any) bool { result, _ := value.(bool); return result }
func ompInt(value any) int {
	switch value := value.(type) {
	case float64:
		return int(value)
	case int:
		return value
	default:
		return 0
	}
}

func (s *OMPManagedSession) LoadNativeHistory(ctx context.Context) error {
	done := s.idleActivity.begin()
	defer done()
	state, stateErr := s.transport.Request(ctx, map[string]any{"type": "get_state"})
	if stateErr != nil {
		return stateErr
	}
	if !s.acceptOMPSessionIdentity(state) {
		return errors.New("OMP history does not match the owned session")
	}
	s.mu.Lock()
	s.modelInput = nil
	if nativeModel, ok := state["model"].(map[string]any); ok {
		s.modelInput = ompModelInput(nativeModel)
		if id := stringValue(nativeModel["id"]); id != "" {
			s.model = id
		}
	}
	if level := stringValue(state["thinkingLevel"]); level != "" {
		s.thinking = level
	}
	s.sessionName = stringValue(state["sessionName"])
	s.mu.Unlock()
	// OMP's get_messages is a transcript of the current durable leaf, so a resumed session
	// already excludes abandoned branches. It is read-only and does not schedule a turn.
	result, err := s.transport.Request(ctx, map[string]any{"type": "get_messages"})
	if err != nil {
		return err
	}
	messages, _ := result["messages"].([]any)
	childrenResult, childrenErr := s.transport.Request(ctx, map[string]any{"type": "get_subagents"})
	if childrenErr != nil {
		childrenResult = nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.timeline) > 0 {
		// Seeded history may already cover the parent, but child recovery still needs the native
		// registry snapshot after a process replacement.
		messages = nil
	}
	if s.subagents == nil {
		s.subagents = make(map[string]sdk.SubagentDescriptor)
	}
	s.restoreOMPHistoryLocked(messages)
	if childrenResult != nil {
		children, _ := childrenResult["subagents"].([]any)
		if children == nil {
			children, _ = childrenResult["children"].([]any)
		}
		for _, rawChild := range children {
			if child, ok := rawChild.(map[string]any); ok {
				s.upsertOMPSubagentLocked(map[string]any{"type": "subagent_lifecycle", "timestamp": child["updatedAt"], "payload": child}, true)
			}
		}
	}
	s.recoverOMPSubagentsLocked()
	return nil
}

func (s *OMPManagedSession) GetState(ctx context.Context) (*sdk.SessionState, error) {
	done := s.idleActivity.begin()
	defer done()

	state, err := s.transport.Request(ctx, map[string]any{"type": "get_state"})
	if err != nil {
		return nil, err
	}
	if !s.noSession && !s.acceptOMPSessionIdentity(state) {
		return nil, errors.New("OMP state does not match the owned session")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	provider, modelID, modelName := s.providerID, s.model, s.model
	s.modelInput = nil
	if nativeModel, ok := state["model"].(map[string]any); ok {
		s.modelInput = ompModelInput(nativeModel)
		if value := stringValue(nativeModel["provider"]); value != "" {
			provider = value
		}
		if value := stringValue(nativeModel["id"]); value != "" {
			modelID = value
		}
		if value := stringValue(nativeModel["name"]); value != "" {
			modelName = value
		}
	}
	if provider == "" {
		provider = "omp"
	}
	thinking := stringValue(state["thinkingLevel"])
	if thinking == "" {
		thinking = s.thinking
	}
	streaming, _ := state["isStreaming"].(bool)
	return &sdk.SessionState{
		SessionID: stringValue(state["sessionId"]), SessionFile: stringValue(state["sessionFile"]), Model: &sdk.Model{Provider: provider, ID: modelID, Name: modelName, Input: append([]string(nil), s.modelInput...)},
		ThinkingLevel: thinking, IsStreaming: streaming || s.status == "running",
		IsCompacting: ompBool(state["isCompacting"]), SessionName: stringValue(state["sessionName"]),
		MessageCount: ompInt(state["messageCount"]), PendingMessageCount: ompInt(state["queuedMessageCount"]),
	}, nil
}
func (s *OMPManagedSession) SetModel(ctx context.Context, provider, modelID string) (*sdk.Model, error) {
	done := s.idleActivity.begin()
	defer done()
	result, err := s.transport.Request(ctx, map[string]any{"type": "set_model", "provider": provider, "modelId": modelID})
	if err != nil {
		return nil, err
	}
	model, _ := result["id"].(string)
	if model == "" {
		model = modelID
	}
	name, _ := result["name"].(string)
	if name == "" {
		name = model
	}
	s.mu.Lock()
	s.model = provider + "/" + model
	s.modelInput = ompModelInput(result)
	s.mu.Unlock()
	return &sdk.Model{Provider: provider, ID: model, Name: name, Input: ompModelInput(result)}, nil
}
func (s *OMPManagedSession) SetThinkingLevel(ctx context.Context, level string) error {
	done := s.idleActivity.begin()
	defer done()
	_, err := s.transport.Request(ctx, map[string]any{"type": "set_thinking_level", "level": level})
	if err == nil {
		s.mu.Lock()
		s.thinking = level
		s.mu.Unlock()
	}
	return err
}

var ompBuiltinCommands = []sdk.SlashCommand{
	{Name: "compact", Description: "Manually compact the session context", ArgumentHint: "[instructions]", Source: "builtin", Kind: "command"},
	{Name: "autocompact", Description: "Toggle automatic context compaction", ArgumentHint: "[on|off|toggle]", Source: "builtin", Kind: "command"},
	{Name: "handoff", Description: "Hand off from planning to implementation", ArgumentHint: "[instructions]", Source: "builtin", Kind: "command"},
	{Name: "rewind", Description: "Rewind the conversation", ArgumentHint: "<messageId>", Source: "builtin", Kind: "command"},
}

func ompCommandsWithBuiltins(commands []sdk.SlashCommand) []sdk.SlashCommand {
	out := append([]sdk.SlashCommand(nil), ompBuiltinCommands...)
	seen := make(map[string]bool, len(out))
	for _, command := range out {
		seen[command.Name] = true
	}
	for _, command := range commands {
		if !seen[command.Name] {
			out = append(out, command)
			seen[command.Name] = true
		}
	}
	return out
}

func (s *OMPManagedSession) GetCommands(ctx context.Context) ([]sdk.SlashCommand, error) {
	done := s.idleActivity.begin()
	defer done()
	s.mu.Lock()
	if len(s.commands) > 0 {
		out := append([]sdk.SlashCommand(nil), s.commands...)
		if s.providerID != "" {
			out = ompCommandsWithBuiltins(out)
		}
		s.mu.Unlock()
		return out, nil
	}
	s.mu.Unlock()
	result, err := s.transport.Request(ctx, map[string]any{"type": "get_available_commands"})
	if err != nil {
		return nil, err
	}
	commands := mapOMPCommands(result["commands"])
	if s.providerID != "" {
		commands = ompCommandsWithBuiltins(commands)
	}
	s.mu.Lock()
	s.commands = append([]sdk.SlashCommand(nil), commands...)
	s.mu.Unlock()
	return commands, nil
}
func mapOMPCommands(raw any) []sdk.SlashCommand {
	rows, _ := raw.([]any)
	out := make([]sdk.SlashCommand, 0, len(rows))
	for _, item := range rows {
		entry, _ := item.(map[string]any)
		name := stringValue(entry["name"])
		if name == "" {
			continue
		}
		hint := ""
		if input, ok := entry["input"].(map[string]any); ok {
			hint = stringValue(input["hint"])
		}
		out = append(out, sdk.SlashCommand{Name: name, Description: stringValue(entry["description"]), ArgumentHint: hint, Kind: "command", Source: stringValue(entry["source"]), Scope: "omp"})
	}
	return out
}

func (s *OMPManagedSession) PendingPermissions() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]map[string]any, 0, len(s.pendingPermissions))
	for _, request := range s.pendingPermissions {
		out = append(out, request)
	}
	return out
}

func (s *OMPManagedSession) RespondToPermission(requestID string, response map[string]any) error {
	return s.RespondToPendingPermission(requestID, response, nil)
}

func (s *OMPManagedSession) RespondToPendingPermission(requestID string, response, expected map[string]any) error {
	done := s.idleActivity.begin()
	defer done()
	s.mu.Lock()
	request, ok := s.pendingPermissions[requestID]
	if !ok || expected != nil && !sdk.SamePermission(expected, request) {
		s.mu.Unlock()
		return fmt.Errorf("unknown OMP permission request %q", requestID)
	}
	method := stringValue(request["method"])
	wire := map[string]any{"type": "extension_ui_response", "id": requestID}
	behavior, _ := response["behavior"].(string)
	if method == "form" {
		updated, _ := response["updatedInput"].(map[string]any)
		answers, _ := updated["answers"].(map[string]any)
		if response["behavior"] != "allow" {
			wire["cancelled"] = true
		} else {
			data := make(map[string]any, len(answers))
			optionValues, _ := request["metadata"].(map[string]any)["optionValues"].(map[string]map[string]string)
			for _, raw := range request["input"].(map[string]any)["questions"].([]any) {
				question, _ := raw.(map[string]any)
				name := stringValue(question["header"])
				if name == "" {
					continue
				}
				answer, exists := answers[name]
				if !exists {
					answer = answers[stringValue(question["question"])]
				}
				if answer == nil {
					defaults := make([]string, 0)
					for _, rawOption := range question["options"].([]any) {
						option, _ := rawOption.(map[string]any)
						if option["description"] == "Default" {
							defaults = append(defaults, stringValue(option["label"]))
						}
					}
					if question["multiSelect"] == true {
						if len(defaults) > 0 {
							answer = defaults
						}
					} else if len(defaults) > 0 {
						answer = defaults[0]
					}
				}
				if answer != nil || question["allowEmpty"] == true {
					if values := optionValues[name]; values != nil {
						switch selected := answer.(type) {
						case string:
							if value, ok := values[selected]; ok {
								answer = value
							}
						case []string:
							mapped := make([]string, 0, len(selected))
							for _, label := range selected {
								if value, ok := values[label]; ok {
									mapped = append(mapped, value)
								}
							}
							answer = mapped
						case []any:
							mapped := make([]string, 0, len(selected))
							for _, item := range selected {
								label, _ := item.(string)
								if value, ok := values[label]; ok {
									mapped = append(mapped, value)
								}
							}
							answer = mapped
						}
					}
					data[name] = answer
				}
			}
			if len(data) == 0 {
				wire["cancelled"] = true
			} else {
				wire["data"] = data
			}
		}
	} else if method == "input" || method == "editor" || request["kind"] == "question" {
		var answers map[string]any
		if direct, ok := response["answers"].(map[string]any); ok {
			answers = direct
		}
		if answers == nil {
			updated, _ := response["updatedInput"].(map[string]any)
			answers, _ = updated["answers"].(map[string]any)
		}
		var answer string
		answerProvided := false
		metadata, _ := request["metadata"].(map[string]any)
		header := stringValue(metadata["answerHeader"])
		if value, exists := answers[header]; exists && header != "" {
			answer, answerProvided = value.(string)
		} else {
			for _, value := range answers {
				if text, ok := value.(string); ok {
					answer, answerProvided = text, true
					break
				}
			}
		}
		if method == "confirm" {
			wire["confirmed"] = strings.EqualFold(strings.TrimSpace(answer), "yes")
		} else if answerProvided || ompQuestionAllowsEmpty(request) {
			if method == "select" {
				if metadata, ok := request["metadata"].(map[string]any); ok {
					if values, ok := metadata["optionValues"].(map[string]any); ok {
						if native, exists := values[answer]; exists {
							answer = stringValue(native)
						}
					}
				}
			}
			wire["value"] = answer
		} else {
			wire["cancelled"] = true
		}
	} else {
		actions, _ := request["actions"].([]map[string]any)
		selected := stringValue(response["selectedActionId"])
		if selected == "" {
			if metadata, ok := request["metadata"].(map[string]any); ok {
				if behavior == "allow" {
					selected = stringValue(metadata["defaultActionId"])
				} else if behavior == "deny" {
					selected = stringValue(metadata["defaultDenyActionId"])
				}
			}
		}
		selectedLabel := ""
		for _, action := range actions {
			if action["id"] == selected {
				selectedLabel = stringValue(action["label"])
				break
			}
		}
		if behavior != "allow" {
			if selectedLabel != "" {
				wire["value"] = selectedLabel
			} else if method == "confirm" {
				wire["confirmed"] = false
			} else {
				wire["cancelled"] = true
			}
		} else if method == "confirm" {
			wire["confirmed"] = selectedLabel != "No" && selectedLabel != "false"
		} else if selectedLabel != "" {
			wire["value"] = selectedLabel
		} else {
			wire["cancelled"] = true
		}
	}
	s.mu.Unlock()
	if err := s.transport.Send(wire); err != nil {
		return err
	}
	s.mu.Lock()
	if sdk.SamePermission(s.pendingPermissions[requestID], request) {
		delete(s.pendingPermissions, requestID)
	}
	s.mu.Unlock()
	return nil
}

func (s *OMPManagedSession) RewindCapabilities() RewindCapabilities {
	return RewindCapabilities{Conversation: true}
}

func (s *OMPManagedSession) RewindConversation(ctx context.Context, messageID string) error {
	done := s.idleActivity.begin()
	defer done()
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return sdk.RewindRefused{Err: errors.New("rewind needs a message id")}
	}
	_, err := s.transport.Request(ctx, map[string]any{"type": "branch", "entryId": messageID})
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.timeline = nil
	s.seq = 0
	s.activeTextIdx, s.activeThinkIdx = -1, -1
	s.mu.Unlock()
	return nil
}

func (s *OMPManagedSession) handleSlashCommand(ctx context.Context, message string) (bool, error) {
	trimmed := strings.TrimSpace(message)
	if !strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "//") {
		return false, nil
	}
	name, args, _ := strings.Cut(strings.TrimPrefix(trimmed, "/"), " ")
	name, args = strings.TrimSpace(name), strings.TrimSpace(args)
	if name == "" {
		return false, nil
	}
	switch name {
	case "compact":
		_, err := s.transport.Request(omp.WithNoRequestTimeout(ctx), map[string]any{"type": "compact", "customInstructions": args})
		if err == nil {
			s.handleEvent(map[string]any{"type": "compaction_start", "reason": "manual"})
			s.handleEvent(map[string]any{"type": "compaction_end", "reason": "manual"})
		}
		return true, err
	case "autocompact":
		enabled := strings.EqualFold(args, "on")
		if strings.EqualFold(args, "toggle") || args == "" {
			state, err := s.GetState(ctx)
			if err != nil {
				return true, err
			}
			enabled = !state.AutoCompactionEnabled
		} else if !enabled && !strings.EqualFold(args, "off") {
			return true, fmt.Errorf("usage: /autocompact [on|off|toggle]")
		}
		_, err := s.transport.Request(ctx, map[string]any{"type": "set_auto_compaction", "enabled": enabled})
		if err == nil {
			s.mu.Lock()
			if s.featureValues == nil {
				s.featureValues = map[string]any{}
			}
			s.featureValues["auto_compaction"] = enabled
			s.mu.Unlock()
		}
		return true, err
	case "handoff":
		_, err := s.transport.Request(ctx, map[string]any{"type": "handoff", "customInstructions": args})
		return true, err
	case "rewind":
		return true, s.RewindConversation(ctx, args)
	default:
		return false, nil
	}
}

func (s *OMPManagedSession) SubagentTimeline(_ string, subagentID string) ([]sdk.TimelineEntry, error) {
	done := s.idleActivity.begin()
	defer done()
	s.mu.Lock()
	rows := append([]sdk.TimelineEntry(nil), s.subagentTimelines[subagentID]...)
	descriptor := s.subagents[subagentID]
	s.mu.Unlock()
	if len(rows) > 0 {
		return rows, nil
	}
	// The native API resolves the child's current durable branch. Fall back to its session file
	// when older OMP versions do not expose the child transcript command.
	result, err := s.transport.Request(context.Background(), map[string]any{"type": "get_subagent_messages", "subagentId": subagentID, "sessionFile": descriptor.SessionFile})
	if err == nil {
		if messages, ok := result["messages"].([]any); ok {
			if restored := mapOMPChildMessages(messages); len(restored) > 0 {
				return restored, nil
			}
		}
	}
	if descriptor.SessionFile == "" {
		return nil, nil
	}
	return loadOMPChildTimeline(descriptor.SessionFile)
}

func (s *OMPManagedSession) ListSubagents(parentAgentID string) []sdk.SubagentDescriptor {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]sdk.SubagentDescriptor, 0, len(s.subagents))
	for _, descriptor := range s.subagents {
		if descriptor.ParentAgentID == "" {
			descriptor.ParentAgentID = parentAgentID
		}
		out = append(out, descriptor)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out
}
func (s *OMPManagedSession) GetSubagent(parentAgentID, id string) (sdk.SubagentDescriptor, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	descriptor, ok := s.subagents[id]
	if ok && descriptor.ParentAgentID == "" {
		descriptor.ParentAgentID = parentAgentID
	}
	return descriptor, ok
}
func (s *OMPManagedSession) upsertOMPSubagentLocked(event map[string]any, lifecycle bool) {
	payload, _ := event["payload"].(map[string]any)
	if payload == nil {
		return
	}
	id := stringValue(payload["id"])
	progress, isProgress := payload["progress"].(map[string]any)
	if lifecycle {
		if id == "" {
			return
		}
	} else {
		if isProgress {
			id = stringValue(progress["id"])
		}
		if id == "" {
			return
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if eventAt := ompHistoryTimestamp(event["timestamp"]); eventAt != "" {
		now = eventAt
	}
	descriptor, exists := s.subagents[id]
	if !exists {
		createdAt := stringValue(payload["createdAt"])
		if createdAt == "" {
			createdAt = now
		}
		descriptor = sdk.SubagentDescriptor{ID: id, Provider: s.providerID, Status: "running", CreatedAt: createdAt, UpdatedAt: now}
	}
	if agent := stringValue(payload["agent"]); agent != "" {
		descriptor.Title = &agent
	}
	if description := stringValue(payload["description"]); description != "" {
		descriptor.Description = &description
	}
	if task := stringValue(payload["task"]); task != "" {
		descriptor.Description = &task
	}
	if toolCallID := stringValue(payload["parentToolCallId"]); toolCallID != "" {
		descriptor.ToolCallID = &toolCallID
	}
	if parentSubagentID := stringValue(payload["parentSubagentId"]); parentSubagentID != "" {
		descriptor.ParentSubagentID = &parentSubagentID
	}
	if lifecycle {
		switch stringValue(payload["status"]) {
		case "started", "running", "pending":
			descriptor.Status = "running"
		case "completed":
			descriptor.Status = "completed"
		case "failed":
			descriptor.Status = "failed"
		case "aborted":
			descriptor.Status = "canceled"
		}
	} else if progress, ok := payload["progress"].(map[string]any); ok {
		if description := stringValue(progress["description"]); description != "" {
			descriptor.Description = &description
		} else if assignment := stringValue(payload["assignment"]); assignment != "" {
			descriptor.Description = &assignment
		}
		if model := stringValue(progress["resolvedModel"]); model != "" {
			descriptor.Model = &model
			descriptor.Title = ompSubagentTitle(stringValue(payload["agent"]), model)
		}
		switch stringValue(progress["status"]) {
		case "pending":
			descriptor.Status = "running"
		case "running":
			descriptor.Status = "running"
		case "completed":
			descriptor.Status = "completed"
		case "failed":
			descriptor.Status = "failed"
		case "aborted":
			descriptor.Status = "canceled"
		}
	}
	if sessionFile := stringValue(payload["sessionFile"]); sessionFile != "" {
		descriptor.SessionFile = sessionFile
	}
	descriptor.SessionID = id
	descriptor.UpdatedAt = now
	s.subagents[id] = descriptor
}

func ompSubagentTitle(title, model string) *string {
	title = strings.TrimSpace(title)
	if title == "" {
		title = "OMP subagent"
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return &title
	}
	separator := strings.IndexByte(model, '/')
	if separator <= 0 || separator == len(model)-1 {
		title += " · " + model
	} else {
		title += " · " + model[separator+1:] + " (" + model[:separator] + ")"
	}
	return &title
}

func (s *OMPManagedSession) OnEvent(fn func(map[string]any)) func() {
	s.mu.Lock()
	id := s.nextSub
	s.nextSub++
	s.subs[id] = fn
	s.mu.Unlock()
	return func() { s.mu.Lock(); delete(s.subs, id); s.mu.Unlock() }
}
func (s *OMPManagedSession) AppendTimelineItem(item sdk.TimelineItem) sdk.TimelineEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.appendLocked(item)
}
func (s *OMPManagedSession) Close() error {
	s.mu.Lock()
	s.closed = true
	s.status = "closed"
	s.finishLocked()
	s.frames.Stop()
	s.mu.Unlock()
	s.hostTools.close()
	err := errors.Join(s.transport.Close(), s.promptImages.Close())
	if s.backgroundCleanup != nil {
		s.backgroundCleanup()
	}
	return err
}

func (s *OMPManagedSession) appendVisibleItemLocked(item sdk.TimelineItem) map[string]any {
	entry := s.appendLocked(item)
	return ompTimelineEvent(entry)
}

func ompStatusTool(name, callID, label, text, status string, metadata map[string]any) sdk.TimelineItem {
	return sdk.TimelineItem{Type: "tool_call", CallID: callID, Name: name, Status: status, Detail: map[string]any{"type": "plain_text", "label": label, "text": text}, Metadata: metadata}
}

func ompTodoItem(raw map[string]any) sdk.TaskItem {
	status := stringValue(raw["status"])
	return sdk.TaskItem{Text: stringValue(raw["content"]), Status: status, Completed: status == "completed"}
}

func ompTodoTimeline(raw any) (sdk.TimelineItem, bool) {
	rows, ok := raw.([]any)
	if !ok {
		if result, ok := raw.(map[string]any); ok {
			if details, ok := result["details"].(map[string]any); ok {
				if phases, ok := details["phases"].([]any); ok {
					for _, phaseRaw := range phases {
						if phase, ok := phaseRaw.(map[string]any); ok {
							if tasks, ok := phase["tasks"].([]any); ok {
								rows = append(rows, tasks...)
							}
						}
					}
				}
			}
		}
	}
	if len(rows) == 0 {
		return sdk.TimelineItem{}, false
	}
	items := make([]sdk.TaskItem, 0, len(rows))
	for _, value := range rows {
		row, ok := value.(map[string]any)
		if ok {
			items = append(items, ompTodoItem(row))
		}
	}
	if len(items) == 0 {
		return sdk.TimelineItem{}, false
	}
	return sdk.TimelineItem{Type: "todo", Items: items}, true
}

func ompCustomTimeline(message map[string]any) (sdk.TimelineItem, bool) {
	customType := stringValue(message["customType"])
	if customType == "" {
		return sdk.TimelineItem{}, false
	}
	display, ok := message["display"].(bool)
	if !ok {
		display = true
	}
	content := ompMessageText(message["content"])
	if content == "" {
		content = stringValue(message["text"])
	}
	return sdk.TimelineItem{Type: "custom_message", CustomType: customType, Display: display, Content: content, Details: message["details"]}, true
}

func (s *OMPManagedSession) appendTelemetryLocked(event map[string]any) []map[string]any {
	typ := stringValue(event["type"])
	var item sdk.TimelineItem
	switch typ {
	case "notice":
		level := stringValue(event["level"])
		if level == "" {
			level = "info"
		}
		item = sdk.TimelineItem{Type: "notification", Level: level, Message: stringValue(event["message"])}
	case "goal_updated":
		goal, _ := event["goal"].(map[string]any)
		objective := stringValue(goal["objective"])
		if objective == "" {
			objective = "OMP goal updated"
		}
		item = ompStatusTool("omp_goal_updated", "omp-goal:"+stringValue(goal["id"]), "OMP goal "+stringValue(goal["status"]), objective, "completed", map[string]any{"synthetic": true, "source": "omp_goal_updated"})
	case "auto_retry_start":
		attempt := ompInt(event["attempt"])
		max := ompInt(event["maxAttempts"])
		item = ompStatusTool("omp_auto_retry", fmt.Sprintf("omp-auto-retry:%d", attempt), fmt.Sprintf("OMP retry %d/%d", attempt, max), stringValue(event["errorMessage"]), "running", map[string]any{"synthetic": true, "source": typ})
	case "auto_retry_end":
		attempt := ompInt(event["attempt"])
		status, text := "failed", stringValue(event["finalError"])
		if ompBool(event["success"]) {
			status, text = "completed", "Retry recovered."
		}
		item = ompStatusTool("omp_auto_retry", fmt.Sprintf("omp-auto-retry:%d", attempt), "OMP retry", text, status, map[string]any{"synthetic": true, "source": typ})
	case "retry_fallback_applied", "retry_fallback_succeeded":
		item = ompStatusTool("omp_retry_fallback", "omp-retry-fallback:"+typ, "OMP retry fallback", stringValue(event["model"]), "completed", map[string]any{"synthetic": true, "source": typ})
	default:
		return nil
	}
	return []map[string]any{s.appendVisibleItemLocked(item)}
}

func (s *OMPManagedSession) appendCompactionLocked(event map[string]any) []map[string]any {
	typ := stringValue(event["type"])
	trigger := "auto"
	if stringValue(event["reason"]) == "manual" {
		trigger = "manual"
	}
	if typ == "auto_compaction_start" || typ == "compaction_start" {
		entry := s.appendLocked(sdk.TimelineItem{Type: "compaction", Status: "loading", Trigger: trigger})
		s.activeCompactionIdx = len(s.timeline) - 1
		s.compactionActive = true
		return []map[string]any{ompTimelineEvent(entry)}
	}
	if !s.compactionActive || s.activeCompactionIdx < 0 || s.activeCompactionIdx >= len(s.timeline) {
		entry := s.appendLocked(sdk.TimelineItem{Type: "compaction", Status: "completed", Trigger: trigger})
		return []map[string]any{ompTimelineEvent(entry)}
	}
	entry := &s.timeline[s.activeCompactionIdx]
	entry.Item.Status = "completed"
	entry.Item.Trigger = trigger
	if result, ok := event["result"].(map[string]any); ok {
		entry.Item.PreTokens = ompInt(result["tokensBefore"])
	}
	if ompBool(event["aborted"]) || stringValue(event["errorMessage"]) != "" {
		entry.Item.CompactionReason = ""
	} else {
		entry.Item.CompactionReason = stringValue(event["reason"])
	}
	s.activeCompactionIdx = -1
	s.compactionActive = false
	return []map[string]any{map[string]any{"type": "byspace_stream_timeline", "seq": entry.SeqEnd, "turnId": s.turnID, "item": entry.Item}}
}

func (s *OMPManagedSession) handleEvent(event map[string]any) {
	if event["type"] == "extension_ui_request" && event["method"] == "setStatus" && event["statusKey"] == "byspace:background-work" {
		s.mu.Lock()
		unchanged := s.backgroundWork.observed && s.backgroundWork.text == stringValue(event["statusText"])
		s.mu.Unlock()
		if unchanged {
			return
		}
	}
	done := s.idleActivity.begin()
	defer done()
	s.mu.Lock()
	var emitted []map[string]any
	switch event["type"] {
	case "agent_start", "turn_start":
		if !s.turnStartedEmitted {
			s.status = "running"
			s.turnStartedEmitted = true
			emitted = append(emitted, map[string]any{"type": "byspace_turn_started", "turnId": s.turnID, "turnToken": s.turnToken})
		}
	case "prompt_result":
		s.handlePromptResultLocked(event)
	case "model_changed":
		modelID := stringValue(event["modelId"])
		model, _ := event["model"].(map[string]any)
		s.modelInput = ompModelInput(model)
		if modelID == "" && model != nil {
			modelID = stringValue(model["id"])
			if provider := stringValue(model["provider"]); provider != "" && modelID != "" {
				modelID = provider + "/" + modelID
			}
		}
		if modelID != "" {
			s.model = modelID
		}
		emitted = append(emitted, map[string]any{"type": "model_changed", "provider": s.providerID, "modelId": s.model})
	case "thinking_level_changed":
		level := stringValue(event["configured"])
		if level == "" {
			level = stringValue(event["thinkingLevel"])
		}
		if level != "" {
			s.thinking = level
		}
		emitted = append(emitted, map[string]any{"type": "thinking_option_changed", "provider": s.providerID, "thinkingOptionId": s.thinking})
	case "subagent_lifecycle":
		s.upsertOMPSubagentLocked(event, true)
		if payload, ok := event["payload"].(map[string]any); ok {
			if sub, ok := s.subagents[stringValue(payload["id"])]; ok {
				emitted = append(emitted, map[string]any{"type": "byspace_provider_subagents", "kind": "upsert", "subagent": sub})
			}
		}
	case "subagent_event":
		if payload, ok := event["payload"].(map[string]any); ok {
			if s.subagentTimelines == nil {
				s.subagentTimelines = make(map[string][]sdk.TimelineEntry)
			}
			childID := stringValue(payload["id"])
			nested, _ := payload["event"].(map[string]any)
			if childID != "" {
				if message, ok := nested["message"].(map[string]any); ok {
					if item, ok := ompCustomTimeline(message); ok {
						n := len(s.subagentTimelines[childID]) + 1
						s.subagentTimelines[childID] = append(s.subagentTimelines[childID], sdk.TimelineEntry{Seq: n, SeqEnd: n, TurnID: s.turnID, Timestamp: time.Now().UTC().Format(time.RFC3339Nano), Item: item})
					}
				}
			}
		}
	case "subagent_progress":
		s.upsertOMPSubagentLocked(event, false)
		if payload, ok := event["payload"].(map[string]any); ok {
			if progress, ok := payload["progress"].(map[string]any); ok {
				if sub, ok := s.subagents[stringValue(progress["id"])]; ok {
					emitted = append(emitted, map[string]any{"type": "byspace_provider_subagents", "kind": "upsert", "subagent": sub})
				}
			}
		}
	case "todo_reminder":
		if item, ok := ompTodoTimeline(event["todos"]); ok {
			emitted = append(emitted, s.appendVisibleItemLocked(item))
		}
	case "notice", "goal_updated", "auto_retry_start", "auto_retry_end", "retry_fallback_applied", "retry_fallback_succeeded":
		emitted = append(emitted, s.appendTelemetryLocked(event)...)
	case "compaction_start", "compaction_end", "auto_compaction_start", "auto_compaction_end":
		emitted = append(emitted, s.appendCompactionLocked(event)...)
	case "available_commands_update":
		commands := mapOMPCommands(event["commands"])
		if s.providerID != "" {
			commands = ompCommandsWithBuiltins(commands)
		}
		s.commands = append([]sdk.SlashCommand(nil), commands...)
		emitted = append(emitted, map[string]any{"type": "commands_updated", "commands": commands})
	case "custom_message":
		if item, ok := ompCustomTimeline(event); ok {
			emitted = append(emitted, s.appendVisibleItemLocked(item))
		}
	case "message_start":
		message, _ := event["message"].(map[string]any)
		if message["role"] == "assistant" {
			s.activeTextIdx = -1
			s.activeThinkIdx = -1
			s.activeMessageID = stringValue(message["responseId"])
		}
	case "message_update":
		message, _ := event["message"].(map[string]any)
		if message != nil && message["role"] != "assistant" {
			break
		}
		messageID := stringValue(event["messageId"])
		if messageID == "" && message != nil {
			messageID = stringValue(message["responseId"])
		}
		if messageID != "" {
			s.activeMessageID = messageID
		}
		update, _ := event["assistantMessageEvent"].(map[string]any)
		delta := stringValue(update["delta"])
		switch update["type"] {
		case "text_delta":
			if delta != "" {
				if s.activeTextIdx < 0 || s.activeTextIdx >= len(s.timeline) {
					s.activeTextIdx = s.appendStreamRowLocked(sdk.TimelineItem{Type: "assistant_message", MessageID: s.activeMessageID})
				}
				s.timeline[s.activeTextIdx].Item.Text += delta
				if s.frames.AddText(s.activeTextIdx, sdk.TimelineItem{Type: "assistant_message", Text: delta, MessageID: s.activeMessageID}, s.turnID) {
					emitted = append(emitted, s.flushFramesLocked()...)
				}
			}
		case "thinking_delta":
			if delta != "" {
				if s.activeThinkIdx < 0 || s.activeThinkIdx >= len(s.timeline) {
					s.activeThinkIdx = s.appendStreamRowLocked(sdk.TimelineItem{Type: "reasoning"})
				}
				s.timeline[s.activeThinkIdx].Item.Text += delta
				if s.frames.AddText(s.activeThinkIdx, sdk.TimelineItem{Type: "reasoning", Text: delta}, s.turnID) {
					emitted = append(emitted, s.flushFramesLocked()...)
				}
			}
		}
	case "message_end":
		message, _ := event["message"].(map[string]any)
		role := stringValue(message["role"])
		if role == "assistant" {
			emitted = append(emitted, s.mapCompleteAssistantMessageLocked(message)...)
			emitted = append(emitted, s.flushFramesLocked()...)
			s.activeTextIdx = -1
			s.activeThinkIdx = -1
			s.activeMessageID = ""
		} else if role == "custom" {
			if item, ok := ompCustomTimeline(message); ok {
				emitted = append(emitted, s.appendVisibleItemLocked(item))
			}
		} else if role == "user" {
			text := sdk.StripChatHistory(ompMessageText(message["content"]))
			if text != "" {
				if len(s.timeline) > 0 {
					last := s.timeline[len(s.timeline)-1]
					if last.Item.Type == "user_message" && last.Item.Text == text && last.Item.OptimisticMessageID != "" {
						break
					}
				}
				entry := s.appendLocked(sdk.TimelineItem{Type: "user_message", Text: text})
				emitted = append(emitted, ompTimelineEvent(entry))
			}
		}
	case "tool_execution_start":
		emitted = append(emitted, s.updateToolCallLocked(event, "running", nil, nil)...)
	case "tool_execution_update":
		emitted = append(emitted, s.updateToolCallLocked(event, "running", event["partialResult"], nil)...)
	case "tool_execution_end":
		status := "completed"
		var callErr any
		if failed, _ := event["isError"].(bool); failed {
			status = "failed"
			callErr = event["result"]
		}
		emitted = append(emitted, s.updateToolCallLocked(event, status, event["result"], callErr)...)
		if stringValue(event["toolName"]) == "todo" {
			if item, ok := ompTodoTimeline(event["result"]); ok {
				emitted = append(emitted, s.appendVisibleItemLocked(item))
			}
		}
	case "extension_ui_request":
		method := stringValue(event["method"])
		if method == "notify" {
			message := stringValue(event["message"])
			if message != "" {
				level := stringValue(event["notifyType"])
				if level != "warning" && level != "error" {
					level = "info"
				}
				entry := s.appendLocked(sdk.TimelineItem{Type: "notification", Level: level, Message: message})
				emitted = append(emitted, ompTimelineEvent(entry))
			}
			break
		}
		if method == "setStatus" {
			if stringValue(event["statusKey"]) == "byspace:background-work" {
				s.recordOMPBackgroundSafetyLocked(stringValue(event["statusText"]))
				var snapshot map[string]any
				if json.Unmarshal([]byte(stringValue(event["statusText"])), &snapshot) == nil {
					emitted = append(emitted, map[string]any{"type": "background_work", "provider": s.providerID, "items": snapshot["jobs"]})
				}
			}
			break
		}
		if method == "cancel" {
			if targetID := stringValue(event["targetId"]); targetID != "" {
				delete(s.pendingPermissions, targetID)
				emitted = append(emitted, map[string]any{"type": "permission_resolved", "requestId": targetID, "resolution": map[string]any{"behavior": "deny", "message": "OMP closed the question."}})
			}
			break
		}
		if request, ok := mapOMPUIRequest(event); ok {
			s.pendingPermissions[stringValue(request["id"])] = request
			emitted = append(emitted, map[string]any{"type": "permission_requested", "request": request, "turnId": s.turnID})
		} else if method != "notify" && method != "setStatus" {
			_ = s.transport.Send(map[string]any{"type": "extension_ui_response", "id": event["id"], "cancelled": true})
		}
	case "agent_end":
		terminal, hasTerminal := event["isTerminal"].(bool)
		if !hasTerminal {
			terminal = !ompBool(event["willRetry"])
		}
		if terminal {
			emitted = append(emitted, s.flushFramesLocked()...)
			s.status = "idle"
			s.finishLocked()
			eventType := "byspace_turn_completed"
			if ompBool(event["aborted"]) {
				eventType = "byspace_turn_canceled"
			}
			if errorText := stringValue(event["errorMessage"]); errorText != "" {
				eventType = "byspace_turn_failed"
				emitted = append(emitted, map[string]any{"type": eventType, "turnId": s.turnID, "turnToken": s.turnToken, "error": errorText})
			} else {
				emitted = append(emitted, map[string]any{"type": eventType, "turnId": s.turnID, "turnToken": s.turnToken})
			}
			s.turnStartedEmitted = false
			turnID := s.turnID
			s.scheduleOMPActivity(func() { s.refreshUsageEventForTurn(turnID) })
		}
	}
	callbacks := s.copySubscribersLocked()
	s.mu.Unlock()
	for _, event := range emitted {
		for _, fn := range callbacks {
			fn(event)
		}
	}
}

func mapOMPUIRequest(event map[string]any) (map[string]any, bool) {
	id, method := stringValue(event["id"]), stringValue(event["method"])
	if id == "" {
		return nil, false
	}
	title := stringValue(event["title"])
	if title == "" {
		title = stringValue(event["message"])
	}
	if method == "form" {
		questions, optionValues, ok := mapOMPHTMLForm(stringValue(event["html"]))
		if !ok {
			return nil, false
		}
		return map[string]any{"id": id, "method": method, "provider": "omp", "name": "OMP form", "kind": "question", "title": title, "input": map[string]any{"questions": questions}, "metadata": map[string]any{"extensionUiMethod": "form", "optionValues": optionValues}}, true
	}
	if method == "select" && isOMPApprovalRequest(event, title) {
		choices, _ := event["options"].([]any)
		actions := make([]map[string]any, 0, len(choices))
		scopes := make(map[string]string)
		defaultActionID := ""
		defaultDenyActionID := ""
		for i, raw := range choices {
			label, ok := raw.(string)
			if !ok || strings.TrimSpace(label) == "" {
				continue
			}
			behavior, scope := ompApprovalAction(label)
			if behavior == "unknown" {
				continue
			}
			actionID := fmt.Sprintf("option-%d", i)
			actions = append(actions, map[string]any{"id": actionID, "label": label, "behavior": behavior})
			scopes[actionID] = scope
			if defaultActionID == "" && behavior == "allow" && scope == "once" {
				defaultActionID = actionID
			}
			if defaultDenyActionID == "" && behavior == "deny" {
				defaultDenyActionID = actionID
			}
		}
		if len(actions) < 2 {
			return nil, false
		}
		if defaultActionID == "" {
			for _, action := range actions {
				if action["behavior"] == "allow" {
					defaultActionID = stringValue(action["id"])
					break
				}
			}
		}
		toolName := firstString(event, "toolName", "tool", "name")
		if toolName == "" {
			toolName = strings.TrimSpace(strings.TrimPrefix(title, "Allow tool:"))
		}
		toolInput := firstValue(event, "toolInput", "args", "input", "arguments")
		if toolInput == nil {
			toolInput = map[string]any{}
		}
		detail := sdk.BuildToolCallDetail(toolName, toolInput, nil)
		if title == "" {
			title = "Allow tool: " + toolName
		}
		if explicit := stringValue(event["defaultOption"]); explicit != "" {
			for _, action := range actions {
				if action["label"] == explicit || action["id"] == explicit {
					defaultActionID = stringValue(action["id"])
					break
				}
			}
		}
		return map[string]any{
			"id": id, "method": method, "provider": "omp", "name": toolName, "kind": "tool", "title": title,
			"input": toolInput, "detail": detail, "actions": actions,
			"metadata": map[string]any{"extensionUiMethod": method, "nativeActionScopes": scopes, "defaultActionId": defaultActionID, "defaultDenyActionId": defaultDenyActionID, "rawRequest": event},
		}, true
	}
	if method != "select" && method != "confirm" && method != "input" && method != "editor" {
		return nil, false
	}
	if title == "" {
		title = "Enter a response"
	}
	options, optionValues := ompQuestionOptions(event["options"])
	if method == "confirm" {
		options = []map[string]any{{"label": "Yes"}, {"label": "No"}}
	}
	if method == "input" || method == "editor" {
		options = []map[string]any{}
	}
	question := map[string]any{"question": title, "header": "Response", "options": options, "multiSelect": false}
	if placeholder := stringValue(event["placeholder"]); placeholder != "" {
		question["placeholder"] = placeholder
	}
	if method == "input" || method == "editor" {
		placeholder := strings.ToLower(stringValue(event["placeholder"]))
		allowEmpty := event["allowEmpty"] == true || event["optional"] == true || strings.Contains(placeholder, "optional") || strings.Contains(placeholder, "skip")
		if allowEmpty {
			question["allowEmpty"] = true
			question["submitOnDismiss"] = true
			question["dismissLabel"] = "Skip"
		}
	}
	return map[string]any{"id": id, "method": method, "provider": "omp", "name": "OMP " + method, "kind": "question", "title": title, "input": map[string]any{"questions": []any{question}}, "metadata": map[string]any{"extensionUiMethod": method, "answerHeader": "Response", "optionValues": optionValues}}, true
}

func ompQuestionAllowsEmpty(request map[string]any) bool {
	input, _ := request["input"].(map[string]any)
	questions, _ := input["questions"].([]any)
	if len(questions) != 1 {
		return false
	}
	question, _ := questions[0].(map[string]any)
	return question["allowEmpty"] == true
}

func ompQuestionOptions(raw any) ([]map[string]any, map[string]any) {
	values, _ := raw.([]any)
	options := make([]map[string]any, 0, len(values))
	nativeValues := make(map[string]any)
	for _, value := range values {
		switch option := value.(type) {
		case string:
			options = append(options, map[string]any{"label": option})
			nativeValues[option] = option
		case map[string]any:
			label := firstString(option, "label", "value", "name")
			if label == "" {
				continue
			}
			item := map[string]any{"label": label}
			if description := stringValue(option["description"]); description != "" {
				item["description"] = description
			}
			options = append(options, item)
			if value, exists := option["value"]; exists {
				nativeValues[label] = value
			} else {
				nativeValues[label] = label
			}
		}
	}
	return options, nativeValues
}

func isOMPApprovalRequest(event map[string]any, title string) bool {
	if strings.Contains(strings.ToLower(title), "allow tool:") {
		return true
	}
	if firstString(event, "toolName", "tool") == "" {
		return false
	}
	options, _ := event["options"].([]any)
	allow, deny := false, false
	for _, raw := range options {
		label, _ := raw.(string)
		behavior, _ := ompApprovalAction(label)
		allow = allow || behavior == "allow"
		deny = deny || behavior == "deny"
	}
	return allow && deny
}

func ompApprovalAction(label string) (behavior, scope string) {
	lower := strings.ToLower(strings.TrimSpace(label))
	if strings.Contains(lower, "deny") || strings.Contains(lower, "reject") {
		return "deny", "none"
	}
	scope = "once"
	if strings.Contains(lower, "always") || strings.Contains(lower, "remember") || strings.Contains(lower, "permanent") {
		scope = "always"
	} else if strings.Contains(lower, "session") {
		scope = "session"
	} else if strings.Contains(lower, "project") || strings.Contains(lower, "workspace") {
		scope = "project"
	}
	return "allow", scope
}

func ompToolNameFromTitle(title string) string {
	lower := strings.ToLower(title)
	const prefix = "allow tool:"
	if at := strings.Index(lower, prefix); at >= 0 {
		return strings.TrimSpace(title[at+len(prefix):])
	}
	return ""
}

func firstString(values map[string]any, keys ...string) string {
	for _, key := range keys {
		if value := stringValue(values[key]); value != "" {
			return value
		}
	}
	return ""
}

func firstValue(values map[string]any, keys ...string) any {
	for _, key := range keys {
		if value, ok := values[key]; ok && value != nil {
			return value
		}
	}
	return nil
}

func (s *OMPManagedSession) updateToolCallLocked(event map[string]any, status string, result, callErr any) []map[string]any {
	callID := stringValue(event["toolCallId"])
	name := stringValue(event["toolName"])
	index, ok := s.toolIndex[callID]
	if !ok || index < 0 || index >= len(s.timeline) {
		index = s.appendStreamRowLocked(sdk.TimelineItem{Type: "tool_call", CallID: callID, Name: name, Error: nil})
		if callID != "" {
			s.toolIndex[callID] = index
		}
	}
	previous := s.timeline[index].Item
	if name == "" {
		name = previous.Name
	}
	if args := event["args"]; args != nil {
		s.toolArgs[callID] = args
	}
	args := s.toolArgs[callID]
	item := sdk.TimelineItem{
		Type: "tool_call", CallID: callID, Name: name, Status: status,
		Detail: sdk.BuildToolCallDetail(name, args, result), Error: callErr,
	}
	s.timeline[index].Item = item
	var visible *sdk.TimelineItem
	if s.timeline[index].Seq != 0 {
		copy := previous
		visible = &copy
	}
	flushed := []map[string]any(nil)
	if s.frames.AddToolCall(index, item, s.turnID, visible) {
		flushed = s.flushFramesLocked()
	}
	if status == "completed" || status == "failed" || status == "canceled" {
		delete(s.toolArgs, callID)
	}
	return flushed
}

func (s *OMPManagedSession) mapCompleteAssistantMessageLocked(message map[string]any) []map[string]any {
	blocks, _ := message["content"].([]any)
	var emitted []map[string]any
	for _, raw := range blocks {
		block, _ := raw.(map[string]any)
		typ := stringValue(block["type"])
		var item sdk.TimelineItem
		switch typ {
		case "text":
			if s.activeTextIdx >= 0 {
				continue
			}
			text := stringValue(block["text"])
			if text == "" {
				continue
			}
			item = sdk.TimelineItem{Type: "assistant_message", Text: text, MessageID: stringValue(message["responseId"])}
		case "thinking":
			if s.activeThinkIdx >= 0 {
				continue
			}
			text := stringValue(block["thinking"])
			if text == "" {
				continue
			}
			item = sdk.TimelineItem{Type: "reasoning", Text: text}
		case "toolCall":
			id := stringValue(block["id"])
			if _, streamed := s.toolIndex[id]; streamed {
				continue
			}
			name := stringValue(block["name"])
			item = sdk.TimelineItem{Type: "tool_call", CallID: stringValue(block["id"]), Name: name, Status: "completed", Detail: sdk.BuildToolCallDetail(name, block["arguments"], nil)}
		default:
			continue
		}
		entry := s.appendLocked(item)
		emitted = append(emitted, ompTimelineEvent(entry))
	}
	return emitted
}

func (s *OMPManagedSession) copySubscribersLocked() []func(map[string]any) {
	callbacks := make([]func(map[string]any), 0, len(s.subs))
	for _, fn := range s.subs {
		callbacks = append(callbacks, fn)
	}
	return callbacks
}

func (s *OMPManagedSession) flushFramesLocked() []map[string]any {
	frames := s.frames.Take()
	if len(frames) == 0 {
		return nil
	}
	events := make([]map[string]any, 0, len(frames))
	for _, frame := range frames {
		if frame.Row < 0 || frame.Row >= len(s.timeline) {
			continue
		}
		s.seq++
		entry := &s.timeline[frame.Row]
		if entry.Seq == 0 {
			entry.Seq = s.seq
		}
		entry.SeqEnd = s.seq
		events = append(events, map[string]any{"type": "byspace_stream_timeline", "seq": s.seq, "turnId": frame.TurnID, "item": frame.Item})
	}
	return events
}

func (s *OMPManagedSession) flushFramesOnTimer() {
	done := s.idleActivity.begin()
	defer done()
	s.mu.Lock()
	events := s.flushFramesLocked()
	callbacks := s.copySubscribersLocked()
	s.mu.Unlock()
	for _, event := range events {
		for _, fn := range callbacks {
			fn(event)
		}
	}
}
func ompTimelineEvent(entry sdk.TimelineEntry) map[string]any {
	return map[string]any{"type": "byspace_stream_timeline", "seq": entry.SeqEnd, "turnId": entry.TurnID, "item": entry.Item}
}

func (s *OMPManagedSession) appendLocked(item sdk.TimelineItem) sdk.TimelineEntry {
	s.seq++
	entry := sdk.TimelineEntry{Seq: s.seq, SeqEnd: s.seq, TurnID: s.turnID, Item: item, Timestamp: time.Now().UTC().Format(time.RFC3339Nano)}
	s.timeline = append(s.timeline, entry)
	return entry
}
func (s *OMPManagedSession) appendStreamRowLocked(item sdk.TimelineItem) int {
	index := len(s.timeline)
	s.timeline = append(s.timeline, sdk.TimelineEntry{
		TurnID: s.turnID, Timestamp: time.Now().UTC().Format(time.RFC3339Nano), Item: item,
	})
	return index
}

func closedSignal() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}

func (s *OMPManagedSession) finishLocked() {
	select {
	case <-s.finish:
	default:
		close(s.finish)
	}
}
func stringValue(value any) string { text, _ := value.(string); return text }
func ompMessageText(content any) string {
	if text, ok := content.(string); ok {
		return text
	}
	blocks, _ := content.([]any)
	out := ""
	for _, raw := range blocks {
		block, _ := raw.(map[string]any)
		if block["type"] == "text" {
			out += stringValue(block["text"])
		}
	}
	return out
}
func decodeOMPResult(raw json.RawMessage) map[string]any {
	var result map[string]any
	_ = json.Unmarshal(raw, &result)
	return result
}

var _ ManagedSession = (*OMPManagedSession)(nil)
