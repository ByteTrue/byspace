package server

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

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
	if b.srv.providerIsPiBacked(provider) {
		options, optionsErr := b.srv.piHistoryOptions(provider, workspace.Cwd, 500)
		if optionsErr != nil {
			return nil, optionsErr
		}
		listed, err := pi.ListImportableSessions(options)
		if err != nil {
			return nil, err
		}
		label := "Pi"
		if spec, _, specErr := b.srv.resolveConfiguredProvider(provider); specErr == nil && spec.Label != "" {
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
	return b.srv.listNativeProviderSessions(ctx, provider, workspace.Cwd, 500)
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
	if err := b.srv.validateEffectiveChiefConfig(b.srv.store.LoadDaemonConfig()); err != nil {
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
	if err := b.srv.store.UpsertAgent(rec); err != nil {
		return nil, err
	}
	b.srv.broadcastAgentUpdate(rec)
	return &rec, nil
}

func (s *Server) handleChiefInventoryList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID  string `json:"requestId"`
		SessionKey string `json:"sessionKey"`
	}
	_ = json.Unmarshal(raw, &req)
	commands, err := s.chief.nativeCommandsForTelegram(s.chief.rpcSessionKey(req.SessionKey))
	payload := map[string]any{"requestId": req.RequestID, "commands": []any{}, "error": nil}
	if err != nil {
		payload["error"] = err.Error()
	} else {
		items := make([]map[string]any, 0, len(commands))
		for _, command := range commands {
			kind := command.Kind
			if kind == "" && command.Source == "skill" {
				kind = "skill"
			}
			if kind == "" {
				kind = "command"
			}
			items = append(items, map[string]any{
				"name": command.Name, "description": command.Description, "argumentHint": command.ArgumentHint,
				"kind": kind, "source": command.Source, "scope": command.Scope, "path": command.Path,
			})
		}
		payload["commands"] = items
	}
	_ = s.sendSessionMsg(ctx, sink, "chief.inventory.list.response", payload)
}

func (s *Server) handleChiefSessionList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID  string `json:"requestId"`
		SessionKey string `json:"sessionKey"`
		All        bool   `json:"all"`
	}
	_ = json.Unmarshal(raw, &req)
	sessionKey := s.chief.rpcSessionKey(req.SessionKey)
	sessions, err := s.chief.listChiefNativeSessions(ctx, sessionKey)
	payload := map[string]any{
		"requestId": req.RequestID, "provider": s.chief.loadConfig().Provider,
		"sessions": []any{}, "archivedCount": 0, "error": nil,
	}
	if err != nil {
		payload["error"] = err.Error()
	} else {
		visible := make([]map[string]any, 0, len(sessions))
		archivedCount := 0
		for _, session := range sessions {
			active, main, archived := chiefNativeTags(session, sessionKey)
			if archived && !active && !main {
				archivedCount++
				if !req.All {
					continue
				}
			}
			title := strings.TrimSpace(session.Title)
			if title == "" && session.FirstPromptPreview != nil {
				title = *session.FirstPromptPreview
			}
			var agentID any
			if session.Record != nil {
				agentID = session.Record.ID
			}
			visible = append(visible, map[string]any{
				"id": chiefNativeID(session), "providerHandleId": session.ProviderHandleID,
				"agentId": agentID, "title": title, "messageCount": session.MessageCount,
				"modifiedAt": chiefNativeModified(session), "active": active, "main": main, "archived": archived,
			})
		}
		payload["sessions"] = visible
		payload["archivedCount"] = archivedCount
	}
	_ = s.sendSessionMsg(ctx, sink, "chief.session.list.response", payload)
}

func (s *Server) handleChiefSessionManage(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID  string `json:"requestId"`
		SessionKey string `json:"sessionKey"`
		Action     string `json:"action"`
		Target     string `json:"target"`
	}
	_ = json.Unmarshal(raw, &req)
	sessionKey := s.chief.rpcSessionKey(req.SessionKey)
	action := strings.ToLower(strings.TrimSpace(req.Action))
	target := strings.TrimSpace(req.Target)
	response := map[string]any{
		"requestId": req.RequestID, "action": action, "sessionKey": sessionKey,
		"sessionId": nil, "count": 0, "error": nil,
	}
	var actionErr error
	switch action {
	case "main", "switch":
		var selected *chiefNativeSession
		if action == "main" {
			for _, rec := range s.chief.listAllChiefAgents() {
				if agentlabels.IsChiefMainSession(rec.Labels) {
					sessions, err := s.chief.listChiefNativeSessions(ctx, sessionKey)
					if err != nil {
						actionErr = err
						break
					}
					for i := range sessions {
						if sessions[i].Record != nil && sessions[i].Record.ID == rec.ID {
							selected = &sessions[i]
							break
						}
					}
					break
				}
			}
			if selected == nil && actionErr == nil {
				actionErr = fmt.Errorf("no main session recorded yet")
			}
		} else {
			if target == "" {
				actionErr = fmt.Errorf("session switch requires a target")
				break
			}
			sessions, err := s.chief.listChiefNativeSessions(ctx, sessionKey)
			if err != nil {
				actionErr = err
				break
			}
			for i := range sessions {
				session := &sessions[i]
				agentID := ""
				if session.Record != nil {
					agentID = session.Record.ID
				}
				id := chiefNativeID(*session)
				if target == id || target == session.ProviderHandleID || target == agentID || strings.HasPrefix(id, target) || strings.HasPrefix(agentID, target) {
					selected = session
					break
				}
			}
			if selected == nil {
				actionErr = fmt.Errorf("session not found: %s", target)
			}
		}
		if actionErr == nil && selected != nil {
			rec, err := s.chief.ensureChiefNativeRecord(*selected, sessionKey)
			if err == nil && rec.ArchivedAt != nil {
				_, err = s.unarchiveAgent(ctx, rec.ID)
			}
			if err == nil {
				_, err = s.chief.switchSessionKeyToAgent(sessionKey, rec.ID)
			}
			if err != nil {
				actionErr = err
			} else {
				response["sessionId"] = chiefNativeID(*selected)
			}
		}
	case "archive", "unarchive":
		sessions, err := s.chief.listChiefNativeSessions(ctx, sessionKey)
		if err != nil {
			actionErr = err
			break
		}
		count := 0
		cutoff := time.Now().Add(-7 * 24 * time.Hour)
		for i := range sessions {
			session := &sessions[i]
			active, main, archived := chiefNativeTags(*session, sessionKey)
			if action == "unarchive" {
				if !archived {
					continue
				}
			} else {
				if active || main || archived {
					continue
				}
				mode := strings.ToLower(target)
				if mode == "" {
					mode = "others"
				}
				selected := mode == "others" || mode == "all" || mode == "side"
				if mode == "7d" {
					modified, parseErr := time.Parse(time.RFC3339Nano, chiefNativeModified(*session))
					selected = parseErr == nil && modified.Before(cutoff)
				} else if !selected {
					id := chiefNativeID(*session)
					agentID := ""
					if session.Record != nil {
						agentID = session.Record.ID
					}
					selected = target == id || target == agentID || strings.HasPrefix(id, target) || strings.HasPrefix(agentID, target)
				}
				if !selected {
					continue
				}
			}
			rec, ensureErr := s.chief.ensureChiefNativeRecord(*session, sessionKey)
			if ensureErr != nil {
				actionErr = ensureErr
				break
			}
			if action == "unarchive" {
				_, err = s.unarchiveAgent(ctx, rec.ID)
			} else {
				err = s.archiveAgentByID(ctx, rec.ID, "chief-cli")
			}
			if err != nil {
				actionErr = err
				break
			}
			count++
		}
		response["count"] = count
	default:
		actionErr = fmt.Errorf("unsupported Chief session action %q", req.Action)
	}
	if actionErr != nil {
		response["error"] = actionErr.Error()
	}
	_ = s.sendSessionMsg(ctx, sink, "chief.session.manage.response", response)
}
