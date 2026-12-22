package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/terminal"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func (s *Server) handleFileExplorer(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID     string `json:"requestId"`
		Cwd           string `json:"cwd"`
		Path          string `json:"path"`
		Mode          string `json:"mode"` // "list" | "file"
		AcceptBinary  bool   `json:"acceptBinary"`
		IfImageDigest string `json:"ifImageDigest"`
		MaxBytes      int    `json:"maxBytes"`
	}
	_ = json.Unmarshal(raw, &req)

	relPath := req.Path
	if strings.TrimSpace(relPath) == "" {
		relPath = "."
	}
	cwd := strings.TrimSpace(req.Cwd)
	if cwd == "" {
		_ = sendSessionMsg(ctx, sink, "file_explorer_response", map[string]any{
			"cwd":       req.Cwd,
			"path":      relPath,
			"mode":      req.Mode,
			"directory": nil,
			"file":      nil,
			"error":     "cwd is required",
			"requestId": req.RequestID,
		})
		return
	}

	if req.Mode == "list" {
		dir, err := workspace.ListDirectory(cwd, relPath)
		if err != nil {
			_ = sendSessionMsg(ctx, sink, "file_explorer_response", map[string]any{
				"cwd":       cwd,
				"path":      relPath,
				"mode":      req.Mode,
				"directory": nil,
				"file":      nil,
				"error":     err.Error(),
				"requestId": req.RequestID,
			})
			return
		}
		_ = sendSessionMsg(ctx, sink, "file_explorer_response", map[string]any{
			"cwd":       cwd,
			"path":      dir.Path,
			"mode":      req.Mode,
			"directory": dir,
			"file":      nil,
			"error":     nil,
			"requestId": req.RequestID,
		})
		return
	}

	fc, err := workspace.ReadFileIfImageChanged(cwd, relPath, req.MaxBytes, req.IfImageDigest)
	if err == workspace.ErrFileTooLarge {
		_ = sendSessionMsg(ctx, sink, "file_explorer_response", map[string]any{
			"cwd":       cwd,
			"path":      relPath,
			"mode":      req.Mode,
			"directory": nil,
			"file":      nil,
			"error":     err.Error(),
			"errorCode": "file_too_large",
			"requestId": req.RequestID,
		})
		return
	}
	if err != nil {
		_ = sendSessionMsg(ctx, sink, "file_explorer_response", map[string]any{
			"cwd":       cwd,
			"path":      relPath,
			"mode":      req.Mode,
			"directory": nil,
			"file":      nil,
			"error":     err.Error(),
			"requestId": req.RequestID,
		})
		return
	}
	// acceptBinary=false means the client cannot render raw bytes: report it as binary
	// without shipping a payload it would choke on.
	if fc.Kind == "binary" && !req.AcceptBinary {
		fc.Content = ""
		fc.Encoding = "none"
	}
	_ = sendSessionMsg(ctx, sink, "file_explorer_response", map[string]any{
		"cwd":       cwd,
		"path":      fc.Path,
		"mode":      req.Mode,
		"directory": nil,
		"file":      fc,
		"error":     nil,
		"requestId": req.RequestID,
	})
}

func (s *Server) handleFileSubscribe(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID      string `json:"requestId"`
		SubscriptionID string `json:"subscriptionId"`
		Cwd            string `json:"cwd"`
		Path           string `json:"path"`
	}
	_ = json.Unmarshal(raw, &req)
	ver := workspace.StatFileVersion(req.Cwd, req.Path)
	s.RegisterFileSubscription(req.SubscriptionID, sink, req.Cwd, req.Path, ver.Revision)
	_ = sendSessionMsg(ctx, sink, "fs.file.subscribe.response", map[string]any{
		"subscriptionId": req.SubscriptionID,
		"initial":        ver,
		"requestId":      req.RequestID,
	})
}

func (s *Server) handleFileUnsubscribe(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID      string `json:"requestId"`
		SubscriptionID string `json:"subscriptionId"`
	}
	_ = json.Unmarshal(raw, &req)
	s.UnregisterFileSubscription(req.SubscriptionID)
	_ = sendSessionMsg(ctx, sink, "fs.file.unsubscribe.response", map[string]any{
		"subscriptionId": req.SubscriptionID,
		"requestId":      req.RequestID,
	})
}

func (s *Server) handleFileWrite(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID          string `json:"requestId"`
		Cwd                string `json:"cwd"`
		Path               string `json:"path"`
		Content            string `json:"content"`
		ExpectedModifiedAt string `json:"expectedModifiedAt"`
		ExpectedRevision   string `json:"expectedRevision"`
	}
	_ = json.Unmarshal(raw, &req)
	res := workspace.WriteFile(req.Cwd, req.Path, req.Content, req.ExpectedModifiedAt, req.ExpectedRevision)
	_ = sendSessionMsg(ctx, sink, "fs.file.write.response", map[string]any{
		"result":    res,
		"requestId": req.RequestID,
	})
}

func (s *Server) handleFileEntryCreate(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID  string `json:"requestId"`
		Cwd        string `json:"cwd"`
		ParentPath string `json:"parentPath"`
		Name       string `json:"name"`
		Kind       string `json:"kind"`
	}
	_ = json.Unmarshal(raw, &req)
	createdPath, err := workspace.CreateEntry(req.Cwd, req.ParentPath, req.Name, req.Kind)
	if err != nil {
		_ = sendSessionMsg(ctx, sink, "fs.entry.create.response", map[string]any{
			"cwd":        req.Cwd,
			"parentPath": req.ParentPath,
			"path":       nil,
			"success":    false,
			"error":      entryErrorMessage(err, req.Name),
			"requestId":  req.RequestID,
		})
		return
	}
	_ = sendSessionMsg(ctx, sink, "fs.entry.create.response", map[string]any{
		"cwd":        req.Cwd,
		"parentPath": req.ParentPath,
		"path":       createdPath,
		"success":    true,
		"error":      nil,
		"requestId":  req.RequestID,
	})
}

func (s *Server) handleFileEntryRename(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		Cwd       string `json:"cwd"`
		Path      string `json:"path"`
		Name      string `json:"name"`
	}
	_ = json.Unmarshal(raw, &req)
	renamed, err := workspace.RenameEntry(req.Cwd, req.Path, req.Name)
	if err != nil {
		_ = sendSessionMsg(ctx, sink, "fs.entry.rename.response", map[string]any{
			"cwd":         req.Cwd,
			"path":        req.Path,
			"renamedPath": nil,
			"success":     false,
			"error":       entryErrorMessage(err, req.Name),
			"requestId":   req.RequestID,
		})
		return
	}
	_ = sendSessionMsg(ctx, sink, "fs.entry.rename.response", map[string]any{
		"cwd":         req.Cwd,
		"path":        req.Path,
		"renamedPath": renamed,
		"success":     true,
		"error":       nil,
		"requestId":   req.RequestID,
	})
}

func (s *Server) handleFileEntryDelete(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		Cwd       string `json:"cwd"`
		Path      string `json:"path"`
	}
	_ = json.Unmarshal(raw, &req)
	if err := workspace.DeleteEntry(req.Cwd, req.Path); err != nil {
		_ = sendSessionMsg(ctx, sink, "fs.entry.delete.response", map[string]any{
			"cwd":       req.Cwd,
			"path":      req.Path,
			"success":   false,
			"error":     err.Error(),
			"requestId": req.RequestID,
		})
		return
	}
	_ = sendSessionMsg(ctx, sink, "fs.entry.delete.response", map[string]any{
		"cwd":       req.Cwd,
		"path":      req.Path,
		"success":   true,
		"error":     nil,
		"requestId": req.RequestID,
	})
}

func (s *Server) handleCheckoutStatus(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		Cwd       string `json:"cwd"`
	}
	_ = json.Unmarshal(raw, &req)
	st := workspace.GetCheckoutStatus(ctx, req.Cwd, req.RequestID)
	_ = sendSessionMsg(ctx, sink, "checkout_status_response", st)
}

func (s *Server) handleCheckoutCommitsList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		Cwd       string `json:"cwd"`
	}
	_ = json.Unmarshal(raw, &req)
	baseRef, commits, err := workspace.ListCommits(ctx, req.Cwd, 30)
	if err != nil {
		_ = sendSessionMsg(ctx, sink, "checkout.commits.list.response", map[string]any{
			"cwd":       req.Cwd,
			"baseRef":   nil,
			"commits":   []any{},
			"error":     map[string]any{"code": "git_error", "message": err.Error()},
			"requestId": req.RequestID,
		})
		return
	}
	_ = sendSessionMsg(ctx, sink, "checkout.commits.list.response", map[string]any{
		"cwd":       req.Cwd,
		"baseRef":   baseRef,
		"commits":   commits,
		"error":     nil,
		"requestId": req.RequestID,
	})
}

func (s *Server) handleCheckoutWorktreesList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		Cwd       string `json:"cwd"`
	}
	_ = json.Unmarshal(raw, &req)
	worktrees, err := workspace.ListCheckoutWorktrees(ctx, req.Cwd)
	if err != nil {
		_ = sendSessionMsg(ctx, sink, "checkout.worktrees.list.response", map[string]any{
			"cwd":       req.Cwd,
			"worktrees": []any{},
			"error":     map[string]any{"code": "git_error", "message": err.Error()},
			"requestId": req.RequestID,
		})
		return
	}
	_ = sendSessionMsg(ctx, sink, "checkout.worktrees.list.response", map[string]any{
		"cwd":       req.Cwd,
		"worktrees": worktrees,
		"error":     nil,
		"requestId": req.RequestID,
	})
}

func (s *Server) handleFetchRecentProviderSessions(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string   `json:"requestId"`
		Cwd       string   `json:"cwd"`
		Limit     int      `json:"limit"`
		Since     string   `json:"since"`
		Providers []string `json:"providers"`
		// Query filters by session title or first message. The import dialog has a search box, and
		// without it every keystroke re-lists everything.
		Query string `json:"query"`
	}
	_ = json.Unmarshal(raw, &req)

	// A provider filter selects which providers are listed. It used to read "the request names
	// providers and pi is not among them, so return nothing", which answered every claude-only
	// request with an empty list: the import sheet asks per provider, so the claude rows never
	// appeared at all.
	includePi := len(req.Providers) == 0 || containsString(req.Providers, "pi")
	includeClaude := len(req.Providers) == 0 || containsString(req.Providers, "claude")
	// The sheet asks once per provider, so a provider this daemon cannot read sessions from has to
	// answer as a failure rather than an empty list: an empty list reads as "you have no history"
	// and the inline retry row never appears.
	providerErrors := make([]map[string]any, 0, len(req.Providers))
	canListFiles := func(provider string, included bool) bool {
		if !included {
			return false
		}
		if _, _, err := providers.ProviderSpecForLaunch(provider, s.providerConfigFor(provider)); err != nil {
			providerErrors = append(providerErrors, map[string]any{"provider": provider, "message": err.Error()})
			return false
		}
		return true
	}
	includePi = canListFiles("pi", includePi)
	includeClaude = canListFiles("claude", includeClaude)
	for _, provider := range req.Providers {
		if provider == "pi" || provider == "claude" {
			continue
		}
		spec := providers.ResolveProviderSpecWithConfig(provider, s.providerConfigFor(provider))
		if spec.Protocol != "codex-rpc" && spec.Protocol != "opencode-http" && spec.Protocol != "msp" && spec.Protocol != "acp" && spec.Protocol != "omp-rpc" && spec.Protocol != "pi-rpc" && spec.Protocol != "claude-stream" {
			providerErrors = append(providerErrors, map[string]any{"provider": provider, "message": fmt.Sprintf("%s sessions cannot be listed by this host", provider)})
		}
	}

	// A session that is already imported must not appear again: the picker would offer a row that
	// fails (or silently duplicates) when clicked. The count of what was hidden is reported so the
	// user knows the list is filtered rather than short.
	importedHandles, importedErr := s.importedProviderHandles()
	if importedErr != nil {
		importedHandles = map[string]bool{}
	}
	filteredCount := 0

	// A search or filtered listing scans deeper than the page it returns: filtering happens after
	// listing, so scanning only `limit` sessions means an already-imported or helper session at the
	// top hides real sessions behind it. 500 is the node daemon's search scan bound.
	effectiveLimit := req.Limit
	if effectiveLimit <= 0 {
		effectiveLimit = 20
	}
	listLimit := max(effectiveLimit+len(importedHandles), effectiveLimit*3)
	if strings.TrimSpace(req.Query) != "" && listLimit < importSessionSearchScanLimit {
		listLimit = importSessionSearchScanLimit
	}
	var sessions []pi.ImportableSession
	if includePi {
		historyOptions, historyErr := s.piHistoryOptionsFor("pi", req.Cwd, listLimit)
		if historyErr != nil {
			providerErrors = append(providerErrors, map[string]any{"provider": "pi", "message": historyErr.Error()})
		} else {
			historyOptions.Since = req.Since
			var listErr error
			sessions, listErr = pi.ListImportableSessions(historyOptions)
			if listErr != nil {
				providerErrors = append(providerErrors, map[string]any{"provider": "pi", "message": listErr.Error()})
				sessions = nil
			}
		}
	}
	query := strings.ToLower(strings.TrimSpace(req.Query))
	if query != "" {
		filtered := sessions[:0]
		for _, session := range sessions {
			if matchesSessionQuery(session, query) {
				filtered = append(filtered, session)
			}
		}
		sessions = filtered
	}

	entries := make([]map[string]any, 0, len(sessions))
	appendEntry := func(provider, providerLabel, handleID, cwd, title string, firstPrompt, lastPrompt *string, lastActivityAt string) {
		if isMetadataGenerationSession(title, firstPrompt) {
			return
		}
		if query != "" && !matchesSessionPreview(title, firstPrompt, lastPrompt, query) {
			return
		}
		if isImportedProviderHandle(importedHandles, provider, handleID) {
			filteredCount++
			return
		}
		entries = append(entries, map[string]any{
			"providerId":         provider,
			"provider":           provider,
			"providerLabel":      providerLabel,
			"providerHandleId":   handleID,
			"cwd":                cwd,
			"title":              title,
			"firstPromptPreview": firstPrompt,
			"lastPromptPreview":  lastPrompt,
			"lastActivityAt":     lastActivityAt,
		})
	}

	for _, sess := range sessions {
		piTitle := ""
		if sess.Title != nil {
			piTitle = *sess.Title
		}
		appendEntry("pi", "Pi", sess.ProviderHandleID, sess.Cwd, piTitle, sess.FirstPromptPreview, sess.LastPromptPreview, sess.LastActivityAt)
	}

	if includeClaude {
		if claudeSessions, err := providers.ListClaudeSessions("", req.Cwd, listLimit); err == nil {
			for _, cs := range claudeSessions {
				appendEntry("claude", "Claude Code", cs.ProviderHandleID, cs.Cwd, cs.Title, cs.FirstPromptPreview, cs.LastPromptPreview, cs.LastActivityAt)
			}
		}
	}

	nativeProviders := req.Providers
	if len(nativeProviders) == 0 {
		nativeProviders = []string{"codex", "opencode"}
		// OMP is opt-in, so discover it here only when the user configured an OMP provider. A
		// derived provider keeps its own id in the import row and resumes through that config.
		for providerID, raw := range providersFromConfig(s.store.LoadDaemonConfig()) {
			if _, ok := raw.(map[string]any); !ok || providerID == "pi" || providerID == "claude" {
				continue
			}
			spec := providers.ResolveProviderSpecWithConfig(providerID, s.providerConfigFor(providerID))
			if spec.Protocol == "omp-rpc" || spec.Protocol == "pi-rpc" {
				nativeProviders = append(nativeProviders, providerID)
			}
		}
		sort.Strings(nativeProviders[2:])
	}
	for _, provider := range nativeProviders {
		if provider == "pi" || provider == "claude" {
			continue
		}
		spec := providers.ResolveProviderSpecWithConfig(provider, s.providerConfigFor(provider))
		if spec.Protocol != "codex-rpc" && spec.Protocol != "opencode-http" && spec.Protocol != "msp" && spec.Protocol != "acp" && spec.Protocol != "omp-rpc" && spec.Protocol != "pi-rpc" && spec.Protocol != "claude-stream" {
			continue
		}
		listed, err := s.listNativeProviderSessions(ctx, provider, req.Cwd, listLimit)
		if err != nil {
			providerErrors = append(providerErrors, map[string]any{"provider": provider, "message": err.Error()})
			continue
		}
		for _, session := range listed {
			if req.Since != "" {
				since, sinceErr := time.Parse(time.RFC3339, req.Since)
				activity, activityErr := time.Parse(time.RFC3339, session.LastActivityAt)
				if sinceErr == nil && activityErr == nil && activity.Before(since) {
					continue
				}
			}
			appendEntry(provider, session.ProviderLabel, session.ProviderHandleID, session.Cwd, session.Title, session.FirstPromptPreview, session.LastPromptPreview, session.LastActivityAt)
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return fmt.Sprint(entries[i]["lastActivityAt"]) > fmt.Sprint(entries[j]["lastActivityAt"])
	})
	if req.Limit > 0 && len(entries) > req.Limit {
		entries = entries[:req.Limit]
	}

	_ = sendSessionMsg(ctx, sink, "fetch_recent_provider_sessions_response", map[string]any{
		"requestId": req.RequestID,
		"entries":   entries,
		// The import picker shows "N already imported" beside the list; it was hardcoded to 0 and
		// nothing was filtered, so every previously imported session was offered again.
		"filteredAlreadyImportedCount": filteredCount,
		"providerErrors":               providerErrors,
		"error":                        nil,
	})
}

func (s *Server) listNativeProviderSessions(ctx context.Context, provider, cwd string, limit int) ([]sdk.ImportableSession, error) {
	providerConfig := s.providerConfigFor(provider)
	spec, argv, err := providers.ProviderSpecForLaunch(provider, providerConfig)
	if err != nil {
		return nil, err
	}
	command := spec.Binary
	if len(argv) > 0 {
		command = argv[0]
	}
	cfg := providers.LaunchConfig{Provider: provider, ProviderConfig: providerConfig, Cwd: cwd, Env: s.agentEnv(store.AgentRecord{Provider: provider}), HomeDir: s.homeDir}
	switch spec.Protocol {
	case "pi-rpc":
		historyOptions, err := s.piHistoryOptionsFor(provider, cwd, limit)
		if err != nil {
			return nil, err
		}
		sessions, err := pi.ListImportableSessions(historyOptions)
		out := make([]sdk.ImportableSession, 0, len(sessions))
		for _, session := range sessions {
			title := ""
			if session.Title != nil {
				title = *session.Title
			}
			out = append(out, sdk.ImportableSession{Provider: provider, ProviderLabel: spec.Label, ProviderHandleID: session.ProviderHandleID, Cwd: session.Cwd, Title: title, FirstPromptPreview: session.FirstPromptPreview, LastPromptPreview: session.LastPromptPreview, LastActivityAt: session.LastActivityAt})
		}
		return out, err
	case "claude-stream":
		root, err := s.claudeHistoryDirectoryFor(provider, cwd)
		if err != nil {
			return nil, err
		}
		return providers.ListClaudeSessions(root, cwd, limit)
	case "codex-rpc":
		return providers.ListCodexSessions(ctx, command, cwd, cfg.Env, limit)
	case "opencode-http":
		return providers.ListOpenCodeSessions(ctx, cfg, command, cwd, limit)
	case "msp":
		return providers.ListMuseSessions(ctx, cfg, command, argv[min(1, len(argv)):], limit)
	case "omp-rpc":
		return providers.ListOMPProviderSessions(cfg, cwd, limit)
	case "acp":
		if len(argv) > 1 {
			spec.DefaultArgs = argv[1:]
		}
		return providers.ListACPSessions(ctx, cfg, spec, command, cwd, limit)
	default:
		return nil, fmt.Errorf("%s sessions cannot be listed by this host", provider)
	}
}

func (s *Server) handleImportAgent(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		// `providerId` is the protocol field; `provider` was my own name, so an imported
		// session was always attributed to whatever the daemon defaults to.
		ProviderId string `json:"providerId"`
		Provider   string `json:"provider"`
		// `workspaceId` places the imported agent in the workspace the user picked; dropping it
		// left the agent unattached.
		WorkspaceID      string                        `json:"workspaceId"`
		ProviderHandleID string                        `json:"providerHandleId"`
		Handle           *store.AgentPersistenceHandle `json:"handle"`
		SessionID        string                        `json:"sessionId"`
		Overrides        map[string]any                `json:"overrides"`
		Cwd              string                        `json:"cwd"`
		// Labels carry relationships the imported session already had — a parent agent id, a
		// role. Dropping them imports the transcript but loses the structure around it, so a
		// subagent comes back as a top-level agent.
		Labels map[string]any `json:"labels"`
	}
	decodeErr := json.Unmarshal(raw, &req)
	if req.Handle != nil {
		if req.Provider == "" {
			req.Provider = req.Handle.Provider
		}
		if req.ProviderHandleID == "" {
			req.ProviderHandleID = stringifyHandle(req.Handle.NativeHandle)
			if req.ProviderHandleID == "" {
				req.ProviderHandleID = req.Handle.SessionID
			}
		}
	}
	if req.Cwd == "" {
		req.Cwd, _ = req.Overrides["cwd"].(string)
	}
	if strings.TrimSpace(req.Provider) == "" {
		req.Provider = req.ProviderId
	}

	if strings.TrimSpace(req.ProviderHandleID) == "" {
		req.ProviderHandleID = req.SessionID
	}
	failImport := func(message string) {
		_ = sendSessionMsg(ctx, sink, "status", map[string]any{
			"status":    "agent_create_failed",
			"requestId": req.RequestID,
			"error":     message,
		})
	}

	if decodeErr != nil {
		failImport("invalid resume or import request")
		return
	}
	provider := providerOrDefault(req.Provider)
	spec, _, specErr := providers.ProviderSpecForLaunch(provider, s.providerConfigFor(provider))
	if specErr != nil {
		failImport(specErr.Error())
		return
	}
	handle := strings.TrimSpace(req.ProviderHandleID)
	if s.providerSessionAlreadyImported(provider, handle) {
		failImport(fmt.Sprintf("Provider session is already imported: %s", handle))
		return
	}
	if archived := s.archivedProviderSession(provider, handle); archived != nil {
		if strings.TrimSpace(archived.Cwd) != "" {
			if _, ws, wsErr := s.ensureWorkspaceForCwd(archived.Cwd); wsErr != nil {
				failImport(wsErr.Error())
				return
			} else if ws.WorkspaceID != "" && archived.WorkspaceID != ws.WorkspaceID {
				archived.WorkspaceID = ws.WorkspaceID
				if err := s.store.UpsertAgent(*archived); err != nil {
					failImport(err.Error())
					return
				}
			}
		}
		reopened, reopenErr := s.unarchiveAgent(ctx, archived.ID)
		if reopenErr != nil {
			failImport(reopenErr.Error())
			return
		}
		if reopened == nil {
			reopened = archived
		}
		if len(req.Overrides) > 0 {
			mp, err := s.startOrGetPiAgent(*reopened)
			if err == nil {
				err = s.applyACPResumeOverrides(ctx, mp, req.Overrides)
			}
			if err != nil {
				failImport(err.Error())
				return
			}
			restored := mp.recordSnapshot()
			reopened = &restored
		}
		s.broadcastAgentUpdate(*reopened)
		_ = sendSessionMsg(ctx, sink, "status", map[string]any{
			"status":       "agent_resumed",
			"agentId":      reopened.ID,
			"requestId":    req.RequestID,
			"timelineSize": 0,
			"agent":        s.buildAgentSnapshotPayload(*reopened),
		})
		return
	}

	var rec store.AgentRecord
	var history []sdk.TimelineEntry
	if spec.Protocol == "pi-rpc" {
		sessionFile := strings.TrimSpace(req.ProviderHandleID)
		desc, err := pi.ParseSessionFile(sessionFile, time.Now())
		if err != nil || desc == nil {
			failImport("invalid or missing Pi session file")
			return
		}
		cwd := strings.TrimSpace(req.Cwd)
		if cwd == "" {
			cwd = desc.Cwd
		}
		_, ws, err := s.ensureWorkspaceForCwd(cwd)
		if err != nil {
			failImport(err.Error())
			return
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		rec = store.AgentRecord{
			ID:          newAgentID(),
			Provider:    provider,
			Cwd:         cwd,
			WorkspaceID: ws.WorkspaceID,
			CreatedAt:   now,
			UpdatedAt:   desc.LastActivityAt,
			Title:       desc.Title,
			Labels:      importLabels(req.Labels),
			LastStatus:  "idle",
			Config: &store.AgentConfig{
				Model:            desc.Model,
				ThinkingOptionID: desc.ThinkingOptionID,
			},
			Persistence: &store.AgentPersistenceHandle{
				Provider:     provider,
				SessionID:    sessionFile,
				NativeHandle: sessionFile,
			},
		}
		if entries, loadErr := pi.LoadTimelineFromJSONL(sessionFile); loadErr == nil {
			history = entries
		}
	} else if spec.Protocol == "omp-rpc" {
		importCfg := providers.LaunchConfig{Provider: provider, ProviderConfig: s.providerConfigFor(provider), Cwd: strings.TrimSpace(req.Cwd), Env: s.agentEnv(store.AgentRecord{Provider: provider}), HomeDir: s.homeDir}
		desc, resolveErr := providers.ResolveOMPImportSession(importCfg, strings.TrimSpace(req.ProviderHandleID))
		if resolveErr == nil {
			cwd := strings.TrimSpace(req.Cwd)
			if cwd == "" {
				cwd = strings.TrimSpace(desc.Cwd)
			}
			if cwd == "" {
				failImport("an import needs the working directory of the session")
				return
			}
			_, ws, err := s.ensureWorkspaceForCwd(cwd)
			if err != nil {
				failImport(err.Error())
				return
			}
			now := time.Now().UTC().Format(time.RFC3339Nano)
			updated := strings.TrimSpace(desc.LastActivityAt)
			if updated == "" {
				updated = now
			}
			sessionID := strings.TrimSpace(desc.SessionID)
			if sessionID == "" {
				sessionID = strings.TrimSpace(req.ProviderHandleID)
			}
			var title *string
			if value := strings.TrimSpace(desc.Title); value != "" {
				title = &value
			}
			rec = store.AgentRecord{
				ID:          newAgentID(),
				Provider:    provider,
				Cwd:         cwd,
				WorkspaceID: ws.WorkspaceID,
				CreatedAt:   now,
				UpdatedAt:   updated,
				Title:       title,
				Labels:      importLabels(req.Labels),
				LastStatus:  "idle",
				Persistence: &store.AgentPersistenceHandle{
					Provider:     provider,
					SessionID:    sessionID,
					NativeHandle: desc.ProviderHandleID,
				},
			}
		} else {
			imported, err := s.importProviderTranscript(provider, strings.TrimSpace(req.ProviderHandleID), strings.TrimSpace(req.Cwd))
			if err != nil {
				failImport(importFailureMessage(provider, err))
				return
			}
			rec = imported.record
			rec.Labels = importLabels(req.Labels)
			history = imported.history
		}
	} else {
		imported, err := s.importProviderTranscript(provider, strings.TrimSpace(req.ProviderHandleID), strings.TrimSpace(req.Cwd))
		if err != nil {
			failImport(importFailureMessage(provider, err))
			return
		}
		rec = imported.record
		rec.Labels = importLabels(req.Labels)
		history = imported.history
	}

	if strings.TrimSpace(req.WorkspaceID) != "" {
		rec.WorkspaceID = strings.TrimSpace(req.WorkspaceID)
	}
	mp, err := s.startOrGetPiAgent(rec)
	if err != nil {
		// Starting the imported agent launches its provider CLI. On a host without that CLI the
		// error is `exec: "claude": executable file not found in $PATH`, which the import sheet
		// renders verbatim in the user's face.
		failImport(importFailureMessage(provider, err))
		return
	}
	if err := s.applyACPResumeOverrides(ctx, mp, req.Overrides); err != nil {
		_ = s.detachAndCloseRuntime(rec.ID, mp)
		failImport(importFailureMessage(provider, err))
		return
	}
	if spec.Protocol != "pi-rpc" && spec.Protocol != "claude-stream" && spec.Protocol != "codex-rpc" && spec.Protocol != "opencode-http" && spec.Protocol != "omp-rpc" {
		if loader, ok := mp.session.(interface{ LoadNativeHistory(context.Context) error }); ok {
			if err := loader.LoadNativeHistory(ctx); err != nil {
				_ = s.detachAndCloseRuntime(rec.ID, mp)
				failImport(importFailureMessage(provider, err))
				return
			}
		}
	}
	if len(history) > 0 {
		mp.seedHistory(history)
	}
	agentRecord := mp.recordSnapshot()
	_ = s.store.UpsertAgent(agentRecord)
	// The importing client learns about the agent from the response, but every other socket — and
	// this one's directory store, which the agent panel reads titles and status from — needs the
	// same upsert Node emits when it registers the imported session.
	s.broadcastAgentUpdate(agentRecord)
	// The client waits for `agent_resumed`: that is the status its import request selects on, and
	// answering with `agent_created` left the import sheet open forever.
	_ = sendSessionMsg(ctx, sink, "status", map[string]any{
		"status":       "agent_resumed",
		"agentId":      agentRecord.ID,
		"requestId":    req.RequestID,
		"timelineSize": mp.session.StreamSeq(),
		"agent":        s.buildAgentSnapshotPayload(agentRecord),
	})
}

func (s *Server) configuredTerminalDefaultShell() string {
	// LoadDaemonConfig returns the flattened `daemon` section (not nested under "daemon").
	if cfg := s.store.LoadDaemonConfig(); cfg != nil {
		if v, ok := cfg["terminalDefaultShell"].(string); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func (s *Server) resolveTerminalCommand(command string) string {
	if trimmed := strings.TrimSpace(command); trimmed != "" {
		return trimmed
	}
	return terminal.ResolveDefaultShell(s.configuredTerminalDefaultShell())
}

func (s *Server) handleCreateTerminal(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID   string `json:"requestId"`
		Cwd         string `json:"cwd"`
		WorkspaceID string `json:"workspaceId"`
		// AgentID: a terminal opened "for this agent" must start in that agent's cwd, not the
		// daemon's. The client sends it whenever a session tab opens a shell.
		AgentID string   `json:"agentId"`
		Name    string   `json:"name"`
		Command string   `json:"command"`
		Args    []string `json:"args"`
		Size    *struct {
			Rows uint16 `json:"rows"`
			Cols uint16 `json:"cols"`
		} `json:"size"`
	}
	_ = json.Unmarshal(raw, &req)

	cwd := strings.TrimSpace(req.Cwd)
	if cwd == "" && strings.TrimSpace(req.AgentID) != "" {
		if rec, err := s.store.GetAgent(req.AgentID); err == nil && rec != nil {
			cwd = rec.Cwd
		}
	}
	if cwd == "" && strings.TrimSpace(req.WorkspaceID) != "" {
		workspaces, _ := s.store.ListWorkspaces()
		for _, ws := range workspaces {
			if ws.WorkspaceID == req.WorkspaceID {
				cwd = ws.Cwd
				break
			}
		}
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(cwd); err == nil {
		cwd = abs
	}

	var rows, cols uint16 = 24, 80
	if req.Size != nil {
		if req.Size.Rows > 0 {
			rows = req.Size.Rows
		}
		if req.Size.Cols > 0 {
			cols = req.Size.Cols
		}
	}

	var b [6]byte
	_, _ = rand.Read(b[:])
	termID := "term_" + hex.EncodeToString(b[:])
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "Terminal"
	}

	sess, err := terminal.StartSession(terminal.StartOptions{
		ID:          termID,
		Name:        name,
		Cwd:         cwd,
		WorkspaceID: req.WorkspaceID,
		Command:     s.resolveTerminalCommand(req.Command),
		Args:        req.Args,
		Rows:        rows,
		Cols:        cols,
		ActivityURL: s.terminalActivityURL(),
		// Without this the running indicator never moves: the state was tracked but nothing
		// broadcast it, so the sidebar showed every terminal as idle forever.
		//
		// Activity travels inside terminals_changed rather than as its own message, because the
		// client already replaces its terminal list from that payload — a separate event would
		// need a second reducer and could disagree with the list.
		OnActivityChange: func(_state, _attentionReason string) {
			s.broadcastTerminalsChanged(cwd, req.WorkspaceID)
		},
	})
	if err != nil {
		_ = sendSessionMsg(ctx, sink, "create_terminal_response", map[string]any{
			"terminal":  nil,
			"error":     err.Error(),
			"requestId": req.RequestID,
		})
		return
	}

	s.registerTerminalSession(sess)

	// Persist the tab list so a restart can recreate it, and let other clients see the new tab.
	s.broadcastTerminalsChanged(sess.Cwd, sess.WorkspaceID)

	nowMs := time.Now().UnixMilli()
	_ = sendSessionMsg(ctx, sink, "create_terminal_response", map[string]any{
		"terminal": map[string]any{
			"id":          sess.ID,
			"name":        sess.Name,
			"cwd":         sess.Cwd,
			"workspaceId": sess.WorkspaceID,
			"activity":    terminalActivityPayload(sess, nowMs),
		},
		"error":     nil,
		"requestId": req.RequestID,
	})
}

func (s *Server) handleListTerminals(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID   string `json:"requestId"`
		Cwd         string `json:"cwd"`
		WorkspaceID string `json:"workspaceId"`
	}
	_ = json.Unmarshal(raw, &req)

	nowMs := time.Now().UnixMilli()
	// Snapshot the list under the lock, then filter outside it: the scope check reads the store.
	s.mu.Lock()
	all := make([]*terminal.Session, 0, len(s.terminals))
	for _, t := range s.terminals {
		all = append(all, t)
	}
	s.mu.Unlock()

	list := make([]map[string]any, 0, len(all))
	for _, t := range all {
		if !s.terminalInScope(t, req.Cwd, req.WorkspaceID) {
			continue
		}
		entry := map[string]any{
			"id":          t.ID,
			"name":        t.Name,
			"cwd":         t.Cwd,
			"workspaceId": t.WorkspaceID,
			"activity":    terminalActivityPayload(t, nowMs),
		}
		// `title` is the rename the user typed; `name` stays the shell. The tab label reads the
		// title, so omitting it left a renamed terminal looking unrenamed after a reload.
		if title := t.TitleValue(); title != "" {
			entry["title"] = title
		}
		list = append(list, entry)
	}

	payload := map[string]any{
		"terminals": list,
		"requestId": req.RequestID,
	}
	if req.Cwd != "" {
		payload["cwd"] = req.Cwd
	}
	_ = sendSessionMsg(ctx, sink, "list_terminals_response", payload)
}

// terminalInScope reports whether a terminal belongs to the workspace the caller asked about.
//
// Filtering on workspaceId alone is not enough: unscoped terminals would leak into every list.
// A workspace owns the terminals whose cwd
// sits at or below its root, and the terminal's own workspaceId must agree when both sides know it.
func (s *Server) terminalInScope(t *terminal.Session, cwd, workspaceID string) bool {
	if workspaceID != "" && t.WorkspaceID != "" && t.WorkspaceID != workspaceID {
		return false
	}
	root := cwd
	if workspaceID != "" {
		if workspaces, err := s.store.ListWorkspaces(); err == nil {
			for _, ws := range workspaces {
				if ws.WorkspaceID == workspaceID {
					root = ws.Cwd
					break
				}
			}
		}
	}
	if root == "" {
		return true
	}
	return pathWithinRoot(root, t.Cwd)
}

// pathWithinRoot reports whether candidate is root or lives below it.
//
// A plain prefix test would treat a repository and the worktree checked out under it as the same
// root, and each would list the other's terminals.
func pathWithinRoot(root, candidate string) bool {
	if root == "" || candidate == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(candidate))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func (s *Server) handleSubscribeTerminal(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID       string `json:"requestId"`
		TerminalID      string `json:"terminalId"`
		InitialSnapshot string `json:"initialSnapshot"`
		// `restore` selects how the client catches up: replaying bytes is cheap but can be huge;
		// a snapshot is bounded. Ignoring it meant every reconnect got both.
		Restore *struct {
			Mode            string `json:"mode"` // "live" | "visible-snapshot" | "full-snapshot"
			Resume          *bool  `json:"resume"`
			ScrollbackLines *int   `json:"scrollbackLines"`
			Size            *struct {
				Rows int `json:"rows"`
				Cols int `json:"cols"`
			} `json:"size"`
		} `json:"restore"`
	}
	_ = json.Unmarshal(raw, &req)

	s.mu.Lock()
	slot, ok := s.terminalSlotsByID[req.TerminalID]
	var sess *terminal.Session
	if ok {
		sess = s.terminals[slot]
	}
	s.mu.Unlock()

	if sess == nil {
		_ = sendSessionMsg(ctx, sink, "subscribe_terminal_response", map[string]any{
			"terminalId": req.TerminalID,
			"error":      "Terminal not found",
			"requestId":  req.RequestID,
		})
		return
	}

	_ = sendSessionMsg(ctx, sink, "subscribe_terminal_response", map[string]any{
		"terminalId": req.TerminalID,
		"slot":       slot,
		"error":      nil,
		"requestId":  req.RequestID,
	})

	// A subscribing client that reports its own size is claiming the terminal, exactly as Node does
	// in handleSubscribeTerminalRequest. The subscribe frame is the first thing a remounting pane
	// sends, and it carries the size it is about to render at; without applying it the pty keeps the
	// size of whatever pane was focused before, and the client never sends a resize frame because it
	// records this size as already sent.
	if req.Restore != nil && req.Restore.Size != nil {
		terminal.ApplySize(sess, sinkOwnerToken(sink), uint16(req.Restore.Size.Rows), uint16(req.Restore.Size.Cols), terminal.IntentClaim)
	}

	// Restore mode decides what the client receives; see restorePlan below.
	plan := planTerminalRestore(req.Restore)

	// A client that says it still holds the grid only wants the bytes it missed. Answering with a
	// snapshot would reset the terminal it was trying to keep, which is what `resume` exists to
	// avoid: the client prepends a reset when it renders a snapshot, so a resume that ships one
	// looks identical to a fresh mount.
	if restoreResumes(req.Restore) {
		if delivered, ok := s.terminalDeliveredRevision(sink, req.TerminalID); ok {
			if res := sess.ResumeSince(delivered); res != nil {
				if res.Data != "" {
					_ = sink.SendBinary(ctx, terminal.EncodeFrame(terminal.OpcodeOutput, slot, []byte(res.Data)))
				}
				s.markTerminalDelivered(sink, req.TerminalID, res.Revision)
				plan = terminalRestorePlan{}
			}
		}
	}

	if plan.sendSnapshot && sess.VT() != nil {
		if plan.scrollbackLines > 0 {
			_, snapFrame := sess.VT().SnapshotWithScrollback(slot, plan.scrollbackLines)
			_ = sink.SendBinary(ctx, snapFrame)
		} else {
			_, snapFrame := sess.VT().Snapshot(slot)
			_ = sink.SendBinary(ctx, snapFrame)
		}
	}
	if plan.sendReplay {
		var replay strings.Builder
		if sess.VT() != nil {
			replay.WriteString(sess.VT().ReplayPreamble())
		}
		// A "live" restore resumes from the client's cursor when it has one; otherwise the
		// whole backlog is replayed.
		var res *terminal.Resumption
		if plan.resumeFromRevision > 0 {
			res = sess.ResumeSince(plan.resumeFromRevision)
		} else {
			res = sess.ResumeSince(0)
		}
		if res != nil {
			replay.WriteString(res.Data)
		}
		if replay.Len() > 0 {
			_ = sink.SendBinary(ctx, terminal.EncodeFrame(terminal.OpcodeOutput, slot, []byte(replay.String())))
		}
	}

	// Subscribe returns an unsubscribe func; dropping it is why unsubscribe requests did
	// nothing: every subscribe added another permanent callback, so reopening a terminal
	// doubled its output and a closed one kept receiving frames forever.
	//
	// Output is buffered until the restore frames above have been written by the single sender
	// below: the session's publishers run on their own goroutines, so writing straight from the
	// callback lets a live chunk overtake the backlog it follows.
	buffer := newTerminalOutputBuffer()
	unsubscribe, currentRevision := sess.Subscribe(buffer.publish)
	s.markTerminalDelivered(sink, req.TerminalID, currentRevision)
	go func() {
		// Bytes this client has been sent since its last snapshot. Node's
		// outputBytesSinceSnapshot: it only decides anything at the moment backpressure appears, so
		// it accumulates harmlessly while the client keeps draining.
		var outputSinceSnapshot int64
		for range buffer.signals() {
			for {
				batch := buffer.take()
				if len(batch) == 0 {
					break
				}
				for _, ev := range batch {
					outputSinceSnapshot += int64(len(ev.Data))
					if terminalOutputOverflow(outputSinceSnapshot, sink) {
						// The client is both far behind in produced output and backed up on the wire.
						// Streaming more bytes to it only grows the queue, so replace it with the
						// authoritative grid, exactly as Node does on output overflow.
						if sess.VT() != nil {
							_, snapFrame := sess.VT().SnapshotWithScrollback(slot, maxTerminalOverflowScrollbackLines)
							_ = sink.SendBinary(context.Background(), snapFrame)
							s.metrics.recordBinary("terminal_snapshot")
						}
						outputSinceSnapshot = 0
						s.markTerminalDelivered(sink, req.TerminalID, ev.Revision)
						continue
					}
					_ = sink.SendBinary(context.Background(), terminal.EncodeFrame(terminal.OpcodeOutput, slot, ev.Data))
					s.metrics.recordBinary("terminal_output")
					s.markTerminalDelivered(sink, req.TerminalID, ev.Revision)
				}
			}
		}
	}()
	s.registerTerminalSubscription(sink, req.TerminalID, func() {
		unsubscribe()
		buffer.close()
	})
}

// registerTerminalSubscription records how to detach a sink from a terminal's output.
//
// Keyed by sink and terminal id: the same socket may subscribe to the same terminal twice (a
// reconnect before the old one is torn down), and both callbacks must be removable.
func (s *Server) registerTerminalSubscription(sink frameSink, terminalID string, unsubscribe func()) {
	if unsubscribe == nil {
		return
	}
	s.mu.Lock()
	if s.terminalUnsubscribers == nil {
		s.terminalUnsubscribers = make(map[frameSink]map[string][]func())
	}
	byTerminal := s.terminalUnsubscribers[sink]
	if byTerminal == nil {
		byTerminal = make(map[string][]func())
		s.terminalUnsubscribers[sink] = byTerminal
	}
	byTerminal[terminalID] = append(byTerminal[terminalID], unsubscribe)
	s.mu.Unlock()
}

// releaseTerminalSubscriptions detaches a sink from one terminal, or from all when terminalID
// is empty (which is what socket teardown needs).
func (s *Server) releaseTerminalSubscriptions(sink frameSink, terminalID string) {
	s.mu.Lock()
	byTerminal := s.terminalUnsubscribers[sink]
	var toRun []func()
	if terminalID == "" {
		for _, fns := range byTerminal {
			toRun = append(toRun, fns...)
		}
		delete(s.terminalUnsubscribers, sink)
	} else if fns, ok := byTerminal[terminalID]; ok {
		toRun = append(toRun, fns...)
		delete(byTerminal, terminalID)
	}
	s.mu.Unlock()

	for _, fn := range toRun {
		fn()
	}
}

// restoreResumes reports whether the client asked to keep its grid and take only new bytes.
func restoreResumes(restore *struct {
	Mode            string `json:"mode"`
	Resume          *bool  `json:"resume"`
	ScrollbackLines *int   `json:"scrollbackLines"`
	Size            *struct {
		Rows int `json:"rows"`
		Cols int `json:"cols"`
	} `json:"size"`
}) bool {
	return restore != nil && restore.Resume != nil && *restore.Resume
}

// terminalDeliveredRevision reports the last output revision this socket has been sent.
func (s *Server) terminalDeliveredRevision(sink frameSink, terminalID string) (int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	revision, ok := s.terminalDelivered[sink][terminalID]
	return revision, ok && revision > 0
}

// markTerminalDelivered records how far this socket has caught up on a terminal.
//
// The cursor outlives the subscription so a reconnect can resume instead of resetting: the
// client keeps its grid across a workspace switch, and a snapshot would clear it.
func (s *Server) markTerminalDelivered(sink frameSink, terminalID string, revision int64) {
	s.mu.Lock()
	if s.terminalDelivered == nil {
		s.terminalDelivered = make(map[frameSink]map[string]int64)
	}
	byTerminal := s.terminalDelivered[sink]
	if byTerminal == nil {
		byTerminal = make(map[string]int64)
		s.terminalDelivered[sink] = byTerminal
	}
	byTerminal[terminalID] = revision
	s.mu.Unlock()
}

// Terminal output backpressure limits, ported from terminal-restore.ts.
//
// Without them a client that stops draining (a phone on a bad network, a paused browser tab) is
// fed every byte the pty produced, so the queue on the socket grows without bound and the pty
// readers wait behind it. The gate only fires when the client is BOTH far behind in produced
// output AND still backed up on the wire: a client that keeps draining reports ~0 buffered and
// streams continuously past the byte threshold.
const (
	// maxTerminalOutputFrameBytes is how much output may accumulate before a snapshot is
	// considered (MAX_TERMINAL_OUTPUT_FRAME_BYTES).
	maxTerminalOutputFrameBytes = 256 * 1024
	// maxClientBufferedBytes is the socket backlog that counts as "backed up"
	// (MAX_CLIENT_BUFFERED_BYTES).
	maxClientBufferedBytes = 4 * 1024 * 1024
	// maxTerminalOverflowScrollbackLines bounds the replacement snapshot; Node uses the same 1000.
	maxTerminalOverflowScrollbackLines = 1000
)

// terminalClientBehind reports whether this sink is too backed up to keep streaming output.
//
// A transport that cannot report backpressure (relay-multiplexed socket, test double) is treated as
// behind, which is Node's `clientBufferedAmount === null` branch: assuming "fine" would let a slow
// client on an unsignalled transport fall behind without bound.
func terminalClientBehind(sink frameSink) bool {
	buffered, known := sinkBuffered(sink)
	return !known || buffered > maxClientBufferedBytes
}

// terminalOutputOverflow is the snapshot decision: the client is BOTH far behind in produced
// output AND still backed up on the wire. Either condition alone is not enough — a draining client
// passes the byte threshold and keeps streaming, and a briefly busy client that is up to date does
// not need a grid redrawn under it.
func terminalOutputOverflow(outputSinceSnapshot int64, sink frameSink) bool {
	return outputSinceSnapshot > maxTerminalOutputFrameBytes && terminalClientBehind(sink)
}

// terminalRestorePlan is what a subscribe should deliver.
type terminalRestorePlan struct {
	sendSnapshot       bool
	scrollbackLines    int
	sendReplay         bool
	resumeFromRevision int64
}

// planTerminalRestore applies the protocol's restore modes.
//
// Ported from terminal-restore.ts. The three modes exist because catching up is a trade:
// replaying bytes is exact but unbounded, a snapshot is bounded but loses scrollback fidelity.
//
//	live             — replay bytes only (cheapest; the client already has the grid)
//	visible-snapshot — snapshot bounded to scrollbackLines, plus preamble
//	full-snapshot    — full snapshot plus preamble
//
// No restore field means the historical behaviour: snapshot then replay, which the app used
// for a first mount.
func planTerminalRestore(restore *struct {
	Mode            string `json:"mode"`
	Resume          *bool  `json:"resume"`
	ScrollbackLines *int   `json:"scrollbackLines"`
	Size            *struct {
		Rows int `json:"rows"`
		Cols int `json:"cols"`
	} `json:"size"`
}) terminalRestorePlan {
	if restore == nil {
		return terminalRestorePlan{sendSnapshot: true, sendReplay: true}
	}
	switch restore.Mode {
	case "live":
		// Replay only. `resume` is handled by the caller's cursor; without one the full
		// backlog is replayed, which is still cheaper than snapshot + replay.
		return terminalRestorePlan{sendReplay: true}
	case "visible-snapshot":
		lines := 200
		if restore.ScrollbackLines != nil {
			lines = *restore.ScrollbackLines
			if lines < 0 {
				lines = 0
			}
			if lines > 1000 {
				lines = 1000
			}
		}
		return terminalRestorePlan{sendSnapshot: true, scrollbackLines: lines, sendReplay: true}
	default: // "full-snapshot" or an unknown mode
		return terminalRestorePlan{sendSnapshot: true, sendReplay: true}
	}
}

// importLabels coerces a request's label map.
//
// Values are strings on the wire; anything else is dropped rather than stringified, because a
// non-string label would be a client bug and inventing a representation for it makes the record
// harder to reason about.
func importLabels(raw map[string]any) map[string]string {
	labels := make(map[string]string, len(raw))
	for key, value := range raw {
		if text, ok := value.(string); ok && strings.TrimSpace(key) != "" && !agentlabels.IsReservedLabel(key) {
			labels[key] = text
		}
	}
	return labels
}

// releaseTerminalSubscriptionsForScope drops subscriptions whose terminal belongs to a workspace
// or directory.
//
// The plural request carries a scope rather than ids: a closing panel knows which workspace it was
// showing, not which terminal ids it had subscribed to.
func (s *Server) releaseTerminalSubscriptionsForScope(sink frameSink, workspaceID, cwd string) {
	if workspaceID == "" && cwd == "" {
		s.releaseTerminalSubscriptions(sink, "")
		return
	}

	// Collect the terminal ids that belong to the scope, then release those.
	s.mu.Lock()
	var scoped []string
	for _, term := range s.terminals {
		if workspaceID != "" && term.WorkspaceID != workspaceID {
			continue
		}
		if cwd != "" && term.Cwd != cwd {
			continue
		}
		scoped = append(scoped, term.ID)
	}
	s.mu.Unlock()

	for _, id := range scoped {
		s.releaseTerminalSubscriptions(sink, id)
	}
}

// matchesSessionQuery tests a session against a lowercased search term.
//
// The title and both prompt previews are checked: a user searching for a session remembers either
// what they called it or what they asked in it, and checking only the title misses the second.
func matchesSessionQuery(session pi.ImportableSession, query string) bool {
	title := ""
	if session.Title != nil {
		title = *session.Title
	}
	return matchesSessionPreview(title, session.FirstPromptPreview, session.LastPromptPreview, query)
}

// matchesSessionPreview is the provider-neutral form of the same filter: every provider's rows are
// matched on the three fields the import sheet shows, so a search behaves the same for all of them.
func matchesSessionPreview(title string, first, last *string, query string) bool {
	for _, candidate := range []*string{&title, first, last} {
		if candidate != nil && strings.Contains(strings.ToLower(*candidate), query) {
			return true
		}
	}
	return false
}

// importedProviderHandles returns the set of `provider:handle` pairs that are already imported.
//
// Read from the agent records rather than from a separate table: an imported session becomes an agent
// whose persistence handle records where it came from, so the records are the authority and cannot
// drift from an index.
func (s *Server) importedProviderHandles() (map[string]bool, error) {
	agents, err := s.store.ListAgents()
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(agents))
	for _, agent := range agents {
		if agent.ArchivedAt != nil || agent.Persistence == nil {
			continue
		}
		handle := strings.TrimSpace(agent.Persistence.SessionID)
		if handle == "" {
			continue
		}
		provider := agent.Provider
		if secret := agent.Persistence.Provider; strings.TrimSpace(secret) != "" {
			provider = secret
		}
		out[provider+":"+handle] = true
		if normalized := normalizedProviderHandle(handle); normalized != "" {
			out[provider+":"+normalized] = true
		}
		// The native handle records the provider's own id, which is what the picker lists. Both are
		// recorded because a resumed session and an imported one identify the session differently.
		if nh, ok := agent.Persistence.NativeHandle.(string); ok && strings.TrimSpace(nh) != "" {
			nh = strings.TrimSpace(nh)
			out[provider+":"+nh] = true
			if normalized := normalizedProviderHandle(nh); normalized != "" {
				out[provider+":"+normalized] = true
			}
		}
	}
	return out, nil
}

const metadataGenerationPromptPrefix = "Generate metadata for a coding agent based on the user prompt."

func isMetadataGenerationSession(title string, firstPromptPreview *string) bool {
	if firstPromptPreview != nil && strings.HasPrefix(strings.TrimSpace(*firstPromptPreview), metadataGenerationPromptPrefix) {
		return true
	}
	return strings.HasPrefix(strings.TrimSpace(title), metadataGenerationPromptPrefix)
}

func isImportedProviderHandle(imported map[string]bool, provider, handle string) bool {
	if imported[provider+":"+handle] {
		return true
	}
	if normalized := normalizedProviderHandle(handle); normalized != "" {
		return imported[provider+":"+normalized]
	}
	return false
}

func normalizedProviderHandle(handle string) string {
	trimmed := strings.TrimSpace(handle)
	if trimmed == "" {
		return ""
	}
	if !strings.ContainsAny(trimmed, `/\`) {
		return trimmed
	}
	cleaned := filepath.Clean(trimmed)
	if runtime.GOOS == "windows" {
		cleaned = strings.ToLower(cleaned)
	}
	return cleaned
}

// importSessionSearchScanLimit is how far a session search scans before filtering.
//
// Ported from IMPORT_SESSION_SEARCH_SCAN_LIMIT.
const importSessionSearchScanLimit = 500

func providerOrDefault(provider string) string {
	if trimmed := strings.TrimSpace(provider); trimmed != "" {
		return trimmed
	}
	return "pi"
}

// clearTerminalAttention drops a terminal's attention marker and tells every client.
//
// The terminal keeps running and its activity state is untouched: only the "look at me" flag
// clears, which is what the user has just done by focusing the tab.
func (s *Server) clearTerminalAttention(terminalID string) {
	s.mu.Lock()
	slot, ok := s.terminalSlotsByID[terminalID]
	session := s.terminals[slot]
	if !ok || session == nil || session.AttentionReason() == "" {
		s.mu.Unlock()
		return
	}
	session.ClearAttention()
	cwd, workspaceID := session.Cwd, session.WorkspaceID
	s.mu.Unlock()
	s.broadcastTerminalsChanged(cwd, workspaceID)
}

// terminalActivityURL is where a terminal's shell hook posts activity.
//
// The hook reads BYSPACE_TERMINAL_ACTIVITY_URL from its environment, so a terminal started without
// it can never report running or idle — the tab shows idle forever. Loopback only: the report is
// authenticated by a per-terminal token but it is not meant to leave the machine.
func (s *Server) terminalActivityURL() string {
	addr := strings.TrimSpace(s.listenAddr)
	if addr == "" {
		// Nothing was configured, so fall back to the port the dev daemon uses. A hook with no URL
		// at all is the worse outcome: it reports nothing and every tab looks idle.
		addr = ":6777"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return ""
	}
	switch host {
	case "", "0.0.0.0", "::", "[::]":
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/api/terminal-activity"
}

// terminalActivityPayload is the activity triple every terminal listing carries.
//
// The reason is part of the fact, not decoration: "idle" alone cannot say whether an agent just
// finished (worth a badge) or was never running (worth nothing). Leaving it out of the response
// made a polling client see idle with no reason forever.
func terminalActivityPayload(session *terminal.Session, nowMs int64) map[string]any {
	return map[string]any{
		"state":           session.Activity(),
		"attentionReason": nullableReason(session.AttentionReason()),
		"changedAt":       nowMs,
	}
}

// entryErrorMessage turns a filesystem sentinel into the sentence the explorer shows.
//
// The app asserts on the exact wording, and the wording names the entry: a bare "entry already
// exists" leaves the user guessing which of two identically-labelled rows they just collided with.
func entryErrorMessage(err error, name string) string {
	trimmed := strings.TrimSpace(name)
	switch {
	case workspace.ErrEntryExists(err):
		return fmt.Sprintf("%q already exists", trimmed)
	case workspace.ErrEntryMissing(err):
		return "File or folder no longer exists"
	}
	return err.Error()
}
