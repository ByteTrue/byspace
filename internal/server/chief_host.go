package server

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

var errStoreUnavailable = errors.New("store unavailable")

// chiefInactiveInboxEvents filters inbox rows whose worker association or permission is no longer
// active. It is passed through the host so the inbox store never leaks into the bridge.
type chiefInactiveInboxEvents func([]inboxEvent) (map[string]bool, error)

// chiefHost is the narrow daemon surface the Chief bridge depends on. The bridge owns Chief
// schedules, sessions, Telegram and checkpoints; the host owns configuration persistence, the
// home workspace, agent records, runtime lifecycle, prompt dispatch, background tasks and client
// broadcasts. Keeping these operations behind this interface keeps Chief independent of Server's
// fields, locks, runtime maps and Store.
type chiefHost interface {
	ready() bool
	homeDir() string
	daemonConfig() map[string]any
	validateChiefConfig(daemonConfig map[string]any) *ProviderValidationFailure
	validateChiefProvider(provider string) (string, *ProviderValidationFailure)
	saveTelegramPairing(allowFrom string, chatID int64, sessionKey string) error
	saveChiefPreference(key, value string) (func() error, error)

	resolveProvider(provider string) (providers.ProviderSpec, error)
	providerIsPiBacked(provider string) bool
	recordIsPiBacked(rec store.AgentRecord) bool
	piHistoryOptions(provider, cwd string, limit int) (pi.HistoryOptions, error)
	listNativeProviderSessions(ctx context.Context, provider, cwd string, limit int) ([]sdk.ImportableSession, error)
	providerCatalogModels(cwd, provider string) []sdk.CatalogModel
	resolveAgentModel(rec store.AgentRecord, model string) (string, string, error)
	listCommands(ctx context.Context, agentID string) ([]sdk.SlashCommand, any)

	findHomeWorkspace() (*store.WorkspaceRecord, error)
	ensureHomeWorkspaceAt(desiredCwd string) (*store.WorkspaceRecord, error)
	listAgents() ([]store.AgentRecord, error)
	getAgent(agentID string) (*store.AgentRecord, error)
	upsertAgent(rec store.AgentRecord) error
	updateAgent(agentID string, mutate func(*store.AgentRecord) bool) (*store.AgentRecord, bool, error)
	broadcastAgentUpdate(rec store.AgentRecord)
	broadcastChiefStatus(status map[string]any)

	ensureAgentLoaded(agentID string) (*managedAgent, error)
	startOrGetAgent(rec store.AgentRecord) (*managedAgent, error)
	discardCreatedAgent(mp *managedAgent, agentID string)
	interruptAgentTurn(ctx context.Context, mp *managedAgent) error
	loadedAgent(agentID string) *managedAgent
	loadedWorkspaceSessions(workspaceID string) []*managedAgent
	readRuntime(agentID string) (*managedAgent, *store.AgentRecord, error)
	historyOnDisk(rec store.AgentRecord) ([]pi.TimelineEntry, bool)
	beginLifecycleMutation(agentID string) func()
	resetChiefArchivePosition(rec store.AgentRecord) error
	switchAgentHarness(rec *store.AgentRecord, provider string) error
	unarchiveAgent(ctx context.Context, agentID string) (*store.AgentRecord, error)
	archiveAgentByID(ctx context.Context, agentID, requestID string) error
	reloadChiefSession(ctx context.Context, rec store.AgentRecord) error
	collectIdleRuntime(agentID string) bool
	startChiefEventTask(fn func())
	launchBackground(fn func()) bool
	backgroundContext() context.Context
	mutateLoadedAgentRecord(agentID string, loaded *managedAgent, fallback store.AgentRecord, mutate func(*store.AgentRecord)) store.AgentRecord
	replaceLoadedAgentRecord(rec store.AgentRecord)

	holdPromptAdmission(mp *managedAgent) bool
	releasePromptAdmission(mp *managedAgent)
	stampAgentPrompt(mp *managedAgent) (store.AgentRecord, error)
	promptSession(ctx context.Context, mp *managedAgent, prompt string, images []sdk.ImageContent, messageID string) error
	appendSubmittedPromptRow(rec store.AgentRecord, session providers.ManagedSession, optimisticMessageID, text string)
	yieldChiefReview(ctx context.Context, mp *managedAgent) error
	reviewActive(mp *managedAgent) bool
	beginChiefReview(mp *managedAgent, recID string, change *turnTransition, review *chiefReview) bool
	endChiefReview(mp *managedAgent, change *turnTransition, review *chiefReview)
	clearTurnTransition(mp *managedAgent, change *turnTransition)
	permissionTurnID(mp *managedAgent) string
	inboxRuntimeID(mp *managedAgent, turnID string) string
	syncPiPersistenceChecked(mp *managedAgent) error

	recoverChiefInbox() error
	listChiefInbox(inactive chiefInactiveInboxEvents) ([]inboxEvent, error)
	receiveChiefInbox(item inboxEvent, runtimeID string) (bool, error)
	claimChiefInbox(chiefID, batch string, inactive chiefInactiveInboxEvents) ([]inboxEvent, error)
	recordChiefInboxResult(batch, text string, notify bool, inactive chiefInactiveInboxEvents) (bool, error)
	finishChiefInbox(batch string, success bool) error
	ackChiefInbox(batch string, inactive chiefInactiveInboxEvents) error
}

func newChiefBridge(srv *Server) *chiefBridge {
	var host chiefHost
	if srv != nil {
		host = &serverChiefHost{srv: srv}
	}
	return newChiefBridgeWithHost(host)
}

func newChiefBridgeWithHost(host chiefHost) *chiefBridge {
	return &chiefBridge{
		host:              host,
		streams:           make(map[string]*chiefTelegramStream),
		now:               time.Now,
		lastActivity:      make(map[string]time.Time),
		contextDirty:      make(map[string]bool),
		archiveRetryAt:    make(map[string]time.Time),
		archiveRetryDelay: make(map[string]time.Duration),
		idleSweepInterval: time.Minute,
	}
}

// serverChiefHost is the production adapter over the daemon Server. All Server-specific state
// access for Chief lives here (or in the Server glue beside it).
type serverChiefHost struct {
	srv *Server
}

var _ chiefHost = (*serverChiefHost)(nil)

func (h *serverChiefHost) ready() bool {
	return h != nil && h.srv != nil && h.srv.store != nil
}

func (h *serverChiefHost) homeDir() string {
	if h == nil || h.srv == nil {
		return ""
	}
	return h.srv.homeDir
}

func (h *serverChiefHost) daemonConfig() map[string]any {
	if h == nil || h.srv == nil || h.srv.store == nil {
		return nil
	}
	return h.srv.store.LoadDaemonConfig()
}

func (h *serverChiefHost) validateChiefConfig(daemonConfig map[string]any) *ProviderValidationFailure {
	if h == nil || h.srv == nil {
		return nil
	}
	return h.srv.validateEffectiveChiefConfig(daemonConfig)
}

func (h *serverChiefHost) validateChiefProvider(provider string) (string, *ProviderValidationFailure) {
	if h == nil || h.srv == nil {
		return "", &ProviderValidationFailure{Code: chiefProviderUnavailable, Provider: provider, Reason: errStoreUnavailable.Error()}
	}
	return h.srv.validateChiefProvider(provider)
}

func (h *serverChiefHost) saveTelegramPairing(allowFrom string, chatID int64, sessionKey string) error {
	if !h.ready() {
		return errStoreUnavailable
	}
	return h.srv.store.SaveDaemonConfig(map[string]any{
		"chief": map[string]any{
			"telegram": map[string]any{
				"allowFrom":         allowFrom,
				"defaultChatId":     chatID,
				"defaultSessionKey": sessionKey,
			},
		},
	})
}

func (h *serverChiefHost) saveChiefPreference(key, value string) (func() error, error) {
	if !h.ready() {
		return nil, errStoreUnavailable
	}
	return h.srv.store.SaveChiefPreference(key, value)
}

func (h *serverChiefHost) resolveProvider(provider string) (providers.ProviderSpec, error) {
	if h == nil || h.srv == nil {
		return providers.ProviderSpec{}, errStoreUnavailable
	}
	spec, _, err := h.srv.resolveConfiguredProvider(provider)
	return spec, err
}

func (h *serverChiefHost) providerIsPiBacked(provider string) bool {
	if h == nil || h.srv == nil {
		return false
	}
	return h.srv.providerIsPiBacked(provider)
}

func (h *serverChiefHost) recordIsPiBacked(rec store.AgentRecord) bool {
	if h == nil || h.srv == nil {
		return false
	}
	return h.srv.recordIsPiBacked(rec)
}

func (h *serverChiefHost) piHistoryOptions(provider, cwd string, limit int) (pi.HistoryOptions, error) {
	if h == nil || h.srv == nil {
		return pi.HistoryOptions{}, errStoreUnavailable
	}
	return h.srv.piHistoryOptions(provider, cwd, limit)
}

func (h *serverChiefHost) listNativeProviderSessions(ctx context.Context, provider, cwd string, limit int) ([]sdk.ImportableSession, error) {
	if h == nil || h.srv == nil {
		return nil, errStoreUnavailable
	}
	return h.srv.listNativeProviderSessions(ctx, provider, cwd, limit)
}

func (h *serverChiefHost) providerCatalogModels(cwd, provider string) []sdk.CatalogModel {
	if h == nil || h.srv == nil {
		return nil
	}
	catalog := h.srv.providerCatalogOrBuild(cwd)
	for _, entry := range catalog.entries {
		providerID, _ := entry["provider"].(string)
		if providerID != provider {
			continue
		}
		models, _ := entry["models"].([]sdk.CatalogModel)
		return models
	}
	return nil
}

func (h *serverChiefHost) resolveAgentModel(rec store.AgentRecord, model string) (string, string, error) {
	if h == nil || h.srv == nil {
		return "", "", errStoreUnavailable
	}
	return h.srv.resolveAgentModel(rec, model)
}

func (h *serverChiefHost) listCommands(ctx context.Context, agentID string) ([]sdk.SlashCommand, any) {
	if h == nil || h.srv == nil {
		return nil, errStoreUnavailable.Error()
	}
	return h.srv.listCommands(ctx, agentID, nil)
}

func (h *serverChiefHost) findHomeWorkspace() (*store.WorkspaceRecord, error) {
	if !h.ready() {
		return nil, errStoreUnavailable
	}
	workspaces, err := h.srv.store.ListWorkspaces()
	if err != nil {
		return nil, err
	}
	for i := range workspaces {
		if slices.Contains(workspaces[i].Labels, store.HomeWorkspaceLabel) {
			return &workspaces[i], nil
		}
	}
	return nil, nil
}

func (h *serverChiefHost) ensureHomeWorkspaceAt(desiredCwd string) (*store.WorkspaceRecord, error) {
	if !h.ready() {
		return nil, errStoreUnavailable
	}
	ws, err := h.findHomeWorkspace()
	if err != nil {
		return nil, err
	}
	if ws != nil && filepath.Clean(ws.Cwd) == filepath.Clean(desiredCwd) {
		return ws, nil
	}
	if err := h.srv.store.EnsureHomeWorkspaceAt(h.srv.serverID, desiredCwd); err != nil {
		return nil, err
	}
	return h.findHomeWorkspace()
}

func (h *serverChiefHost) listAgents() ([]store.AgentRecord, error) {
	if !h.ready() {
		return nil, errStoreUnavailable
	}
	return h.srv.store.ListAgents()
}

func (h *serverChiefHost) getAgent(agentID string) (*store.AgentRecord, error) {
	if !h.ready() {
		return nil, errStoreUnavailable
	}
	return h.srv.store.GetAgent(agentID)
}

func (h *serverChiefHost) upsertAgent(rec store.AgentRecord) error {
	if !h.ready() {
		return errStoreUnavailable
	}
	return h.srv.store.UpsertAgent(rec)
}

func (h *serverChiefHost) updateAgent(agentID string, mutate func(*store.AgentRecord) bool) (*store.AgentRecord, bool, error) {
	if !h.ready() {
		return nil, false, errStoreUnavailable
	}
	return h.srv.store.UpdateAgent(agentID, mutate)
}

func (h *serverChiefHost) broadcastAgentUpdate(rec store.AgentRecord) {
	if h == nil || h.srv == nil {
		return
	}
	h.srv.broadcastAgentUpdate(rec)
}

func (h *serverChiefHost) broadcastChiefStatus(status map[string]any) {
	if h == nil || h.srv == nil {
		return
	}
	h.srv.broadcastSessionMsg("chief.status.update", map[string]any{"status": status})
}

func (h *serverChiefHost) ensureAgentLoaded(agentID string) (*managedAgent, error) {
	if h == nil || h.srv == nil {
		return nil, errStoreUnavailable
	}
	return h.srv.ensureAgentLoaded(agentID)
}

func (h *serverChiefHost) startOrGetAgent(rec store.AgentRecord) (*managedAgent, error) {
	if h == nil || h.srv == nil {
		return nil, errStoreUnavailable
	}
	return h.srv.startOrGetAgent(rec)
}

func (h *serverChiefHost) discardCreatedAgent(mp *managedAgent, agentID string) {
	if h == nil || h.srv == nil {
		return
	}
	h.srv.discardCreatedAgent(mp, agentID)
}

func (h *serverChiefHost) interruptAgentTurn(ctx context.Context, mp *managedAgent) error {
	if mp == nil {
		return nil
	}
	return mp.interruptTurn(ctx)
}

func (h *serverChiefHost) loadedAgent(agentID string) *managedAgent {
	if h == nil || h.srv == nil {
		return nil
	}
	h.srv.mu.Lock()
	defer h.srv.mu.Unlock()
	return h.srv.agents[agentID]
}

func (h *serverChiefHost) loadedWorkspaceSessions(workspaceID string) []*managedAgent {
	if h == nil || h.srv == nil {
		return nil
	}
	h.srv.mu.Lock()
	defer h.srv.mu.Unlock()
	sessions := make([]*managedAgent, 0, len(h.srv.agents))
	for _, mp := range h.srv.agents {
		if mp != nil && mp.session != nil && mp.recordSnapshot().WorkspaceID == workspaceID {
			sessions = append(sessions, mp)
		}
	}
	return sessions
}

func (h *serverChiefHost) readRuntime(agentID string) (*managedAgent, *store.AgentRecord, error) {
	if h == nil || h.srv == nil {
		return nil, nil, errStoreUnavailable
	}
	return h.srv.readRuntime(agentID)
}

func (h *serverChiefHost) historyOnDisk(rec store.AgentRecord) ([]pi.TimelineEntry, bool) {
	if h == nil || h.srv == nil {
		return nil, false
	}
	return h.srv.historyOnDisk(rec)
}

func (h *serverChiefHost) beginLifecycleMutation(agentID string) func() {
	if h == nil || h.srv == nil {
		return func() {}
	}
	return h.srv.beginLifecycleMutation(agentID)
}

func (h *serverChiefHost) resetChiefArchivePosition(rec store.AgentRecord) error {
	if h == nil || h.srv == nil {
		return nil
	}
	return h.srv.resetChiefArchivePosition(rec)
}

func (h *serverChiefHost) switchAgentHarness(rec *store.AgentRecord, provider string) error {
	if h == nil || h.srv == nil {
		return errStoreUnavailable
	}
	return h.srv.switchAgentHarness(rec, provider)
}

func (h *serverChiefHost) unarchiveAgent(ctx context.Context, agentID string) (*store.AgentRecord, error) {
	if h == nil || h.srv == nil {
		return nil, errStoreUnavailable
	}
	return h.srv.unarchiveAgent(ctx, agentID)
}

func (h *serverChiefHost) archiveAgentByID(ctx context.Context, agentID, requestID string) error {
	if h == nil || h.srv == nil {
		return errStoreUnavailable
	}
	return h.srv.archiveAgentByID(ctx, agentID, requestID)
}

func (h *serverChiefHost) reloadChiefSession(ctx context.Context, rec store.AgentRecord) error {
	if h == nil || h.srv == nil {
		return errStoreUnavailable
	}
	s := h.srv
	s.mu.Lock()
	mp := s.agents[rec.ID]
	if mp != nil && mp.session != nil {
		// The persisted record is authoritative after a Chief workspace move or config patch.
		// Restarting from managedAgent's stale copy would reopen the old cwd and provider options.
		mp.replaceRecord(rec)
	}
	s.mu.Unlock()
	if mp == nil || mp.session == nil {
		return nil
	}
	_, err := s.restartAgentSession(ctx, mp)
	return err
}

func (h *serverChiefHost) collectIdleRuntime(agentID string) bool {
	if h == nil || h.srv == nil {
		return false
	}
	cleanup := h.srv.idleCleanupRunner()
	if cleanup == nil {
		return false
	}
	return cleanup.Collect(agentID)
}

func (h *serverChiefHost) startChiefEventTask(fn func()) {
	if h == nil || h.srv == nil {
		return
	}
	h.srv.startChiefEventTask(fn)
}

func (h *serverChiefHost) launchBackground(fn func()) bool {
	if h == nil || h.srv == nil {
		return false
	}
	return h.srv.startBackgroundTask(fn)
}

func (h *serverChiefHost) backgroundContext() context.Context {
	if h == nil || h.srv == nil {
		return context.Background()
	}
	return h.srv.backgroundContext()
}

func (h *serverChiefHost) mutateLoadedAgentRecord(agentID string, loaded *managedAgent, fallback store.AgentRecord, mutate func(*store.AgentRecord)) store.AgentRecord {
	if h == nil || h.srv == nil || loaded == nil {
		return fallback
	}
	h.srv.mu.Lock()
	defer h.srv.mu.Unlock()
	if h.srv.agents[agentID] == loaded {
		return loaded.mutateRecord(mutate)
	}
	return fallback
}

func (h *serverChiefHost) replaceLoadedAgentRecord(rec store.AgentRecord) {
	if h == nil || h.srv == nil {
		return
	}
	h.srv.mu.Lock()
	mp := h.srv.agents[rec.ID]
	h.srv.mu.Unlock()
	if mp != nil {
		mp.replaceRecord(rec)
	}
}

func (h *serverChiefHost) holdPromptAdmission(mp *managedAgent) bool {
	if h == nil || h.srv == nil {
		return false
	}
	return h.srv.holdPromptAdmission(mp)
}

func (h *serverChiefHost) releasePromptAdmission(mp *managedAgent) {
	if h == nil || h.srv == nil {
		return
	}
	h.srv.releasePromptAdmission(mp)
}

func (h *serverChiefHost) stampAgentPrompt(mp *managedAgent) (store.AgentRecord, error) {
	if h == nil || h.srv == nil {
		return store.AgentRecord{}, errStoreUnavailable
	}
	return h.srv.stampAgentPrompt(mp)
}

func (h *serverChiefHost) promptSession(ctx context.Context, mp *managedAgent, prompt string, images []sdk.ImageContent, messageID string) error {
	if h == nil || h.srv == nil {
		return errStoreUnavailable
	}
	return h.srv.promptSession(ctx, mp, prompt, images, messageID)
}

func (h *serverChiefHost) appendSubmittedPromptRow(rec store.AgentRecord, session providers.ManagedSession, optimisticMessageID, text string) {
	if h == nil || h.srv == nil {
		return
	}
	h.srv.appendSubmittedPromptRow(rec, session, optimisticMessageID, text)
}

func (h *serverChiefHost) yieldChiefReview(ctx context.Context, mp *managedAgent) error {
	if h == nil || h.srv == nil {
		return nil
	}
	return h.srv.yieldChiefReview(ctx, mp)
}

func (h *serverChiefHost) reviewActive(mp *managedAgent) bool {
	if h == nil || h.srv == nil || mp == nil {
		return false
	}
	h.srv.mu.Lock()
	defer h.srv.mu.Unlock()
	return mp.review != nil
}

func (h *serverChiefHost) beginChiefReview(mp *managedAgent, recID string, change *turnTransition, review *chiefReview) bool {
	if h == nil || h.srv == nil || mp == nil {
		return false
	}
	h.srv.mu.Lock()
	defer h.srv.mu.Unlock()
	available := h.srv.agents[recID] == mp && mp.admittedPrompts == 1 && mp.settlingTurns == 0 && !mp.closing.Load() && (mp.turnSeq == 0 || mp.recordSnapshot().LastStatus != "running")
	if !available || !mp.transition.CompareAndSwap(nil, change) {
		return false
	}
	mp.review = review
	return true
}

func (h *serverChiefHost) endChiefReview(mp *managedAgent, change *turnTransition, review *chiefReview) {
	if mp == nil {
		return
	}
	mp.transition.CompareAndSwap(change, nil)
	if h == nil || h.srv == nil {
		return
	}
	h.srv.mu.Lock()
	mp.review = nil
	if review != nil && review.settled != nil {
		close(review.settled)
	}
	h.srv.mu.Unlock()
}

func (h *serverChiefHost) clearTurnTransition(mp *managedAgent, change *turnTransition) {
	if mp == nil {
		return
	}
	mp.transition.CompareAndSwap(change, nil)
}

func (h *serverChiefHost) permissionTurnID(mp *managedAgent) string {
	if mp == nil {
		return ""
	}
	turn, _ := mp.turns.lookup("")
	return turn.id
}

func (h *serverChiefHost) inboxRuntimeID(mp *managedAgent, turnID string) string {
	if mp == nil || turnID == "" {
		return ""
	}
	if started, _ := mp.turns.lookup(turnID); started.state != "unknown" {
		return mp.runtimeID
	}
	return ""
}

func (h *serverChiefHost) syncPiPersistenceChecked(mp *managedAgent) error {
	if h == nil || h.srv == nil {
		return errStoreUnavailable
	}
	return h.srv.syncPiPersistenceChecked(mp)
}

func (h *serverChiefHost) recoverChiefInbox() error {
	if !h.ready() {
		return errStoreUnavailable
	}
	return h.srv.store.RecoverChiefInbox()
}

func (h *serverChiefHost) listChiefInbox(inactive chiefInactiveInboxEvents) ([]inboxEvent, error) {
	if !h.ready() {
		return nil, errStoreUnavailable
	}
	return h.srv.store.ListChiefInbox(store.InactiveInboxEvents(inactive))
}

func (h *serverChiefHost) receiveChiefInbox(item inboxEvent, runtimeID string) (bool, error) {
	if !h.ready() {
		return false, errStoreUnavailable
	}
	return h.srv.store.ReceiveChiefInbox(item, runtimeID)
}

func (h *serverChiefHost) claimChiefInbox(chiefID, batch string, inactive chiefInactiveInboxEvents) ([]inboxEvent, error) {
	if !h.ready() {
		return nil, errStoreUnavailable
	}
	return h.srv.store.ClaimChiefInbox(chiefID, batch, store.InactiveInboxEvents(inactive))
}

func (h *serverChiefHost) recordChiefInboxResult(batch, text string, notify bool, inactive chiefInactiveInboxEvents) (bool, error) {
	if !h.ready() {
		return false, errStoreUnavailable
	}
	return h.srv.store.RecordChiefInboxResult(batch, text, notify, store.InactiveInboxEvents(inactive))
}

func (h *serverChiefHost) finishChiefInbox(batch string, success bool) error {
	if !h.ready() {
		return errStoreUnavailable
	}
	return h.srv.store.FinishChiefInbox(batch, success)
}

func (h *serverChiefHost) ackChiefInbox(batch string, inactive chiefInactiveInboxEvents) error {
	if !h.ready() {
		return errStoreUnavailable
	}
	return h.srv.store.AcknowledgeChiefInbox(batch, store.InactiveInboxEvents(inactive))
}
