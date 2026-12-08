package server

import (
	"context"
	"fmt"
	"strings"

	"github.com/ByteTrue/byspace/internal/chief"
)

const (
	// telegramDreamHistoryLimit bounds how many Dream commits a Telegram reply lists.
	telegramDreamHistoryLimit = 10
	// telegramDreamReplyLimit keeps a Dream reply inside the Telegram message limit, which is
	// 4096 characters.
	telegramDreamReplyLimit = 3500
	// telegramDreamRestoreCommand is how a Telegram user undoes one commit.
	telegramDreamRestoreCommand = "/dream-restore <sha>"
)

// chiefTelegramDreamCommandsHelp lists the Dream commands the gateway answers itself, so
// /commands shows them next to whatever the harness registers.
const chiefTelegramDreamCommandsHelp = "🌙 **Dream 记忆命令：**\n" +
	"• `/dream-log [sha]` — 列出 Dream 记忆提交，或查看单次提交\n" +
	"• `/dream-restore <sha>` — 撤销一次 Dream 记忆提交\n" +
	"• `/dream-prompt [init]` — 查看 Dream 提示词，或写入默认提示词\n"

// replyDreamLog lists the recent Dream commits, or shows the one commit the argument names.
func (b *chiefBridge) replyDreamLog(ctx context.Context, p chiefCommandPlatform, msg *chief.TelegramMessage, args []string) {
	workspace := b.workspaceDir()
	if len(args) == 0 {
		commits, err := chief.ListDreamCommits(workspace, telegramDreamHistoryLimit)
		if err != nil {
			b.replyDream(ctx, p, msg, chief.DreamHistoryFailureText(err))
			return
		}
		b.replyDream(ctx, p, msg, chief.DreamHistoryText(commits))
		return
	}
	detail, err := chief.ShowMemoryCommit(workspace, args[0])
	if err != nil {
		b.replyDream(ctx, p, msg, chief.DreamCommitFailureText(args[0], err))
		return
	}
	b.replyDream(ctx, p, msg, chief.DreamCommitText(detail))
}

// replyDreamRestore undoes the memory changes of one Dream commit and puts the restored memory
// back to work: the workspace context is re-synced and the Chief sessions are reloaded. Without
// an argument it lists what there is to undo. When the memory was reverted but some sessions
// could not be reloaded, the reply says both.
func (b *chiefBridge) replyDreamRestore(ctx context.Context, p chiefCommandPlatform, msg *chief.TelegramMessage, args []string) {
	workspace := b.workspaceDir()
	if len(args) == 0 {
		commits, err := chief.ListDreamCommits(workspace, telegramDreamHistoryLimit)
		if err != nil {
			b.replyDream(ctx, p, msg, chief.DreamHistoryFailureText(err))
			return
		}
		b.replyDream(ctx, p, msg, chief.DreamRestoreGuideText(commits, telegramDreamRestoreCommand))
		return
	}

	result, err := chief.RestoreDreamCommit(workspace, args[0])
	if err != nil {
		id := strings.TrimSpace(args[0])
		if result.Detail.SHA != "" {
			id = result.Detail.SHA
		}
		b.replyDream(ctx, p, msg, chief.DreamRestoreFailureText(id, err))
		return
	}

	var notes []string
	if result.SyncErr != nil {
		notes = append(notes, chief.DreamContextSyncFailureText(result.SyncErr))
	}
	pending, reloadErr := b.srv.reloadChiefSessions(ctx)
	if reloadErr != nil {
		notes = append(notes, chief.DreamContextSyncFailureText(reloadErr))
	} else if len(pending) > 0 {
		notes = append(notes, chief.DreamReloadPendingText(pending))
	}
	b.replyDream(ctx, p, msg, chief.DreamRestoreText(result, notes))
}

// replyDreamPrompt shows the prompt a Dream run would use and where it comes from, or writes the
// bundled prompt into the workspace when the override file has no content yet.
func (b *chiefBridge) replyDreamPrompt(ctx context.Context, p chiefCommandPlatform, msg *chief.TelegramMessage, args []string) {
	workspace := b.workspaceDir()
	if len(args) == 0 {
		b.replyDream(ctx, p, msg, chief.DreamPromptText(chief.DreamPromptState(workspace)))
		return
	}
	if args[0] != "init" {
		b.replyDream(ctx, p, msg, "Usage: /dream-prompt [init]")
		return
	}
	path := chief.DreamPromptOverridePath(workspace)
	created, err := chief.InitializeDreamPromptOverride(workspace)
	if err != nil {
		b.replyDream(ctx, p, msg, chief.DreamPromptInitFailureText(path, err))
		return
	}
	b.replyDream(ctx, p, msg, chief.DreamPromptInitText(path, created))
}

// replyDream sends one Dream reply, kept inside the Telegram message limit.
func (b *chiefBridge) replyDream(ctx context.Context, p chiefCommandPlatform, msg *chief.TelegramMessage, text string) {
	_ = p.Reply(ctx, msg.ReplyCtx, truncateTelegramDreamText(text))
}

// truncateTelegramDreamText keeps a reply inside the Telegram message limit, and says so when it
// cuts.
func truncateTelegramDreamText(text string) string {
	runes := []rune(text)
	if len(runes) <= telegramDreamReplyLimit {
		return text
	}
	marker := fmt.Sprintf("\n… (truncated, %d more characters)", len(runes)-telegramDreamReplyLimit)
	keep := telegramDreamReplyLimit - len([]rune(marker))
	return string(runes[:keep]) + marker
}
