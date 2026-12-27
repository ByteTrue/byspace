package server

import (
	"context"
	"sort"
	"strings"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

type chiefNativeSession struct {
	sdk.ImportableSession
	Record *store.AgentRecord
}

func (b *chiefBridge) rpcSessionKey(requested string) string {
	if key := strings.TrimSpace(requested); key != "" {
		return key
	}
	if key := strings.TrimSpace(b.loadConfig().Telegram.DefaultSessionKey); key != "" {
		return key
	}
	for _, rec := range b.listAllChiefAgents() {
		if key := strings.TrimSpace(rec.Labels[agentlabels.ChiefSessionKeyLabel]); key != "" {
			return key
		}
	}
	return agentlabels.ChiefMainSessionLabel
}

func chiefNativeMatchesRecord(rec store.AgentRecord, native sdk.ImportableSession) bool {
	if rec.Persistence == nil || rec.Provider != native.Provider {
		return false
	}
	nativeHandles := []string{strings.TrimSpace(native.ProviderHandleID), strings.TrimSpace(native.SessionID)}
	for _, candidate := range []string{rec.Persistence.SessionID, stringifyHandle(rec.Persistence.NativeHandle)} {
		candidate = strings.TrimSpace(candidate)
		for _, handle := range nativeHandles {
			if candidate != "" && handle != "" && (candidate == handle || strings.TrimSuffix(candidate, ".jsonl") == strings.TrimSuffix(handle, ".jsonl")) {
				return true
			}
		}
	}
	return false
}

func (b *chiefBridge) listNativeSessions(ctx context.Context, provider string) ([]sdk.ImportableSession, error) {
	workspace, err := b.homeWorkspace()
	if err != nil {
		return nil, err
	}
	if b.host.providerIsPiBacked(provider) {
		options, optionsErr := b.host.piHistoryOptions(provider, workspace.Cwd, 500)
		if optionsErr != nil {
			return nil, optionsErr
		}
		listed, err := pi.ListImportableSessions(options)
		if err != nil {
			return nil, err
		}
		label := "Pi"
		if spec, specErr := b.host.resolveProvider(provider); specErr == nil && spec.Label != "" {
			label = spec.Label
		}
		result := make([]sdk.ImportableSession, 0, len(listed))
		for _, session := range listed {
			title := ""
			if session.Title != nil {
				title = *session.Title
			}
			result = append(result, sdk.ImportableSession{
				SessionID: session.SessionID, MessageCount: session.MessageCount,
				Provider: provider, ProviderLabel: label, ProviderHandleID: session.ProviderHandleID,
				Cwd: session.Cwd, Title: title, FirstPromptPreview: session.FirstPromptPreview,
				LastPromptPreview: session.LastPromptPreview, LastActivityAt: session.LastActivityAt,
			})
		}
		return result, nil
	}
	return b.host.listNativeProviderSessions(ctx, provider, workspace.Cwd, 500)
}

func (b *chiefBridge) listChiefNativeSessions(ctx context.Context, sessionKey string) ([]chiefNativeSession, error) {
	provider := b.loadConfig().Provider
	native, err := b.listNativeSessions(ctx, provider)
	if err != nil {
		return nil, err
	}
	records := b.listAllChiefAgents()
	result := make([]chiefNativeSession, 0, len(native)+len(records))
	matched := make(map[string]bool)
	for _, session := range native {
		item := chiefNativeSession{ImportableSession: session}
		for i := range records {
			if chiefNativeMatchesRecord(records[i], session) {
				rec := records[i]
				item.Record = &rec
				matched[rec.ID] = true
				break
			}
		}
		result = append(result, item)
	}
	// A newly created Chief session can exist before its provider has flushed a native history
	// file. Keep it visible rather than silently dropping it from the CLI.
	for i := range records {
		rec := records[i]
		if matched[rec.ID] || rec.Provider != provider {
			continue
		}
		title := chiefTelegramSessionTitle(rec)
		result = append(result, chiefNativeSession{Record: &rec, ImportableSession: sdk.ImportableSession{
			SessionID: rec.ID, Provider: rec.Provider, ProviderHandleID: rec.ID,
			Cwd: rec.Cwd, Title: title, LastActivityAt: rec.UpdatedAt,
		}})
	}
	sort.SliceStable(result, func(i, j int) bool {
		return chiefNativeModified(result[i]) > chiefNativeModified(result[j])
	})
	return result, nil
}

func chiefNativeModified(session chiefNativeSession) string {
	if session.Record != nil && session.Record.UpdatedAt != "" {
		return session.Record.UpdatedAt
	}
	return session.LastActivityAt
}

func chiefNativeID(session chiefNativeSession) string {
	if id := strings.TrimSpace(session.SessionID); id != "" {
		return id
	}
	if id := strings.TrimSpace(session.ProviderHandleID); id != "" {
		return id
	}
	if session.Record != nil {
		return session.Record.ID
	}
	return ""
}

func chiefNativeTags(session chiefNativeSession, sessionKey string) (active, main, archived bool) {
	if session.Record == nil {
		return false, false, false
	}
	rec := *session.Record
	main = agentlabels.IsChiefMainSession(rec.Labels)
	active = rec.Labels[agentlabels.ChiefSessionKeyLabel] == sessionKey
	archived = rec.ArchivedAt != nil
	return active, main, archived
}

func (b *chiefBridge) ensureChiefNativeRecord(session chiefNativeSession, sessionKey string) (*store.AgentRecord, error) {
	if session.Record != nil {
		return session.Record, nil
	}
	if err := b.host.validateChiefConfig(b.host.daemonConfig()); err != nil {
		return nil, err
	}
	workspace, err := b.homeWorkspace()
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(session.Title)
	if title == "" {
		title = "Chief session"
	}
	rec := b.buildChiefAgentRecord(workspace, title, map[string]string{})
	rec.Provider = session.Provider
	rec.UpdatedAt = chiefNativeModified(session)
	handle := strings.TrimSpace(session.ProviderHandleID)
	if handle == "" {
		handle = strings.TrimSpace(session.SessionID)
	}
	rec.Persistence = &store.AgentPersistenceHandle{Provider: session.Provider, SessionID: handle, NativeHandle: handle}
	rec.Labels[agentlabels.ChiefSessionKeyLabel] = sessionKey
	if err := b.host.upsertAgent(rec); err != nil {
		return nil, err
	}
	b.host.broadcastAgentUpdate(rec)
	return &rec, nil
}
