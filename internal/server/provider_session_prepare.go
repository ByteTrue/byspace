package server

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

func isEphemeralChiefSession(rec store.AgentRecord) bool {
	return rec.Labels[agentlabels.ChiefEphemeralSessionLabel] == "true"
}

func (s *Server) prepareAgentSession(rec store.AgentRecord) (providers.ManagedSession, store.AgentRecord, error) {
	if h := rec.ProviderHistory; h != nil && h.ContextPending && h.ContextAttemptID != "" {
		return nil, rec, errHandoffUncertain
	}
	var model, modeID, thinking, sessionPath string
	if rec.Config != nil {
		if rec.Config.Model != nil {
			model = *rec.Config.Model
		}
		if rec.Config.ModeID != nil {
			modeID = *rec.Config.ModeID
		}
		if rec.Config.ThinkingOptionID != nil {
			thinking = *rec.Config.ThinkingOptionID
		}
	}
	sessionPath = nativeSessionHandle(rec)

	providerConfig := s.providerConfigFor(rec.Provider)
	spec, _, err := providers.ProviderSpecForLaunch(rec.Provider, providerConfig)
	if err != nil {
		return nil, rec, err
	}
	execution := toolExecution(rec)
	if execution != "" {
		if err := checkToolPolicyProvider(spec.Protocol); err != nil {
			return nil, rec, err
		}
		if (execution != executionNone && execution != executionReadOnly) ||
			agentlabels.IsChiefSession(rec.Labels) || len(rec.Config.MCPServers) > 0 || len(rec.Config.Env) > 0 {
			return nil, rec, errors.New("unsupported persisted Agent tool policy")
		}
	}
	// Saved generic ACP controls are observations, not explicit resume overrides.
	// Native load owns them; live control requests run after the restore. Keep
	// Antigravity's saved-selection migration behavior established by #254.
	if sessionPath != "" && spec.Protocol == "acp" && !spec.RestoreACPSelection() {
		model, modeID, thinking = "", "", ""
	}
	providerOptions, optionsErr := providers.EffectiveProviderOptions(rec.Provider, providerConfig, providerOptionsOf(rec))
	if optionsErr != nil {
		return nil, rec, optionsErr
	}
	modelProvider, modelID, modelErr := spec.ResolveModelIdentity(model, providerOptions)
	if modelErr != nil {
		return nil, rec, modelErr
	}

	// providerOptions is structured provider configuration (codex's sandbox_mode, approval_policy,
	// sandbox_workspace_write), passed through to the adapter — not environment variables. Turning
	// each string value into `key=value` in the child environment gave the provider nothing it
	// understood and polluted every process it started. What does belong in the environment is how
	// the agent finds this daemon; see agentEnv.
	providerEnv, err := s.agentEnvForLaunch(rec, providerConfig)
	if err != nil {
		return nil, rec, fmt.Errorf("issue agent credential: %w", err)
	}
	if s.startProviderSession == nil {
		return nil, rec, errors.New("server was built without a provider launch seam")
	}
	noSession := isEphemeralChiefSession(rec)
	disableTools := execution == executionNone || rec.Labels[agentlabels.ChiefNoToolsLabel] == "true"
	s.setAgentMCPLaunching(rec.ID, true)
	defer s.setAgentMCPLaunching(rec.ID, false)
	launchMCPServers, err := s.agentLaunchMCPServers(rec, execution != "" || disableTools || noSession)
	if err != nil {
		return nil, rec, err
	}
	launchCapabilityKey, err := s.capabilityAdapterKey(rec, providerConfig, providerEnv)
	if err != nil {
		return nil, rec, err
	}
	// A cloned target must never carry the source provider's observation into its load.
	rec.CapabilitySnapshot = nil
	var handoff, systemPrompt string
	systemPrompt = s.systemPromptFor(rec)
	if rec.ProviderHistory != nil && rec.ProviderHistory.ContextPending {
		handoff = rec.ProviderHistory.Context
	}
	launch := providers.LaunchConfig{
		Provider:         rec.Provider,
		ProviderConfig:   providerConfig,
		PiCommand:        s.piCommand,
		Cwd:              rec.Cwd,
		Model:            modelID,
		ModelProvider:    modelProvider,
		ModeID:           modeID,
		ThinkingOptionID: thinking,
		SessionHandle:    sessionPath,
		Env:              providerEnv,
		ProviderOptions:  providerOptionsOf(rec),
		FeatureValues:    featureValuesOf(rec),
		SystemPrompt:     systemPrompt,
		HandoffContext:   handoff,
		MCPServers:       launchMCPServers,
		HomeDir:          s.homeDir,
		NoSession:        noSession,
		DisableTools:     disableTools,
		ProtectedPaths:   s.chiefProtectedPaths(rec),
		ToolPolicy:       chiefDreamToolPolicy(rec, spec.Protocol),
	}
	if execution != "" {
		launch.RequireToolGuard = true
		if execution == executionReadOnly && !disableTools {
			launch.ToolPolicy = &pi.ToolPolicy{Tools: []string{"read"}, Root: rec.Cwd}
		}
	}
	sess, err := s.startCheckedProviderSession(launch, s.startProviderSession)
	if err != nil {
		return nil, rec, err
	}

	if sessionPath != "" && spec.Protocol == "pi-rpc" {
		if restored, loadErr := pi.LoadTimelineFromJSONL(sessionPath); loadErr == nil && len(restored) > 0 {
			sess.SeedTimeline(restored)
		}
	}
	if sessionPath != "" && (spec.Protocol == "codex-rpc" || spec.Protocol == "opencode-http" || spec.Protocol == "omp-rpc") {
		loader, ok := sess.(interface {
			LoadNativeHistory(context.Context) error
		})
		if ok {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			loadErr := loader.LoadNativeHistory(ctx)
			cancel()
			if loadErr != nil {
				_ = sess.Close()
				return nil, rec, fmt.Errorf("load %s native history: %w", rec.Provider, loadErr)
			}
		}
	}

	state, stateErr := acpSelectionState(context.Background(), sess)
	if stateErr != nil {
		_ = sess.Close()
		return nil, rec, stateErr
	}
	applyACPSelection(&rec, state)
	if rec.Persistence != nil && hasNativePersistenceIdentity(sess) && !nativePersistenceMatches(sess, rec) {
		_ = sess.Close()
		return nil, rec, errors.New("restored native session does not match persisted identity")
	}
	applyEffectiveFeatures(&rec, sess)

	if rec.ProviderHistory != nil {
		restored := restoreProviderSwitchTimeline(rec.ProviderHistory, sess.Timeline())
		sess.SeedTimeline(restored)
		rec.ProviderHistory.Snapshot = restored
	}
	// A resumed runtime replaces the prior observation only after its native identity is verified.
	observedCapabilities := s.capabilitySnapshot(rec, providerConfig, sess, launchCapabilityKey)
	rec.CapabilitySnapshot = &observedCapabilities
	return sess, rec, nil
}

// Every restore must still own the durable launch inputs after native loading,
// including when the provider has no preferences to canonicalize. UpdateAgent
// returns the current record even when the callback requests no write.
func (s *Server) commitPreparedRestore(before, prepared store.AgentRecord) (store.AgentRecord, error) {
	preferencesChanged := !reflect.DeepEqual(featureValuesOf(before), featureValuesOf(prepared)) ||
		!reflect.DeepEqual(providerOptionsOf(before), providerOptionsOf(prepared))
	var matched bool
	saved, updated, err := s.store.UpdateAgent(before.ID, func(current *store.AgentRecord) bool {
		if !sameSessionOwner(current, before) || !reflect.DeepEqual(current.Config, before.Config) {
			return false
		}
		matched = true
		if !preferencesChanged {
			return false
		}
		if current.Config == nil {
			current.Config = &store.AgentConfig{}
		}
		current.Config.FeatureValues = featureValuesOf(prepared)
		current.Config.ProviderOptions = providerOptionsOf(prepared)
		return true
	})
	if err != nil {
		return prepared, err
	}
	if saved == nil {
		return prepared, errors.New("agent no longer exists")
	}
	if !matched || (preferencesChanged && !updated) {
		return prepared, errors.New("agent changed during session preparation")
	}

	// The configuration was compared above. Keep negotiated ACP controls on
	// the runtime, but never roll back an independent rename or later activity.
	live := saved.Clone()
	live.Config = prepared.Config
	live.CapabilitySnapshot = prepared.CapabilitySnapshot
	if !reflect.DeepEqual(before.RuntimeInfo, prepared.RuntimeInfo) {
		if live.RuntimeInfo != nil && prepared.RuntimeInfo != nil {
			prepared.RuntimeInfo.Extra = live.RuntimeInfo.Extra
		}
		live.RuntimeInfo = prepared.RuntimeInfo
	}
	if !live.ManualTitleSet && !live.AutoTitleApplied && reflect.DeepEqual(live.Title, before.Title) {
		live.Title = prepared.Title
	}
	live.LastActivityAt = laterRFC3339(live.LastActivityAt, prepared.LastActivityAt)
	if live.ProviderHistory != nil {
		live.ProviderHistory.Snapshot = prepared.ProviderHistory.Snapshot
	}
	return live, nil
}
