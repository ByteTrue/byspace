package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"crypto/rand"
	"encoding/hex"
	"github.com/ByteTrue/byspace/internal/agent/pi"
	agentroles "github.com/ByteTrue/byspace/internal/agent/roles"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

type chiefBridge struct {
	srv       *Server
	mu        sync.Mutex
	cfg       chief.Config
	cronStore *chief.CronStore
	cron      *chief.CronScheduler
	heartbeat *chief.HeartbeatScheduler
	dream     *chief.DreamScheduler
	telegram  *chief.TelegramPlatform
	streams   map[string]*chiefTelegramStream
	closed    bool
}

type chiefTelegramStream struct {
	agentID        string
	sessionKey     string
	replyCtx       chief.TelegramReplyContext
	preview        *chief.TelegramPreviewMessage
	stopTyping     func()
	lastUpdate     time.Time
	currentText    string
	finalText      string
	showThinking   bool
	showTools      bool
	sentTools      map[string]bool
	suppressOutput bool
	doneCh         chan string
}

func newChiefBridge(srv *Server) *chiefBridge {
	b := &chiefBridge{
		srv:     srv,
		streams: make(map[string]*chiefTelegramStream),
	}
	return b
}

func (b *chiefBridge) workspaceDir() string {
	if b.srv == nil || b.srv.homeDir == "" {
		return ""
	}
	return filepath.Join(b.srv.homeDir, store.HomeWorkspaceDirName)
}

func (b *chiefBridge) loadConfig() chief.Config {
	var raw map[string]any
	if b.srv != nil && b.srv.store != nil {
		if cfg := b.srv.store.LoadDaemonConfig(); cfg != nil {
			if daemonRaw, ok := cfg["daemon"].(map[string]any); ok && daemonRaw != nil {
				raw, _ = daemonRaw["chief"].(map[string]any)
			}
		}
	}
	return chief.ParseConfigMap(raw)
}

func (b *chiefBridge) Start() {
	if b == nil || b.srv == nil || b.srv.store == nil {
		return
	}
	if os.Getenv("BYSPACE_DISABLE_HOME_WORKSPACE") == "1" {
		return
	}
	wsDir := b.workspaceDir()
	if wsDir != "" {
		if err := chief.EnsureWorkspace(wsDir); err != nil {
			slog.Warn("chief: EnsureWorkspace failed", "err", err)
		}
	}
	b.ApplyConfig()
}

func (b *chiefBridge) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.closed = true
	cs := b.cron
	hs := b.heartbeat
	ds := b.dream
	tg := b.telegram
	b.cron = nil
	b.heartbeat = nil
	b.dream = nil
	b.telegram = nil
	b.mu.Unlock()

	if cs != nil {
		cs.Stop()
	}
	if hs != nil {
		hs.Stop()
	}
	if ds != nil {
		ds.Stop()
	}
	if tg != nil {
		tg.Stop()
	}
}

func (b *chiefBridge) ApplyConfig() {
	if b == nil || b.srv == nil || b.srv.store == nil {
		return
	}
	if os.Getenv("BYSPACE_DISABLE_HOME_WORKSPACE") == "1" {
		return
	}
	cfg := b.loadConfig()
	wsDir := b.workspaceDir()

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	oldCron := b.cron
	oldHB := b.heartbeat
	oldDream := b.dream
	oldTG := b.telegram
	b.cfg = cfg
	b.mu.Unlock()

	if oldCron != nil {
		oldCron.Stop()
	}
	if oldHB != nil {
		oldHB.Stop()
	}
	if oldDream != nil {
		oldDream.Stop()
	}
	if oldTG != nil {
		oldTG.Stop()
	}

	// Update main agent default config if an existing main agent is present
	if mainRec := b.findExistingMainAgent(); mainRec != nil {
		b.syncMainAgentConfig(*mainRec, cfg)
	}

	cronStore, _ := chief.NewCronStore(wsDir)
	cronSched := chief.NewCronScheduler(cronStore, b.runCronJob)
	cronSched.Start()

	hbSched := chief.NewHeartbeatScheduler(wsDir, cfg.Heartbeat, b.runHeartbeatPrompt)
	hbSched.Start()

	dreamSched := chief.NewDreamScheduler(wsDir, cfg.Dream, b.runDreamPrompt)
	dreamSched.Start()

	tgPlatform := chief.NewTelegramPlatform(cfg.Telegram, wsDir, b.handleTelegramMessage, b.handleTelegramPaired)
	if cfg.Telegram.Enabled && strings.TrimSpace(cfg.Telegram.Token) != "" {
		go func() {
			if err := tgPlatform.Start(); err != nil {
				slog.Warn("chief: telegram start failed", "err", err)
			}
			b.broadcastStatusUpdate()
		}()
	}

	b.mu.Lock()
	b.cronStore = cronStore
	b.cron = cronSched
	b.heartbeat = hbSched
	b.dream = dreamSched
	b.telegram = tgPlatform
	b.mu.Unlock()

	b.broadcastStatusUpdate()
}

func (b *chiefBridge) syncMainAgentConfig(rec store.AgentRecord, cfg chief.Config) {
	changed := false
	if cfg.Provider != "" && rec.Provider != cfg.Provider {
		// Only update provider if agent has no active runtime session yet
		b.srv.mu.Lock()
		loaded := b.srv.agents[rec.ID]
		b.srv.mu.Unlock()
		if loaded == nil {
			rec.Provider = cfg.Provider
			changed = true
		}
	}
	if rec.Config == nil {
		rec.Config = &store.AgentConfig{}
	}
	if cfg.Model != "" && (rec.Config.Model == nil || *rec.Config.Model != cfg.Model) {
		m := cfg.Model
		rec.Config.Model = &m
		changed = true
	}
	if cfg.Thinking != "" && (rec.Config.ThinkingOptionID == nil || *rec.Config.ThinkingOptionID != cfg.Thinking) {
		t := cfg.Thinking
		rec.Config.ThinkingOptionID = &t
		changed = true
	}
	if cfg.Mode != "" {
		normMode := strings.TrimSpace(cfg.Mode)
		if rec.Config.ModeID == nil || *rec.Config.ModeID != normMode {
			rec.Config.ModeID = &normMode
			changed = true
		}
	}
	if changed {
		rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		_ = b.srv.store.UpsertAgent(rec)
		b.srv.broadcastAgentUpdate(rec)
	}
}

func (b *chiefBridge) homeWorkspace() (*store.WorkspaceRecord, error) {
	if b.srv == nil || b.srv.store == nil {
		return nil, fmt.Errorf("store unavailable")
	}
	if os.Getenv("BYSPACE_DISABLE_HOME_WORKSPACE") == "1" {
		return nil, nil
	}
	findHome := func() (*store.WorkspaceRecord, error) {
		workspaces, err := b.srv.store.ListWorkspaces()
		if err != nil {
			return nil, err
		}
		for i := range workspaces {
			for _, l := range workspaces[i].Labels {
				if l == store.HomeWorkspaceLabel {
					return &workspaces[i], nil
				}
			}
		}
		return nil, nil
	}
	if ws, err := findHome(); err != nil || ws != nil {
		return ws, err
	}
	if err := b.srv.store.EnsureHomeWorkspace(b.srv.serverID); err != nil {
		return nil, err
	}
	return findHome()
}

func (b *chiefBridge) findExistingMainAgent() *store.AgentRecord {
	ws, err := b.homeWorkspace()
	if err != nil || ws == nil {
		return nil
	}
	agents, err := b.srv.store.ListAgents()
	if err != nil {
		return nil
	}
	for i := range agents {
		a := &agents[i]
		if a.WorkspaceID == ws.WorkspaceID && agentroles.IsChiefMainSession(a.Labels) && a.ArchivedAt == nil {
			return a
		}
	}
	return nil
}

// EnsureMainAgent ensures the permanent, non-closable Chief main session exists in the Home workspace.
func (b *chiefBridge) EnsureMainAgent() (*store.AgentRecord, error) {
	ws, err := b.homeWorkspace()
	if err != nil || ws == nil {
		return nil, fmt.Errorf("home workspace unavailable: %w", err)
	}
	agents, err := b.srv.store.ListAgents()
	if err != nil {
		return nil, err
	}
	for i := range agents {
		a := &agents[i]
		if a.WorkspaceID == ws.WorkspaceID && agentroles.IsChiefMainSession(a.Labels) {
			if a.ArchivedAt != nil {
				a.ArchivedAt = nil
				a.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
				_ = b.srv.store.UpsertAgent(*a)
			}
			return a, nil
		}
	}
	// Check if there is an existing unarchived root Chief agent in the Home workspace we can promote
	for i := range agents {
		a := &agents[i]
		if a.WorkspaceID == ws.WorkspaceID && a.ArchivedAt == nil && a.ParentAgentID == nil {
			if a.Labels == nil {
				a.Labels = map[string]string{}
			}
			a.Labels[agentroles.RoleLabel] = "chief"
			a.Labels[agentroles.ChiefMainSessionLabel] = "true"
			if a.Labels[agentroles.ChiefSessionKeyLabel] == "" {
				a.Labels[agentroles.ChiefSessionKeyLabel] = "main"
			}
			if a.Title == nil || strings.TrimSpace(*a.Title) == "" {
				title := "Chief"
				a.Title = &title
			}
			a.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
			_ = b.srv.store.UpsertAgent(*a)
			return a, nil
		}
	}

	rec := b.buildChiefAgentRecord(ws, "Chief", map[string]string{
		agentroles.RoleLabel:             "chief",
		agentroles.ChiefMainSessionLabel: "true",
		agentroles.ChiefSessionKeyLabel:  "main",
	})
	if err := b.srv.store.UpsertAgent(rec); err != nil {
		return nil, err
	}
	b.srv.broadcastAgentUpdate(rec)
	return &rec, nil
}

func (b *chiefBridge) buildChiefAgentRecord(ws *store.WorkspaceRecord, title string, labels map[string]string) store.AgentRecord {
	cfg := b.loadConfig()
	provider := cfg.Provider
	if provider != "pi" && provider != "opencode" {
		provider = "pi"
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	normMode := strings.TrimSpace(cfg.Mode)
	roleName := "chief"
	agentCfg := &store.AgentConfig{
		Role: &roleName,
	}
	if normMode != "" {
		agentCfg.ModeID = &normMode
	}
	if cfg.Model != "" {
		m := cfg.Model
		agentCfg.Model = &m
	}
	if cfg.Thinking != "" {
		t := cfg.Thinking
		agentCfg.ThinkingOptionID = &t
	}
	return store.AgentRecord{
		ID:             newChiefUUID(),
		Provider:       provider,
		Cwd:            ws.Cwd,
		WorkspaceID:    ws.WorkspaceID,
		Title:          &title,
		CreatedAt:      now,
		UpdatedAt:      now,
		LastActivityAt: now,
		LastStatus:     "idle",
		Labels:         labels,
		Config:         agentCfg,
	}
}

func (b *chiefBridge) loadMainSession() (*managedPi, error) {
	rec, err := b.EnsureMainAgent()
	if err != nil || rec == nil {
		return nil, fmt.Errorf("chief main agent unavailable: %w", err)
	}
	mp, err := b.srv.ensureAgentLoaded(rec.ID)
	if err != nil || mp == nil || mp.session == nil {
		return nil, fmt.Errorf("chief main session load failed: %w", err)
	}
	return mp, nil
}

func (b *chiefBridge) OnWebPromptSubmitted(rec store.AgentRecord, text string) {
	if b == nil || rec.Labels == nil || rec.Labels[agentroles.RoleLabel] != "chief" {
		return
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return
	}
	sessionKey := rec.Labels[agentroles.ChiefSessionKeyLabel]
	if sessionKey == "" {
		sessionKey = "main"
	}
	_ = chief.AppendMemoryJournal(b.workspaceDir(), sessionKey, "user", trimmed)

	b.mu.Lock()
	cfg := b.cfg
	tg := b.telegram
	if tg == nil || !cfg.Telegram.Enabled {
		b.mu.Unlock()
		return
	}
	sk := sessionKey
	if sk == "" || sk == "main" {
		sk = cfg.Telegram.DefaultSessionKey
		if sk == "" && cfg.Telegram.DefaultChatID != 0 {
			sk = chief.MakeTelegramSessionKey(cfg.Telegram.DefaultChatID, 0)
		}
	}
	rc, err := chief.ReconstructTelegramReplyCtx(sk)
	if err != nil {
		b.mu.Unlock()
		return
	}
	stopTyping := tg.StartTyping(context.Background(), rc)
	b.streams[rec.ID] = &chiefTelegramStream{
		agentID:      rec.ID,
		sessionKey:   sk,
		replyCtx:     rc,
		stopTyping:   stopTyping,
		showThinking: cfg.Telegram.ShowThinking,
		showTools:    cfg.Telegram.ShowTools,
		sentTools:    make(map[string]bool),
	}
	b.mu.Unlock()

	_ = tg.Send(context.Background(), rc, "💻 **Web UI:**\n"+trimmed)
}

func (b *chiefBridge) listChiefAgents() []store.AgentRecord {
	ws, err := b.homeWorkspace()
	if err != nil || ws == nil {
		return nil
	}
	agents, err := b.srv.store.ListAgents()
	if err != nil {
		return nil
	}
	var out []store.AgentRecord
	for _, a := range agents {
		if a.WorkspaceID == ws.WorkspaceID && a.ArchivedAt == nil {
			out = append(out, a)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		iMain := agentroles.IsChiefMainSession(out[i].Labels)
		jMain := agentroles.IsChiefMainSession(out[j].Labels)
		if iMain != jMain {
			return iMain
		}
		return out[i].CreatedAt < out[j].CreatedAt
	})
	return out
}

func (b *chiefBridge) activeAgentForSessionKey(sessionKey string) (*store.AgentRecord, error) {
	agents := b.listChiefAgents()
	if sessionKey != "" {
		for i := range agents {
			if agents[i].Labels != nil && agents[i].Labels[agentroles.ChiefSessionKeyLabel] == sessionKey {
				return &agents[i], nil
			}
		}
	}
	mainRec, err := b.EnsureMainAgent()
	if err != nil {
		return nil, err
	}
	if sessionKey != "" {
		if mainRec.Labels == nil {
			mainRec.Labels = map[string]string{}
		}
		mainRec.Labels[agentroles.ChiefSessionKeyLabel] = sessionKey
		_ = b.srv.store.UpsertAgent(*mainRec)
	}
	return mainRec, nil
}

func (b *chiefBridge) createSideAgent(sessionKey, title string) (*store.AgentRecord, error) {
	ws, err := b.homeWorkspace()
	if err != nil || ws == nil {
		return nil, fmt.Errorf("home workspace unavailable")
	}
	// Detach sessionKey from previous agent in home workspace
	for _, a := range b.listChiefAgents() {
		if a.Labels != nil && a.Labels[agentroles.ChiefSessionKeyLabel] == sessionKey {
			if agentroles.IsChiefMainSession(a.Labels) {
				a.Labels[agentroles.ChiefSessionKeyLabel] = "main"
			} else {
				delete(a.Labels, agentroles.ChiefSessionKeyLabel)
			}
			_ = b.srv.store.UpsertAgent(a)
			b.srv.broadcastAgentUpdate(a)
		}
	}

	if strings.TrimSpace(title) == "" {
		title = "Side Session " + time.Now().Format("15:04")
	}
	rec := b.buildChiefAgentRecord(ws, title, map[string]string{
		agentroles.RoleLabel:            "chief",
		agentroles.ChiefSessionKeyLabel: sessionKey,
	})
	if err := b.srv.store.UpsertAgent(rec); err != nil {
		return nil, err
	}
	b.srv.broadcastAgentUpdate(rec)
	return &rec, nil
}

func (b *chiefBridge) switchSessionKeyToAgent(sessionKey, targetAgentID string) (*store.AgentRecord, error) {
	agents := b.listChiefAgents()
	var target *store.AgentRecord
	for i := range agents {
		if agents[i].ID == targetAgentID || strings.HasPrefix(agents[i].ID, targetAgentID) {
			target = &agents[i]
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("session not found: %s", targetAgentID)
	}
	for _, a := range agents {
		if a.Labels != nil && a.Labels[agentroles.ChiefSessionKeyLabel] == sessionKey && a.ID != target.ID {
			if agentroles.IsChiefMainSession(a.Labels) {
				a.Labels[agentroles.ChiefSessionKeyLabel] = "main"
			} else {
				delete(a.Labels, agentroles.ChiefSessionKeyLabel)
			}
			_ = b.srv.store.UpsertAgent(a)
			b.srv.broadcastAgentUpdate(a)
		}
	}
	if target.Labels == nil {
		target.Labels = map[string]string{}
	}
	target.Labels[agentroles.ChiefSessionKeyLabel] = sessionKey
	_ = b.srv.store.UpsertAgent(*target)
	b.srv.broadcastAgentUpdate(*target)
	return target, nil
}

func (b *chiefBridge) handleTelegramPaired(userID string, chatID int64, sessionKey string, userName string) {
	slog.Info("chief: telegram paired", "user_id", userID, "chat_id", chatID, "session_key", sessionKey)
	cfg := b.loadConfig()
	newAllow := chief.MergeAllowedUser(cfg.Telegram.AllowFrom, userID)
	_ = b.srv.store.SaveDaemonConfig(map[string]any{
		"chief": map[string]any{
			"telegram": map[string]any{
				"allowFrom":         newAllow,
				"defaultChatId":     chatID,
				"defaultSessionKey": sessionKey,
			},
		},
	})
	b.mu.Lock()
	b.cfg.Telegram.AllowFrom = newAllow
	b.cfg.Telegram.DefaultChatID = chatID
	b.cfg.Telegram.DefaultSessionKey = sessionKey
	b.mu.Unlock()
	b.broadcastStatusUpdate()
}

func (b *chiefBridge) OnAgentStreamItem(rec store.AgentRecord, item sdk.TimelineItem) {
	b.mu.Lock()
	st := b.streams[rec.ID]
	tg := b.telegram
	b.mu.Unlock()
	if st == nil || tg == nil || st.suppressOutput {
		return
	}
	switch item.Type {
	case "assistant_message":
		if strings.TrimSpace(item.Text) != "" {
			st.currentText = item.Text
			st.finalText = item.Text
			b.flushTelegramPreview(tg, st, "💭 "+item.Text, false)
		}
	case "reasoning":
		if st.showThinking && strings.TrimSpace(item.Text) != "" {
			preview := item.Text
			if len([]rune(preview)) > 500 {
				preview = string([]rune(preview)[:500]) + "..."
			}
			b.flushTelegramPreview(tg, st, "🧠 *Thinking...*\n"+preview, false)
		}
	case "tool_call":
		if st.showTools && item.Name != "" {
			key := item.CallID
			if key == "" {
				key = item.Name
			}
			if !st.sentTools[key] {
				st.sentTools[key] = true
				_ = tg.Send(context.Background(), st.replyCtx, fmt.Sprintf("🔧 **Tool**: `%s`", item.Name))
			}
		}
	}
}

func (b *chiefBridge) flushTelegramPreview(tg *chief.TelegramPlatform, st *chiefTelegramStream, content string, force bool) {
	if !force && time.Since(st.lastUpdate) < 1200*time.Millisecond {
		return
	}
	st.lastUpdate = time.Now()
	ctx := context.Background()
	if st.preview == nil {
		if pm, err := tg.SendPreviewStart(ctx, st.replyCtx, content); err == nil {
			st.preview = pm
		}
	} else {
		_ = tg.UpdateMessage(ctx, st.preview, content)
	}
}

func (b *chiefBridge) OnAgentTurnCompleted(rec store.AgentRecord, finalText string) {
	if rec.Labels != nil && rec.Labels[agentroles.RoleLabel] == "chief" && strings.TrimSpace(finalText) != "" && strings.TrimSpace(finalText) != "HEARTBEAT_OK" {
		sessionKey := rec.Labels[agentroles.ChiefSessionKeyLabel]
		if sessionKey == "" {
			sessionKey = "main"
		}
		_ = chief.AppendMemoryJournal(b.workspaceDir(), sessionKey, "assistant", finalText)
	}
	b.mu.Lock()
	st := b.streams[rec.ID]
	delete(b.streams, rec.ID)
	tg := b.telegram
	b.mu.Unlock()
	if st == nil {
		return
	}
	if st.stopTyping != nil {
		st.stopTyping()
	}
	if finalText == "" {
		finalText = st.finalText
	}
	if st.doneCh != nil {
		select {
		case st.doneCh <- finalText:
		default:
		}
	}
	if st.suppressOutput && strings.TrimSpace(finalText) == "HEARTBEAT_OK" {
		return
	}
	if tg != nil && strings.TrimSpace(finalText) != "" {
		ctx := context.Background()
		if st.preview != nil && len([]rune(finalText)) <= 4000 {
			_ = tg.UpdateMessage(ctx, st.preview, finalText)
		} else {
			_ = tg.Reply(ctx, st.replyCtx, finalText)
		}
	}
}

func (b *chiefBridge) OnAgentTurnFailed(rec store.AgentRecord, errMsg string) {
	b.mu.Lock()
	st := b.streams[rec.ID]
	delete(b.streams, rec.ID)
	tg := b.telegram
	b.mu.Unlock()
	if st == nil {
		return
	}
	if st.stopTyping != nil {
		st.stopTyping()
	}
	if st.doneCh != nil {
		select {
		case st.doneCh <- "":
		default:
		}
	}
	if tg != nil && errMsg != "" {
		_ = tg.Reply(context.Background(), st.replyCtx, "❌ Error: "+errMsg)
	}
}

func (b *chiefBridge) OnAgentTurnCanceled(rec store.AgentRecord) {
	b.mu.Lock()
	st := b.streams[rec.ID]
	delete(b.streams, rec.ID)
	b.mu.Unlock()
	if st == nil {
		return
	}
	if st.stopTyping != nil {
		st.stopTyping()
	}
	if st.doneCh != nil {
		select {
		case st.doneCh <- "":
		default:
		}
	}
}

func (b *chiefBridge) handleTelegramMessage(p *chief.TelegramPlatform, msg *chief.TelegramMessage) {
	text := strings.TrimSpace(msg.Content)
	if strings.HasPrefix(text, "/") && len(msg.Images) == 0 && len(msg.Files) == 0 {
		if b.handleTelegramCommand(p, msg, text) {
			return
		}
	}

	rec, err := b.activeAgentForSessionKey(msg.SessionKey)
	if err != nil || rec == nil {
		_ = p.Reply(context.Background(), msg.ReplyCtx, "❌ Failed to resolve Chief session: "+err.Error())
		return
	}

	mp, err := b.srv.ensureAgentLoaded(rec.ID)
	if err != nil || mp == nil || mp.session == nil {
		_ = p.Reply(context.Background(), msg.ReplyCtx, "❌ Failed to load Chief session: "+err.Error())
		return
	}

	// Prepare attachments & images
	var images []pi.ImageContent
	for _, img := range msg.Images {
		if len(img.Data) == 0 {
			continue
		}
		images = append(images, pi.ImageContent{
			Type:     "image",
			Data:     base64.StdEncoding.EncodeToString(img.Data),
			MimeType: img.MimeType,
		})
	}
	promptText := text
	if len(msg.Files) > 0 {
		attachDir := filepath.Join(b.workspaceDir(), ".attachments")
		_ = os.MkdirAll(attachDir, 0o755)
		var saved []string
		for _, f := range msg.Files {
			name := filepath.Base(f.FileName)
			if name == "" || name == "." {
				name = fmt.Sprintf("file_%d", time.Now().UnixNano())
			}
			dst := filepath.Join(attachDir, name)
			if err := os.WriteFile(dst, f.Data, 0o644); err == nil {
				saved = append(saved, dst)
			}
		}
		if len(saved) > 0 {
			promptText += "\n\n[Attached files saved to workspace: " + strings.Join(saved, ", ") + "]"
		}
	}
	if strings.TrimSpace(promptText) == "" && len(images) > 0 {
		promptText = "Please inspect the attached image(s)."
	}

	_ = chief.AppendMemoryJournal(b.workspaceDir(), msg.SessionKey, "user", promptText)

	ctx := context.Background()
	stopTyping := p.StartTyping(ctx, msg.ReplyCtx)
	b.mu.Lock()
	cfg := b.cfg
	b.streams[rec.ID] = &chiefTelegramStream{
		agentID:      rec.ID,
		sessionKey:   msg.SessionKey,
		replyCtx:     msg.ReplyCtx,
		stopTyping:   stopTyping,
		showThinking: cfg.Telegram.ShowThinking,
		showTools:    cfg.Telegram.ShowTools,
		sentTools:    make(map[string]bool),
	}
	b.mu.Unlock()

	stampedAt := time.Now().UTC().Format(time.RFC3339Nano)
	b.srv.mu.Lock()
	mp.record.UpdatedAt = stampedAt
	mp.record.LastUserMessageAt = &stampedAt
	b.srv.mu.Unlock()
	_ = b.srv.store.UpsertAgent(mp.record)

	clientMsgID := newMessageID()
	mp.session.SetNextClientMessageID(clientMsgID)
	if turnID, _ := mp.session.ActiveTurn(); turnID != "" {
		_ = mp.session.Abort(ctx)
		waitCtx, waitCancel := context.WithTimeout(ctx, 5*time.Second)
		_ = mp.session.WaitForFinish(waitCtx)
		waitCancel()
	}
	if err := mp.session.Prompt(ctx, promptText, images); err != nil {
		b.mu.Lock()
		delete(b.streams, rec.ID)
		b.mu.Unlock()
		stopTyping()
		_ = p.Reply(ctx, msg.ReplyCtx, "❌ Prompt failed: "+err.Error())
		return
	}
	b.srv.appendSubmittedPromptRow(mp.record, mp.session, clientMsgID, promptText)
}

func (b *chiefBridge) handleTelegramCommand(p *chief.TelegramPlatform, msg *chief.TelegramMessage, text string) bool {
	ctx := context.Background()
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return false
	}
	cmd := strings.ToLower(fields[0])
	if idx := strings.Index(cmd, "@"); idx != -1 {
		cmd = cmd[:idx]
	}
	args := fields[1:]
	rawArgs := strings.TrimSpace(strings.TrimPrefix(text, fields[0]))

	switch cmd {
	case "/start", "/help":
		helpText := "🤖 **ByChief Gateway (BySpace Chief)**\n\n" +
			"**核心控制：**\n" +
			"• `/status` — 查看当前状态与快捷控制面板\n" +
			"• `/agent [pi|opencode]` — 查看或切换底层 Harness\n" +
			"• `/model [provider/model]` — 查看或切换模型\n" +
			"• `/reasoning [level]` — 切换思考强度 (off/minimal/low/medium/high/xhigh)\n" +
			"• `/skills` — 列出所有可用 Skills\n" +
			"• `/stop` — 停止当前正在生成的回复\n\n" +
			"**会话管理（常驻主会话 + 临时支线）：**\n" +
			"• `/main` — 回到**常驻主会话**（永不丢失长期上下文）\n" +
			"• `/new [标题]` — 开启一个**临时支线会话**处理独立任务\n" +
			"• `/list` — 查看所有会话\n" +
			"• `/switch <id>` — 切换到指定会话\n" +
			"• `/archive [all|side|<id>]` — 归档支线会话\n" +
			"• `/reload` — 重载 SOUL.md / USER.md / MEMORY.md 到 AGENTS.md\n\n" +
			"**主动性与记忆：**\n" +
			"• `/cron` — 查看定时任务\n" +
			"• `/heartbeat [run|pause|resume]` — 查看或立即触发 Heartbeat\n" +
			"• `/dream [run]` — 查看或立即触发 Dream 长期记忆整理\n" +
			"• `/memory` — 查看长期记忆 `MEMORY.md`"
		_ = p.Reply(ctx, msg.ReplyCtx, helpText)
		return true

	case "/status":
		rec, _ := b.activeAgentForSessionKey(msg.SessionKey)
		b.mu.Lock()
		cfg := b.cfg
		hb := b.heartbeat
		ds := b.dream
		b.mu.Unlock()
		roleTag := "🌿 临时支线会话"
		sessID := "none"
		provider := cfg.Provider
		model := cfg.Model
		thinking := cfg.Thinking
		if rec != nil {
			sessID = rec.ID
			provider = rec.Provider
			if agentroles.IsChiefMainSession(rec.Labels) {
				roleTag = "🏠 常驻主会话 (Main)"
			}
			if rec.Config != nil {
				if rec.Config.Model != nil && *rec.Config.Model != "" {
					model = *rec.Config.Model
				}
				if rec.Config.ThinkingOptionID != nil && *rec.Config.ThinkingOptionID != "" {
					thinking = *rec.Config.ThinkingOptionID
				}
			}
		}
		if model == "" {
			model = "(default)"
		}
		if thinking == "" {
			thinking = "(default)"
		}
		hbLine := "disabled"
		if hb != nil {
			hbLine = hb.StatusText()
		}
		dreamLine := "disabled"
		if ds != nil {
			dreamLine = ds.StatusText()
		}
		statusText := fmt.Sprintf("📊 **Chief Status**\n• Harness: `%s`\n• Model: `%s`\n• Thinking: `%s`\n• Workspace: `%s`\n• Session Role: %s\n• Active Session: `%s`\n\n%s\n\n%s",
			provider, model, thinking, b.workspaceDir(), roleTag, sessID, hbLine, dreamLine)
		buttons := [][]chief.ButtonOption{
			{
				{Text: "🏠 常驻主会话", Data: "cmd:/main"},
				{Text: "🌿 新建支线", Data: "cmd:/new"},
				{Text: "📋 会话列表", Data: "cmd:/list"},
			},
			{
				{Text: "🤖 切换 Agent", Data: "cmd:/agent"},
				{Text: "🧠 思考强度", Data: "cmd:/reasoning"},
				{Text: "🌙 立即 Dream", Data: "cmd:/dream run"},
			},
		}
		_ = p.SendWithButtons(ctx, msg.ReplyCtx, statusText, buttons)
		return true

	case "/main":
		mainRec, err := b.EnsureMainAgent()
		if err != nil || mainRec == nil {
			_ = p.Reply(ctx, msg.ReplyCtx, "❌ Failed to switch to main session: "+err.Error())
			return true
		}
		_, _ = b.switchSessionKeyToAgent(msg.SessionKey, mainRec.ID)
		_ = p.Reply(ctx, msg.ReplyCtx, fmt.Sprintf("🏠 已回到 **常驻主会话** (`%s`).", mainRec.ID))
		return true

	case "/new":
		sideRec, err := b.createSideAgent(msg.SessionKey, rawArgs)
		if err != nil || sideRec == nil {
			_ = p.Reply(ctx, msg.ReplyCtx, "❌ Failed to create side session: "+err.Error())
			return true
		}
		_ = p.Reply(ctx, msg.ReplyCtx, fmt.Sprintf("🌿 已开启新的**临时支线会话** (`%s`)。\n处理完独立任务后可随时发送 `/main` 回到常驻主会话。", sideRec.ID))
		return true

	case "/list", "/sessions":
		agents := b.listChiefAgents()
		if len(agents) == 0 {
			_ = p.Reply(ctx, msg.ReplyCtx, "No active Chief sessions.")
			return true
		}
		var sb strings.Builder
		sb.WriteString("📋 **Chief Sessions:**\n")
		var buttons [][]chief.ButtonOption
		for i, a := range agents {
			tag := "🌿"
			if agentroles.IsChiefMainSession(a.Labels) {
				tag = "🏠 [主会话]"
			}
			activeMark := ""
			if a.Labels != nil && a.Labels[agentroles.ChiefSessionKeyLabel] == msg.SessionKey {
				activeMark = " 👈 *(当前)*"
			}
			title := a.ID
			if a.Title != nil && *a.Title != "" {
				title = *a.Title
			}
			sb.WriteString(fmt.Sprintf("%d. %s `%s` — %s%s\n", i+1, tag, a.ID[:8], title, activeMark))
			buttons = append(buttons, []chief.ButtonOption{
				{Text: fmt.Sprintf("切换: %s (%s)", title, a.ID[:6]), Data: "cmd:/switch " + a.ID},
			})
		}
		buttons = append(buttons, []chief.ButtonOption{
			{Text: "🧹 归档全部支线会话", Data: "cmd:/archive side"},
		})
		_ = p.SendWithButtons(ctx, msg.ReplyCtx, sb.String(), buttons)
		return true

	case "/switch":
		if len(args) == 0 {
			_ = p.Reply(ctx, msg.ReplyCtx, "Usage: `/switch <session_id>`")
			return true
		}
		target, err := b.switchSessionKeyToAgent(msg.SessionKey, args[0])
		if err != nil {
			_ = p.Reply(ctx, msg.ReplyCtx, "❌ "+err.Error())
			return true
		}
		_ = p.Reply(ctx, msg.ReplyCtx, fmt.Sprintf("✅ Switched to session `%s`.", target.ID))
		return true

	case "/archive":
		targetArg := "side"
		if len(args) > 0 {
			targetArg = args[0]
		}
		agents := b.listChiefAgents()
		now := time.Now().UTC().Format(time.RFC3339Nano)
		count := 0
		for _, a := range agents {
			if agentroles.IsChiefMainSession(a.Labels) {
				continue
			}
			if targetArg == "all" || targetArg == "side" || strings.HasPrefix(a.ID, targetArg) {
				archived := store.BuildArchivedAgentRecord(a, now)
				_ = b.srv.store.UpsertAgent(archived)
				b.srv.broadcastAgentUpdate(archived)
				b.srv.broadcastSessionMsg("agent_archived", map[string]any{"agentId": a.ID, "archivedAt": now})
				count++
			}
		}
		if mainRec, err := b.EnsureMainAgent(); err == nil && mainRec != nil {
			_, _ = b.switchSessionKeyToAgent(msg.SessionKey, mainRec.ID)
		}
		_ = p.Reply(ctx, msg.ReplyCtx, fmt.Sprintf("🧹 Archived %d side session(s) and returned to Main session.", count))
		return true

	case "/stop":
		rec, _ := b.activeAgentForSessionKey(msg.SessionKey)
		if rec != nil {
			b.srv.mu.Lock()
			mp := b.srv.agents[rec.ID]
			b.srv.mu.Unlock()
			if mp != nil && mp.session != nil {
				_ = mp.session.Abort(ctx)
				_ = p.Reply(ctx, msg.ReplyCtx, "🛑 Stopped active turn.")
				return true
			}
		}
		_ = p.Reply(ctx, msg.ReplyCtx, "No active turn running.")
		return true

	case "/agent":
		if len(args) == 0 {
			buttons := [][]chief.ButtonOption{{
				{Text: "🥧 pi", Data: "cmd:/agent pi"},
				{Text: "⚡ opencode", Data: "cmd:/agent opencode"},
			}}
			_ = p.SendWithButtons(ctx, msg.ReplyCtx, fmt.Sprintf("Current default harness: `%s`. Choose one:", b.loadConfig().Provider), buttons)
			return true
		}
		pName := strings.ToLower(strings.TrimSpace(args[0]))
		if pName != "pi" && pName != "opencode" {
			_ = p.Reply(ctx, msg.ReplyCtx, "Supported harnesses: `pi`, `opencode`")
			return true
		}
		b.updateChiefConfigField("provider", pName)
		if rec, _ := b.activeAgentForSessionKey(msg.SessionKey); rec != nil && rec.Provider != pName {
			rec.Provider = pName
			rec.Persistence = nil
			rec.RuntimeInfo = nil
			_ = b.srv.store.UpsertAgent(*rec)
			b.srv.mu.Lock()
			if mp := b.srv.agents[rec.ID]; mp != nil {
				if mp.session != nil {
					_ = mp.session.Close()
				}
				delete(b.srv.agents, rec.ID)
			}
			b.srv.mu.Unlock()
			b.srv.broadcastAgentUpdate(*rec)
		}
		_ = p.Reply(ctx, msg.ReplyCtx, fmt.Sprintf("✅ Default Chief harness set to `%s`.", pName))
		return true

	case "/model":
		if len(args) == 0 {
			_ = p.Reply(ctx, msg.ReplyCtx, fmt.Sprintf("Current model: `%s`\nUsage: `/model <provider/model>`", b.loadConfig().Model))
			return true
		}
		mName := strings.TrimSpace(rawArgs)
		b.updateChiefConfigField("model", mName)
		if rec, _ := b.activeAgentForSessionKey(msg.SessionKey); rec != nil {
			if rec.Config == nil {
				rec.Config = &store.AgentConfig{}
			}
			rec.Config.Model = &mName
			_ = b.srv.store.UpsertAgent(*rec)
			b.srv.broadcastAgentUpdate(*rec)
		}
		_ = p.Reply(ctx, msg.ReplyCtx, fmt.Sprintf("✅ Model updated to `%s`.", mName))
		return true

	case "/reasoning", "/thinking":
		if len(args) == 0 {
			buttons := [][]chief.ButtonOption{
				{{Text: "off", Data: "cmd:/reasoning off"}, {Text: "minimal", Data: "cmd:/reasoning minimal"}, {Text: "low", Data: "cmd:/reasoning low"}},
				{{Text: "medium", Data: "cmd:/reasoning medium"}, {Text: "high", Data: "cmd:/reasoning high"}, {Text: "xhigh", Data: "cmd:/reasoning xhigh"}},
			}
			_ = p.SendWithButtons(ctx, msg.ReplyCtx, fmt.Sprintf("Current thinking level: `%s`", b.loadConfig().Thinking), buttons)
			return true
		}
		level := strings.ToLower(strings.TrimSpace(args[0]))
		b.updateChiefConfigField("thinking", level)
		if rec, _ := b.activeAgentForSessionKey(msg.SessionKey); rec != nil {
			if rec.Config == nil {
				rec.Config = &store.AgentConfig{}
			}
			rec.Config.ThinkingOptionID = &level
			_ = b.srv.store.UpsertAgent(*rec)
			b.srv.broadcastAgentUpdate(*rec)
		}
		_ = p.Reply(ctx, msg.ReplyCtx, fmt.Sprintf("✅ Thinking level updated to `%s`.", level))
		return true

	case "/skills":
		skills := chief.DiscoverWorkspaceSkills(b.workspaceDir())
		if len(skills) == 0 {
			_ = p.Reply(ctx, msg.ReplyCtx, "No skills found in workspace.")
			return true
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("🧩 **Workspace Skills (%d):**\n", len(skills)))
		for _, sk := range skills {
			sb.WriteString(fmt.Sprintf("• `%s` — %s\n", sk.Name, sk.Description))
		}
		_ = p.Reply(ctx, msg.ReplyCtx, sb.String())
		return true

	case "/reload":
		_ = chief.SyncWorkspaceContext(b.workspaceDir())
		_ = p.Reply(ctx, msg.ReplyCtx, "🔄 Reloaded `SOUL.md`, `USER.md`, and `memory/MEMORY.md` into `AGENTS.md`.")
		return true

	case "/memory":
		memPath := filepath.Join(b.workspaceDir(), "memory", "MEMORY.md")
		data, err := os.ReadFile(memPath)
		if err != nil || strings.TrimSpace(string(data)) == "" {
			_ = p.Reply(ctx, msg.ReplyCtx, "🧠 `memory/MEMORY.md` is currently empty.")
			return true
		}
		_ = p.Reply(ctx, msg.ReplyCtx, "🧠 **Long-Term Memory (`memory/MEMORY.md`)**:\n\n"+string(data))
		return true

	case "/heartbeat":
		b.mu.Lock()
		hb := b.heartbeat
		b.mu.Unlock()
		if hb == nil {
			_ = p.Reply(ctx, msg.ReplyCtx, "Heartbeat scheduler is not initialized.")
			return true
		}
		if len(args) == 0 || args[0] == "status" {
			_ = p.Reply(ctx, msg.ReplyCtx, "💓 "+hb.StatusText())
			return true
		}
		switch args[0] {
		case "run":
			_ = p.Reply(ctx, msg.ReplyCtx, "💓 Triggering heartbeat check now...")
			go func() { _ = hb.Trigger(true) }()
		case "pause":
			hb.Pause()
			_ = p.Reply(ctx, msg.ReplyCtx, "⏸️ Heartbeat paused.")
		case "resume":
			hb.Resume()
			_ = p.Reply(ctx, msg.ReplyCtx, "▶️ Heartbeat resumed.")
		}
		return true

	case "/dream":
		b.mu.Lock()
		ds := b.dream
		b.mu.Unlock()
		if ds == nil {
			_ = p.Reply(ctx, msg.ReplyCtx, "Dream scheduler is not initialized.")
			return true
		}
		if len(args) > 0 && args[0] == "run" {
			_ = p.Reply(ctx, msg.ReplyCtx, "🌙 Starting Dream memory consolidation...")
			go func() {
				out, err := ds.Run(true)
				if err != nil {
					_ = p.Reply(ctx, msg.ReplyCtx, "❌ Dream error: "+err.Error())
				} else {
					_ = p.Reply(ctx, msg.ReplyCtx, "🌙 **Dream Result:**\n"+out)
				}
			}()
			return true
		}
		_ = p.Reply(ctx, msg.ReplyCtx, "🌙 "+ds.StatusText())
		return true

	case "/cron":
		b.mu.Lock()
		cs := b.cronStore
		b.mu.Unlock()
		if cs == nil {
			_ = p.Reply(ctx, msg.ReplyCtx, "Cron store unavailable.")
			return true
		}
		jobs := cs.List()
		if len(jobs) == 0 {
			_ = p.Reply(ctx, msg.ReplyCtx, "⏰ No scheduled cron jobs.")
			return true
		}
		var sb strings.Builder
		sb.WriteString("⏰ **Scheduled Jobs:**\n")
		for _, j := range jobs {
			spec := j.CronExpr
			if spec == "" {
				spec = "at " + j.RunAt
			}
			sb.WriteString(fmt.Sprintf("• `%s` [%s] enabled=%v mute=%v — %s\n", j.ID, spec, j.Enabled, j.Mute, j.Prompt))
		}
		_ = p.Reply(ctx, msg.ReplyCtx, sb.String())
		return true
	}
	return false
}

func (b *chiefBridge) updateChiefConfigField(key string, value any) {
	_ = b.srv.store.SaveDaemonConfig(map[string]any{
		"chief": map[string]any{
			key: value,
		},
	})
	b.mu.Lock()
	b.cfg = b.loadConfig()
	b.mu.Unlock()
	b.broadcastStatusUpdate()
}

func (b *chiefBridge) runCronJob(job *chief.CronJob) error {
	mp, err := b.loadMainSession()
	if err != nil {
		return err
	}
	preamble := chief.MustReadEmbeddedTemplate("agent/cron_reminder.md")
	prompt := strings.TrimSpace(preamble) + "\n\nScheduled Task (" + job.Description + "):\n" + job.Prompt
	return b.promptMainSession(mp, prompt, job.Mute)
}

func (b *chiefBridge) runHeartbeatPrompt(prompt string) error {
	mp, err := b.loadMainSession()
	if err != nil {
		return err
	}
	return b.promptMainSession(mp, prompt, false)
}

func (b *chiefBridge) runDreamPrompt(prompt string) (string, error) {
	mp, err := b.loadMainSession()
	if err != nil {
		return "", err
	}
	rec := mp.record
	doneCh := make(chan string, 1)
	b.mu.Lock()
	b.streams[rec.ID] = &chiefTelegramStream{
		agentID:        rec.ID,
		suppressOutput: true,
		doneCh:         doneCh,
		sentTools:      make(map[string]bool),
	}
	b.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	clientMsgID := newMessageID()
	mp.session.SetNextClientMessageID(clientMsgID)
	if err := mp.session.Prompt(ctx, prompt, nil); err != nil {
		b.mu.Lock()
		delete(b.streams, rec.ID)
		b.mu.Unlock()
		return "", err
	}
	b.srv.appendSubmittedPromptRow(mp.record, mp.session, clientMsgID, prompt)
	select {
	case out := <-doneCh:
		return out, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (b *chiefBridge) promptMainSession(mp *managedPi, prompt string, muteTelegram bool) error {
	ctx := context.Background()
	rec := mp.record
	b.mu.Lock()
	cfg := b.cfg
	tg := b.telegram
	if !muteTelegram && tg != nil && cfg.Telegram.Enabled {
		sk := cfg.Telegram.DefaultSessionKey
		if sk == "" && cfg.Telegram.DefaultChatID != 0 {
			sk = chief.MakeTelegramSessionKey(cfg.Telegram.DefaultChatID, 0)
		}
		if rc, err := chief.ReconstructTelegramReplyCtx(sk); err == nil {
			b.streams[rec.ID] = &chiefTelegramStream{
				agentID:        rec.ID,
				sessionKey:     sk,
				replyCtx:       rc,
				suppressOutput: true, // suppress HEARTBEAT_OK, send real reply on completion
				sentTools:      make(map[string]bool),
			}
		}
	}
	b.mu.Unlock()

	clientMsgID := newMessageID()
	mp.session.SetNextClientMessageID(clientMsgID)
	if err := mp.session.Prompt(ctx, prompt, nil); err != nil {
		b.mu.Lock()
		delete(b.streams, rec.ID)
		b.mu.Unlock()
		return err
	}
	b.srv.appendSubmittedPromptRow(mp.record, mp.session, clientMsgID, prompt)
	return nil
}

func (b *chiefBridge) StatusPayload(ensureMain bool) map[string]any {
	cfg := b.loadConfig()
	var mainAgentID any
	if ensureMain {
		if mainRec, err := b.EnsureMainAgent(); err == nil && mainRec != nil {
			mainAgentID = mainRec.ID
		}
	} else if mainRec := b.findExistingMainAgent(); mainRec != nil {
		mainAgentID = mainRec.ID
	}
	b.mu.Lock()
	tg := b.telegram
	hb := b.heartbeat
	ds := b.dream
	cs := b.cronStore
	b.mu.Unlock()

	tgStatus := chief.TelegramStatus{Enabled: cfg.Telegram.Enabled}
	if tg != nil {
		tgStatus = tg.Status()
	}
	hbStatus := chief.HeartbeatStatus{Enabled: cfg.Heartbeat.Enabled, IntervalMins: cfg.Heartbeat.IntervalMins}
	if hb != nil {
		hbStatus = hb.Status()
	}
	dreamStatus := chief.DreamStatus{Enabled: cfg.Dream.Enabled, IntervalHours: cfg.Dream.IntervalHours, MinEntries: cfg.Dream.MinEntries}
	if ds != nil {
		dreamStatus = ds.Status()
	}
	var cronJobs []map[string]any
	if cs != nil {
		for _, job := range cs.List() {
			var cronExpr, runAt, lastRun, lastError any
			if job.CronExpr != "" {
				cronExpr = job.CronExpr
			}
			if job.RunAt != "" {
				runAt = job.RunAt
			}
			if !job.LastRun.IsZero() {
				lastRun = job.LastRun.UTC().Format(time.RFC3339)
			}
			if job.LastError != "" {
				lastError = job.LastError
			}
			cronJobs = append(cronJobs, map[string]any{
				"id":          job.ID,
				"sessionKey":  job.SessionKey,
				"cronExpr":    cronExpr,
				"runAt":       runAt,
				"prompt":      job.Prompt,
				"description": job.Description,
				"enabled":     job.Enabled,
				"mute":        job.Mute,
				"createdAt":   job.CreatedAt.UTC().Format(time.RFC3339),
				"lastRun":     lastRun,
				"lastError":   lastError,
			})
		}
	}
	if cronJobs == nil {
		cronJobs = []map[string]any{}
	}

	var allowFromVal any
	if strings.TrimSpace(cfg.Telegram.AllowFrom) != "" {
		allowFromVal = strings.TrimSpace(cfg.Telegram.AllowFrom)
	}

	var modelVal, thinkingVal, modeVal any
	if cfg.Model != "" {
		modelVal = cfg.Model
	}
	if cfg.Thinking != "" {
		thinkingVal = cfg.Thinking
	}
	if cfg.Mode != "" {
		modeVal = cfg.Mode
	}
	var botUsernameVal, pairingUrlVal, lastErrorVal any
	if tgStatus.BotUsername != "" {
		botUsernameVal = tgStatus.BotUsername
	}
	if tgStatus.PairingLink != "" {
		pairingUrlVal = tgStatus.PairingLink
	}
	if tgStatus.Error != "" {
		lastErrorVal = tgStatus.Error
	}

	return map[string]any{
		"workspaceDir":          b.workspaceDir(),
		"mainAgentId":           mainAgentID,
		"provider":              cfg.Provider,
		"model":                 modelVal,
		"thinkingOptionId":      thinkingVal,
		"modeId":                modeVal,
		"heartbeatEnabled":      hbStatus.Enabled,
		"heartbeatIntervalMins": hbStatus.IntervalMins,
		"dreamEnabled":          dreamStatus.Enabled,
		"dreamIntervalHours":    dreamStatus.IntervalHours,
		"dreamMinEntries":       dreamStatus.MinEntries,
		"pendingJournalEntries": dreamStatus.PendingEntries,
		"cronJobs":              cronJobs,
		"telegram": map[string]any{
			"configured":    cfg.Telegram.Enabled && strings.TrimSpace(cfg.Telegram.Token) != "",
			"connected":     tgStatus.Connected,
			"botUsername":   botUsernameVal,
			"pairingUrl":    pairingUrlVal,
			"allowFrom":     allowFromVal,
			"defaultChatId": cfg.Telegram.DefaultChatID,
			"lastError":     lastErrorVal,
		},
	}
}

func (b *chiefBridge) broadcastStatusUpdate() {
	if b == nil || b.srv == nil {
		return
	}
	b.srv.broadcastSessionMsg("chief.status.update", map[string]any{
		"status": b.StatusPayload(false),
	})
}

func (s *Server) handleChiefGetStatus(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &req)
	var status any
	var errStr any
	if s.chief == nil {
		errStr = "chief service unavailable"
	} else {
		status = s.chief.StatusPayload(false)
	}
	_ = sendSessionMsg(ctx, sink, "chief.get_status.response", map[string]any{
		"requestId": req.RequestID,
		"status":    status,
		"error":     errStr,
	})
}

func (s *Server) handleChiefTrigger(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		Action    string `json:"action"`
		Force     bool   `json:"force"`
	}
	_ = json.Unmarshal(raw, &req)
	if s.chief == nil {
		_ = sendSessionMsg(ctx, sink, "chief.trigger.response", map[string]any{
			"requestId": req.RequestID,
			"accepted":  false,
			"status":    nil,
			"message":   nil,
			"error":     "chief service unavailable",
		})
		return
	}
	var msg any
	var runErr error
	switch req.Action {
	case "heartbeat", "heartbeat_run":
		s.chief.mu.Lock()
		hb := s.chief.heartbeat
		s.chief.mu.Unlock()
		if hb != nil {
			go func() { _ = hb.Trigger(true) }()
			msg = "Heartbeat check triggered."
		}
	case "heartbeat_pause":
		s.chief.mu.Lock()
		hb := s.chief.heartbeat
		s.chief.mu.Unlock()
		if hb != nil {
			hb.Pause()
			msg = "Heartbeat paused."
		}
	case "heartbeat_resume":
		s.chief.mu.Lock()
		hb := s.chief.heartbeat
		s.chief.mu.Unlock()
		if hb != nil {
			hb.Resume()
			msg = "Heartbeat resumed."
		}
	case "dream", "dream_run":
		s.chief.mu.Lock()
		ds := s.chief.dream
		s.chief.mu.Unlock()
		if ds != nil {
			go func() {
				_, _ = ds.Run(true)
				s.chief.broadcastStatusUpdate()
			}()
			msg = "Dream consolidation started."
		}
	case "sync_context", "reload_context":
		runErr = chief.SyncWorkspaceContext(s.chief.workspaceDir())
		if runErr == nil {
			msg = "Workspace context synced into AGENTS.md."
		}
	case "regenerate_pair_link", "telegram_regenerate_pairing":
		s.chief.mu.Lock()
		tg := s.chief.telegram
		s.chief.mu.Unlock()
		if tg != nil {
			token := tg.RegeneratePairingToken()
			msg = "Generated new pairing token: " + token
		}
	default:
		runErr = fmt.Errorf("unsupported action %q", req.Action)
	}
	status := s.chief.StatusPayload(true)
	s.chief.broadcastStatusUpdate()
	var errVal any
	if runErr != nil {
		errVal = runErr.Error()
	}
	_ = sendSessionMsg(ctx, sink, "chief.trigger.response", map[string]any{
		"requestId": req.RequestID,
		"accepted":  runErr == nil,
		"status":    status,
		"message":   msg,
		"error":     errVal,
	})
}
func newChiefUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%s-%s-%s-%s-%s",
		hex.EncodeToString(b[0:4]),
		hex.EncodeToString(b[4:6]),
		hex.EncodeToString(b[6:8]),
		hex.EncodeToString(b[8:10]),
		hex.EncodeToString(b[10:16]),
	)
}
