package server

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

const chiefTelegramModelPageSize = 8

func (b *chiefBridge) telegramCatalogModels(rec *store.AgentRecord) []sdk.CatalogModel {
	if rec == nil {
		return nil
	}
	catalog := b.srv.providerCatalogOrBuild(rec.Cwd)
	for _, entry := range catalog.entries {
		providerID, _ := entry["provider"].(string)
		if providerID != rec.Provider {
			continue
		}
		models, _ := entry["models"].([]sdk.CatalogModel)
		return models
	}
	return nil
}

func chiefTelegramModel(rec *store.AgentRecord, fallback string) string {
	if rec != nil && rec.Config != nil && rec.Config.Model != nil && strings.TrimSpace(*rec.Config.Model) != "" {
		return strings.TrimSpace(*rec.Config.Model)
	}
	return strings.TrimSpace(fallback)
}

func chiefTelegramThinking(rec *store.AgentRecord, fallback string) string {
	if rec != nil && rec.Config != nil && rec.Config.ThinkingOptionID != nil && strings.TrimSpace(*rec.Config.ThinkingOptionID) != "" {
		return strings.TrimSpace(*rec.Config.ThinkingOptionID)
	}
	return strings.TrimSpace(fallback)
}

func (b *chiefBridge) handleTelegramModel(p chiefCommandPlatform, msg *chief.TelegramMessage, rawArgs string) {
	rec, err := b.activeAgentForSessionKey(msg.SessionKey)
	if err != nil {
		_ = p.Reply(context.Background(), msg.ReplyCtx, "❌ "+err.Error())
		return
	}
	cfg := b.loadConfig()
	current := chiefTelegramModel(rec, cfg.Model)
	if current == "" {
		current = "(default)"
	}
	arg := strings.TrimSpace(rawArgs)
	page := 1
	if strings.HasPrefix(arg, "page ") {
		if parsed, parseErr := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(arg, "page "))); parseErr == nil && parsed > 0 {
			page = parsed
		}
		arg = ""
	}
	if arg != "" {
		if err := b.setChiefTelegramModel(rec, arg); err != nil {
			_ = p.Reply(context.Background(), msg.ReplyCtx, "❌ Model update failed: "+err.Error())
			return
		}
		_ = p.Reply(context.Background(), msg.ReplyCtx, fmt.Sprintf("✅ 模型已切换为 %s（将在当前会话的下一轮回复起生效，不中断当前会话）。", arg))
		return
	}
	models := b.telegramCatalogModels(rec)
	if len(models) == 0 {
		_ = p.Reply(context.Background(), msg.ReplyCtx, fmt.Sprintf("🤖 当前模型: %s\n用法: /model <provider/model-id>", current))
		return
	}
	totalPages := (len(models) + chiefTelegramModelPageSize - 1) / chiefTelegramModelPageSize
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * chiefTelegramModelPageSize
	end := start + chiefTelegramModelPageSize
	if end > len(models) {
		end = len(models)
	}
	var text strings.Builder
	text.WriteString(fmt.Sprintf("🤖 **当前模型**: %s\n\n可选模型（第 %d/%d 页，切换后**下一轮回复**生效）：\n", current, page, totalPages))
	rows := make([][]chief.ButtonOption, 0, end-start+1)
	for _, model := range models[start:end] {
		label := model.Label
		if label == "" {
			label = model.ID
		}
		mark := "• "
		if model.ID == current {
			mark = "✅ "
			label = "✅ " + label
		}
		text.WriteString(fmt.Sprintf("%s%s\n", mark, model.ID))
		data := "cmd:/model " + model.ID
		if len(data) <= 64 {
			rows = append(rows, []chief.ButtonOption{{Text: label, Data: data}})
		}
	}
	if totalPages > 1 {
		var navigation []chief.ButtonOption
		if page > 1 {
			navigation = append(navigation, chief.ButtonOption{Text: "⬅️ 上一页", Data: fmt.Sprintf("cmd:/model page %d", page-1)})
		}
		if page < totalPages {
			navigation = append(navigation, chief.ButtonOption{Text: "➡️ 下一页", Data: fmt.Sprintf("cmd:/model page %d", page+1)})
		}
		if len(navigation) > 0 {
			rows = append(rows, navigation)
		}
	}
	_ = p.SendWithButtons(context.Background(), msg.ReplyCtx, text.String(), rows)
}

func (b *chiefBridge) setChiefTelegramModel(rec *store.AgentRecord, modelID string) error {
	for _, mp := range b.loadedChiefSessions() {
		current := mp.recordSnapshot()
		providerID, id, err := providers.ResolveModelIdentity(current.Provider, modelID, providerOptionsOf(current))
		if err != nil {
			return err
		}
		if _, err := mp.session.SetModel(context.Background(), providerID, id); err != nil {
			return err
		}
	}
	b.updateChiefConfigField("model", modelID)
	if rec.Config == nil {
		rec.Config = &store.AgentConfig{}
	}
	rec.Config.Model = &modelID
	rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := b.srv.store.UpsertAgent(*rec); err != nil {
		return err
	}
	b.srv.mu.Lock()
	if mp := b.srv.agents[rec.ID]; mp != nil {
		mp.replaceRecord(*rec)
	}
	b.srv.mu.Unlock()
	b.srv.broadcastAgentUpdate(*rec)
	return nil
}

func (b *chiefBridge) loadedChiefSessions() []*managedPi {
	b.srv.mu.Lock()
	sessions := make([]*managedPi, 0, len(b.srv.agents))
	for _, mp := range b.srv.agents {
		if mp != nil && b.isHomeAgent(mp.recordSnapshot()) {
			sessions = append(sessions, mp)
		}
	}
	b.srv.mu.Unlock()
	return sessions
}

func (b *chiefBridge) handleTelegramReasoning(p chiefCommandPlatform, msg *chief.TelegramMessage, rawArgs string) {
	rec, err := b.activeAgentForSessionKey(msg.SessionKey)
	if err != nil {
		_ = p.Reply(context.Background(), msg.ReplyCtx, "❌ "+err.Error())
		return
	}
	current := chiefTelegramThinking(rec, b.loadConfig().Thinking)
	if current == "" {
		current = "(default)"
	}
	arg := strings.TrimSpace(rawArgs)
	if arg != "" {
		if err := b.setChiefTelegramThinking(rec, arg); err != nil {
			_ = p.Reply(context.Background(), msg.ReplyCtx, "❌ Thinking update failed: "+err.Error())
			return
		}
		_ = p.Reply(context.Background(), msg.ReplyCtx, fmt.Sprintf("✅ 思考强度已切换为 %s（将在当前会话的下一轮回复起生效）。", arg))
		return
	}
	var options []sdk.ThinkingOption
	modelID := chiefTelegramModel(rec, b.loadConfig().Model)
	for _, model := range b.telegramCatalogModels(rec) {
		if model.ID == modelID || modelID == "" {
			options = model.ThinkingOptions
			break
		}
	}
	text := fmt.Sprintf("🧠 **当前思考强度**: %s\n\n点击下方按钮或发送 /reasoning <level> 切换（下一轮回复生效）：", current)
	if len(options) == 0 {
		_ = p.Reply(context.Background(), msg.ReplyCtx, text+"\n当前模型没有可切换的思考强度。")
		return
	}
	rows := make([][]chief.ButtonOption, 0, (len(options)+2)/3)
	row := make([]chief.ButtonOption, 0, 3)
	for _, option := range options {
		label := option.Label
		if label == "" {
			label = option.ID
		}
		if option.ID == current {
			label = "✅ " + label
		}
		row = append(row, chief.ButtonOption{Text: label, Data: "cmd:/reasoning " + option.ID})
		if len(row) == 3 {
			rows = append(rows, row)
			row = make([]chief.ButtonOption, 0, 3)
		}
	}
	if len(row) > 0 {
		rows = append(rows, row)
	}
	_ = p.SendWithButtons(context.Background(), msg.ReplyCtx, text, rows)
}

func (b *chiefBridge) setChiefTelegramThinking(rec *store.AgentRecord, level string) error {
	for _, mp := range b.loadedChiefSessions() {
		if err := mp.session.SetThinkingLevel(context.Background(), level); err != nil {
			return err
		}
	}
	b.updateChiefConfigField("thinking", level)
	if rec.Config == nil {
		rec.Config = &store.AgentConfig{}
	}
	rec.Config.ThinkingOptionID = &level
	rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := b.srv.store.UpsertAgent(*rec); err != nil {
		return err
	}
	b.srv.mu.Lock()
	if mp := b.srv.agents[rec.ID]; mp != nil {
		mp.replaceRecord(*rec)
	}
	b.srv.mu.Unlock()
	b.srv.broadcastAgentUpdate(*rec)
	return nil
}
