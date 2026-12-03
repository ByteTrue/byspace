package server

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

func (b *chiefBridge) listAllChiefAgents() []store.AgentRecord {
	ws, err := b.homeWorkspace()
	if err != nil || ws == nil {
		return nil
	}
	agents, err := b.srv.store.ListAgents()
	if err != nil {
		return nil
	}
	out := make([]store.AgentRecord, 0, len(agents))
	for _, a := range agents {
		if a.WorkspaceID != ws.WorkspaceID || a.Internal || a.Labels[agentlabels.ChiefEphemeralSessionLabel] == "true" {
			continue
		}
		out = append(out, a)
	}
	sort.SliceStable(out, func(i, j int) bool {
		iMain := agentlabels.IsChiefMainSession(out[i].Labels)
		jMain := agentlabels.IsChiefMainSession(out[j].Labels)
		if iMain != jMain {
			return iMain
		}
		return out[i].CreatedAt < out[j].CreatedAt
	})
	return out
}

func (b *chiefBridge) handleTelegramSessionList(p chiefCommandPlatform, msg *chief.TelegramMessage, showAll bool) {
	agents := b.listAllChiefAgents()
	currentID := ""
	for _, a := range agents {
		if a.ArchivedAt == nil && a.Labels[agentlabels.ChiefSessionKeyLabel] == msg.SessionKey {
			currentID = a.ID
			break
		}
	}
	mainID := ""
	if main := b.findExistingMainAgent(); main != nil {
		mainID = main.ID
	}
	visible := make([]store.AgentRecord, 0, len(agents))
	archivedCount := 0
	for _, a := range agents {
		archived := a.ArchivedAt != nil
		if archived {
			archivedCount++
		}
		if archived && !showAll && a.ID != currentID && a.ID != mainID {
			continue
		}
		visible = append(visible, a)
	}
	sort.SliceStable(visible, func(i, j int) bool {
		iPinned := visible[i].ID == currentID || visible[i].ID == mainID
		jPinned := visible[j].ID == currentID || visible[j].ID == mainID
		return iPinned && !jPinned
	})

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("💬 **会话列表** (显示 %d, 已归档隐藏 %d)\n\n", len(visible), archivedCount))
	if len(visible) == 0 {
		sb.WriteString("当前没有可见会话。发送任意消息将自动创建常驻主会话。\n")
	}
	rows := make([][]chief.ButtonOption, 0, len(visible)+3)
	for i, a := range visible {
		if i >= 10 {
			sb.WriteString(fmt.Sprintf("\n... 其余 %d 个会话可点下方「归档其余会话」清理\n", len(visible)-10))
			break
		}
		title := chiefTelegramSessionTitle(a)
		tags := make([]string, 0, 3)
		if a.ID == currentID {
			tags = append(tags, "✅当前")
		}
		if a.ID == mainID || agentlabels.IsChiefMainSession(a.Labels) {
			tags = append(tags, "🏠主会话")
		}
		if a.ArchivedAt != nil {
			tags = append(tags, "📦已归档")
		}
		tagText := ""
		if len(tags) > 0 {
			tagText = "[" + strings.Join(tags, " ") + "] "
		}
		modified := a.UpdatedAt
		if parsed, err := time.Parse(time.RFC3339Nano, modified); err == nil {
			modified = parsed.Local().Format("01-02 15:04")
		}
		sb.WriteString(fmt.Sprintf("• %s%s (%s) — %s\n", tagText, shortChiefSessionID(a.ID), modified, title))
		label := "切换 " + shortChiefSessionID(a.ID)
		if a.ID == currentID {
			label = "✅ " + shortChiefSessionID(a.ID)
		} else if a.ID == mainID {
			label = "🏠 " + shortChiefSessionID(a.ID)
		}
		rows = append(rows, []chief.ButtonOption{{Text: label + " · " + truncateChiefTelegramText(title, 18), Data: "cmd:/switch " + shortChiefSessionID(a.ID)}})
	}
	rows = append(rows, []chief.ButtonOption{
		{Text: "🏠 回到主会话", Data: "cmd:/main"},
		{Text: "✨ 新建支线会话", Data: "cmd:/new"},
	})
	rows = append(rows, []chief.ButtonOption{
		{Text: "📦 归档其余会话", Data: "cmd:/archive others"},
		{Text: "📦 归档7天前", Data: "cmd:/archive 7d"},
	})
	if archivedCount > 0 {
		listCommand := "cmd:/list all"
		listLabel := fmt.Sprintf("👁 显示已归档 (%d)", archivedCount)
		if showAll {
			listCommand = "cmd:/list"
			listLabel = "🙈 隐藏已归档"
		}
		rows = append(rows, []chief.ButtonOption{
			{Text: listLabel, Data: listCommand},
			{Text: "♻️ 恢复全部归档", Data: "cmd:/archive unarchive"},
		})
	}
	_ = p.SendWithButtons(context.Background(), msg.ReplyCtx, sb.String(), rows)
}

func chiefTelegramSessionTitle(rec store.AgentRecord) string {
	if rec.Title != nil && strings.TrimSpace(*rec.Title) != "" {
		return truncateChiefTelegramText(strings.ReplaceAll(strings.TrimSpace(*rec.Title), "\n", " "), 42)
	}
	return "(无摘要)"
}

func shortChiefSessionID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func truncateChiefTelegramText(text string, maxRunes int) string {
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}
	return string(runes[:maxRunes]) + "..."
}

func (b *chiefBridge) switchTelegramSession(sessionKey, targetID string) (*store.AgentRecord, error) {
	for _, rec := range b.listAllChiefAgents() {
		if rec.ID != targetID && !strings.HasPrefix(rec.ID, targetID) {
			continue
		}
		if rec.ArchivedAt != nil {
			if _, err := b.srv.unarchiveAgent(context.Background(), rec.ID); err != nil {
				return nil, err
			}
		}
		return b.switchSessionKeyToAgent(sessionKey, rec.ID)
	}
	return nil, fmt.Errorf("session not found: %s", targetID)
}

func (b *chiefBridge) archiveTelegramSessions(sessionKey, mode string) (int, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = "others"
	}
	agents := b.listAllChiefAgents()
	if mode == "unarchive" {
		count := 0
		for _, rec := range agents {
			if rec.ArchivedAt == nil {
				continue
			}
			if _, err := b.srv.unarchiveAgent(context.Background(), rec.ID); err != nil {
				return count, err
			}
			count++
		}
		return count, nil
	}

	protected := make(map[string]bool)
	for _, rec := range agents {
		if agentlabels.IsChiefMainSession(rec.Labels) || rec.Labels[agentlabels.ChiefSessionKeyLabel] == sessionKey {
			protected[rec.ID] = true
		}
	}
	cutoff := time.Now().Add(-7 * 24 * time.Hour)
	count := 0
	for _, rec := range agents {
		if protected[rec.ID] || rec.ArchivedAt != nil {
			continue
		}
		selected := false
		switch mode {
		case "others", "all", "side":
			selected = true
		case "7d":
			updated, err := time.Parse(time.RFC3339Nano, rec.UpdatedAt)
			selected = err == nil && updated.Before(cutoff)
		default:
			selected = rec.ID == mode || strings.HasPrefix(rec.ID, mode)
		}
		if !selected {
			continue
		}
		if err := b.srv.archiveAgentByID(context.Background(), rec.ID, "chief-telegram"); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}
