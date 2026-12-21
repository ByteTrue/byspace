package server

import (
	"context"
	"errors"
	"fmt"
	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
	"time"
)

func (s *Server) prepareAgentSession(rec store.AgentRecord) (providers.ManagedSession, store.AgentRecord, error) {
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
	spec := providers.ResolveProviderSpecWithConfig(rec.Provider, providerConfig)
	// Saved generic ACP controls are observations, not explicit resume overrides.
	// Native load owns them; live control requests run after the restore. Keep
	// Antigravity's saved-selection migration behavior established by #254.
	if sessionPath != "" && spec.Protocol == "acp" && rec.Provider != "agy" && rec.Provider != "antigravity" {
		model, modeID, thinking = "", "", ""
	}
	modelProvider, modelID, modelErr := spec.ResolveModelIdentity(model, providerOptionsOf(rec))
	if modelErr != nil {
		return nil, rec, modelErr
	}

	var cmdOverride string
	if rec.Provider == "pi" || rec.Provider == "" {
		cmdOverride = s.piCommand
	}
	// providerOptions is structured provider configuration (codex's sandbox_mode, approval_policy,
	// sandbox_workspace_write), passed through to the adapter — not environment variables. Turning
	// each string value into `key=value` in the child environment gave the provider nothing it
	// understood and polluted every process it started. What does belong in the environment is how
	// the agent finds this daemon; see agentEnv.
	providerEnv, err := s.agentEnvForLaunch(rec)
	if err != nil {
		return nil, rec, fmt.Errorf("issue agent credential: %w", err)
	}
	if s.startProviderSession == nil {
		return nil, rec, errors.New("server was built without a provider launch seam")
	}
	var handoff, systemPrompt string
	systemPrompt = s.systemPromptFor(rec)
	if rec.ProviderHistory != nil {
		if spec.Protocol == "acp" {
			if rec.ProviderHistory.ContextPending {
				handoff = rec.ProviderHistory.Context
			}
		} else {
			systemPrompt += "\n\n" + rec.ProviderHistory.Context
		}
	}
	sess, err := s.startProviderSession(providers.LaunchConfig{
		Provider:         rec.Provider,
		ProviderConfig:   providerConfig,
		CommandOverride:  cmdOverride,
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
		MCPServers:       mcpServersOf(rec),
		HomeDir:          s.homeDir,
		NoSession:        rec.Labels[agentlabels.ChiefEphemeralSessionLabel] == "true",
		DisableTools:     rec.Labels[agentlabels.ChiefNoToolsLabel] == "true",
		ProtectedPaths:   s.chiefProtectedPaths(rec),
		ToolPolicy:       s.chiefDreamToolPolicy(rec),
	})
	if err != nil {
		return nil, rec, err
	}
	if sessionPath == "" && s.chief != nil {
		if handoffContext := s.chief.handoffContextForRecord(rec); handoffContext != "" {
			if !providers.HandoffCapabilitiesFor(sess).SeedContext {
				_ = sess.Close()
				return nil, rec, fmt.Errorf("provider %q cannot seed the stored Chief handoff context", rec.Provider)
			}
			seedCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			seedErr := providers.SeedHandoffContext(seedCtx, sess, handoffContext)
			cancel()
			if seedErr != nil {
				_ = sess.Close()
				return nil, rec, fmt.Errorf("seed Chief handoff context: %w", seedErr)
			}
		}
	}

	if sessionPath != "" && (rec.Provider == "pi" || rec.Provider == "") {
		if restored, loadErr := pi.LoadTimelineFromJSONL(sessionPath); loadErr == nil && len(restored) > 0 {
			sess.SeedTimeline(restored)
		}
	}
	sessionProviderSpec, _ := providers.ProviderSpecForLaunch(rec.Provider, providerConfig)
	if sessionPath != "" && (sessionProviderSpec.Protocol == "codex-rpc" || sessionProviderSpec.Protocol == "opencode-http" || sessionProviderSpec.Protocol == "omp-rpc") {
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

	if rec.ProviderHistory != nil {
		sess.SeedTimeline(rec.ProviderHistory.Snapshot)
	}
	return sess, rec, nil
}
