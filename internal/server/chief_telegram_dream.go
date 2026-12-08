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
)

// chiefTelegramDreamCommandsHelp lists the Dream commands the gateway answers itself, so
// /commands shows them next to whatever the harness registers.
const chiefTelegramDreamCommandsHelp = "🌙 **Dream 记忆命令：**\n" +
	"• `/dream-log [sha]` — 列出 Dream 记忆提交，或查看单次提交\n" +
	"• `/dream-restore <sha>` — 撤销一次 Dream 记忆提交\n" +
	"• `/dream-prompt [init]` — 查看 Dream 提示词，或写入默认提示词\n"

// replyDreamLog lists the recent Dream commits, or shows the one commit the argument names.
func (b *chiefBridge) replyDreamLog(p chiefCommandPlatform, msg *chief.TelegramMessage, args []string) {
	ctx := context.Background()
	workspace := b.workspaceDir()
	if len(args) == 0 {
		commits, err := chief.ListDreamCommits(workspace, telegramDreamHistoryLimit)
		if err != nil {
			_ = p.Reply(ctx, msg.ReplyCtx, "⚠️ Could not read the Dream history: "+chiefDreamRefusal(err))
			return
		}
		if len(commits) == 0 {
			_ = p.Reply(ctx, msg.ReplyCtx, "🌙 No Dream commits yet.")
			return
		}
		_ = p.Reply(ctx, msg.ReplyCtx, dreamHistoryText(commits))
		return
	}
	detail, err := chief.ShowMemoryCommit(workspace, args[0])
	if err != nil {
		_ = p.Reply(ctx, msg.ReplyCtx, fmt.Sprintf("⚠️ No memory commit matches `%s`.", args[0]))
		return
	}
	_ = p.Reply(ctx, msg.ReplyCtx, truncateTelegramDreamText(dreamCommitText(detail)))
}

// replyDreamRestore undoes the memory changes of one Dream commit and puts the restored memory
// back to work: the workspace context is re-synced and the Chief sessions are reloaded. Without
// an argument it lists what there is to undo.
func (b *chiefBridge) replyDreamRestore(p chiefCommandPlatform, msg *chief.TelegramMessage, args []string) {
	ctx := context.Background()
	workspace := b.workspaceDir()
	if len(args) == 0 {
		commits, err := chief.ListDreamCommits(workspace, telegramDreamHistoryLimit)
		if err != nil {
			_ = p.Reply(ctx, msg.ReplyCtx, "⚠️ Could not read the Dream history: "+chiefDreamRefusal(err))
			return
		}
		if len(commits) == 0 {
			_ = p.Reply(ctx, msg.ReplyCtx, "🌙 No Dream commits yet.")
			return
		}
		_ = p.Reply(ctx, msg.ReplyCtx, dreamHistoryText(commits)+"\nUse `/dream-restore <sha>` to undo one.")
		return
	}
	// Read what the commit changed before undoing it: afterwards the diff is gone.
	detail, err := chief.ShowMemoryCommit(workspace, args[0])
	if err != nil {
		_ = p.Reply(ctx, msg.ReplyCtx, fmt.Sprintf("⚠️ No memory commit matches `%s`.", args[0]))
		return
	}
	revertSHA, err := chief.RevertDreamCommit(workspace, args[0])
	if err != nil {
		_ = p.Reply(ctx, msg.ReplyCtx, fmt.Sprintf("⚠️ Could not undo `%s`: %s", detail.SHA, chiefDreamRefusal(err)))
		return
	}
	reply := fmt.Sprintf("🌙 Undid `%s` (%s).\nReverted memory:\n%s\n\nNew commit `%s` (revert: undo %s).",
		detail.SHA, detail.Subject(), detail.Summary, revertSHA, detail.SHA)
	if err := b.srv.reloadChiefSessions(ctx); err != nil {
		reply += "\n⚠️ Reloading the Chief sessions failed: " + chiefDreamRefusal(err)
	} else {
		reply += " Memory re-synced and Chief sessions reloaded."
	}
	_ = p.Reply(ctx, msg.ReplyCtx, truncateTelegramDreamText(reply))
}

// replyDreamPrompt shows the prompt a Dream run would use and where it comes from, or writes the
// bundled prompt into the workspace when the override file has no content yet.
func (b *chiefBridge) replyDreamPrompt(p chiefCommandPlatform, msg *chief.TelegramMessage, args []string) {
	ctx := context.Background()
	workspace := b.workspaceDir()
	if len(args) == 0 {
		state := chief.DreamPromptState(workspace)
		header := fmt.Sprintf("🌙 Dream prompt: **bundled default**\nOverride path (not in use): `%s`\n\n", state.Path)
		if state.Override {
			header = fmt.Sprintf("🌙 Dream prompt: **workspace override**\nPath: `%s`\n\n", state.Path)
		}
		_ = p.Reply(ctx, msg.ReplyCtx, truncateTelegramDreamText(header+state.Prompt))
		return
	}
	if args[0] != "init" {
		_ = p.Reply(ctx, msg.ReplyCtx, "Usage: /dream-prompt [init]")
		return
	}
	path := chief.DreamPromptOverridePath(workspace)
	created, err := chief.InitializeDreamPromptOverride(workspace)
	if err != nil {
		_ = p.Reply(ctx, msg.ReplyCtx, "⚠️ Could not write `"+path+"`: "+chiefDreamRefusal(err))
		return
	}
	if !created {
		_ = p.Reply(ctx, msg.ReplyCtx, "🌙 `"+path+"` already has a prompt; left it unchanged.")
		return
	}
	_ = p.Reply(ctx, msg.ReplyCtx, "🌙 Wrote the bundled Dream prompt to `"+path+"`.")
}

// dreamHistoryText renders the Dream history as one line per commit: short sha, date, subject.
func dreamHistoryText(commits []chief.DreamCommit) string {
	var sb strings.Builder
	sb.WriteString("🌙 **Dream history** (newest first):\n")
	for _, commit := range commits {
		sb.WriteString(fmt.Sprintf("• `%s` %s — %s\n", commit.SHA, commit.Date, commit.Subject()))
	}
	return sb.String()
}

// dreamCommitText renders one commit with the tracked memory it changed.
func dreamCommitText(detail chief.MemoryCommitDetail) string {
	summary := detail.Summary
	if strings.TrimSpace(summary) == "" {
		summary = "No tracked memory changed in this commit."
	}
	return fmt.Sprintf("🌙 `%s` %s\n%s\n\n%s", detail.SHA, detail.Date, detail.Subject(), summary)
}

// chiefDreamRefusal renders a refusal the way a user reads it: the reason, without the package
// prefix the internal errors carry.
func chiefDreamRefusal(err error) string {
	return strings.TrimPrefix(err.Error(), "chief: ")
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
