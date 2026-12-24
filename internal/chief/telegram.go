package chief

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

const maxTelegramLen = 4000

var botTokenRe = regexp.MustCompile("^\\d+:[A-Za-z0-9_-]{20,}$")

func IsValidBotToken(token string) bool {
	return botTokenRe.MatchString(strings.TrimSpace(token))
}

func BuildPairingDeepLink(botUsername, pairToken string) string {
	username := strings.TrimPrefix(strings.TrimSpace(botUsername), "@")
	token := strings.TrimSpace(pairToken)
	if username == "" || token == "" {
		return ""
	}
	return fmt.Sprintf("https://t.me/%s?start=%s", username, token)
}

type ImageAttachment struct {
	MimeType string
	Data     []byte
	FileName string
}

type FileAttachment struct {
	MimeType string
	Data     []byte
	FileName string
}

type ButtonOption struct {
	Text string
	Data string
}

type TelegramMessage struct {
	SessionKey string
	MessageID  string
	UserID     string
	UserName   string
	ChatName   string
	Content    string
	Images     []ImageAttachment
	Files      []FileAttachment
	ReplyCtx   TelegramReplyContext
}

type TelegramReplyContext struct {
	ChatID    int64
	MessageID int
	ThreadID  int
}

type TelegramPreviewMessage struct {
	ChatID    int64
	MessageID int
	ThreadID  int
}

type TelegramMessageHandler func(p *TelegramPlatform, msg *TelegramMessage)
type TelegramPairHandler func(userID string, chatID int64, sessionKey string, userName string) error

type TelegramStatus struct {
	Enabled      bool   `json:"enabled"`
	Connected    bool   `json:"connected"`
	BotUsername  string `json:"botUsername,omitempty"`
	BotID        int64  `json:"botId,omitempty"`
	PairingToken string `json:"pairingToken,omitempty"`
	PairingLink  string `json:"pairingLink,omitempty"`
	Error        string `json:"error,omitempty"`
}

type TelegramPlatform struct {
	mu          sync.Mutex
	cfg         TelegramConfig
	workspace   string
	bot         *bot.Bot
	botID       int64
	botUsername string
	connected   bool
	lastError   string
	handler     TelegramMessageHandler
	onPaired    TelegramPairHandler
	httpClient  *http.Client
	cancel      context.CancelFunc
	pairToken   string
}

func generatePairingToken() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "pair_" + hex.EncodeToString(b)
}

func NewTelegramPlatform(cfg TelegramConfig, workspace string, handler TelegramMessageHandler, onPaired TelegramPairHandler) *TelegramPlatform {
	p := &TelegramPlatform{
		cfg:        cfg,
		workspace:  workspace,
		handler:    handler,
		onPaired:   onPaired,
		httpClient: &http.Client{Timeout: 60 * time.Second},
	}
	if strings.TrimSpace(cfg.AllowFrom) == "" {
		p.pairToken = generatePairingToken()
	}
	return p
}

func (p *TelegramPlatform) UpdateConfig(cfg TelegramConfig) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cfg = cfg
	if strings.TrimSpace(cfg.AllowFrom) == "" && p.pairToken == "" {
		p.pairToken = generatePairingToken()
	}
}

func (p *TelegramPlatform) RegeneratePairingToken() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pairToken = generatePairingToken()
	return p.pairToken
}

func (p *TelegramPlatform) Status() TelegramStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := TelegramStatus{
		Enabled:      p.cfg.Enabled,
		Connected:    p.connected,
		BotUsername:  p.botUsername,
		BotID:        p.botID,
		PairingToken: p.pairToken,
		Error:        p.lastError,
	}
	if p.botUsername != "" && p.pairToken != "" {
		st.PairingLink = BuildPairingDeepLink(p.botUsername, p.pairToken)
	}
	return st
}

func (p *TelegramPlatform) Start() error {
	p.mu.Lock()
	token := strings.TrimSpace(p.cfg.Token)
	enabled := p.cfg.Enabled
	p.mu.Unlock()

	if !enabled || token == "" {
		return nil
	}

	opts := []bot.Option{
		bot.WithDefaultHandler(func(ctx context.Context, b *bot.Bot, update *models.Update) {
			if update.Message != nil {
				p.onMessage(ctx, update.Message)
			} else if update.CallbackQuery != nil {
				p.onCallbackQuery(ctx, update.CallbackQuery)
			}
		}),
	}

	b, err := bot.New(token, opts...)
	if err != nil {
		p.mu.Lock()
		p.connected = false
		p.lastError = err.Error()
		p.mu.Unlock()
		return fmt.Errorf("telegram bot init: %w", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	me, err := b.GetMe(ctx)
	if err != nil {
		cancel()
		p.mu.Lock()
		p.connected = false
		p.lastError = err.Error()
		p.mu.Unlock()
		return fmt.Errorf("telegram GetMe: %w", err)
	}

	p.mu.Lock()
	p.bot = b
	p.cancel = cancel
	p.botID = me.ID
	p.botUsername = me.Username
	p.connected = true
	p.lastError = ""
	p.mu.Unlock()

	slog.Info("chief telegram connected", "bot", "@"+me.Username, "id", me.ID)
	go p.registerCommands(ctx, b)
	go b.Start(ctx)
	return nil
}

func (p *TelegramPlatform) Stop() {
	p.mu.Lock()
	cancel := p.cancel
	p.cancel = nil
	p.connected = false
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func coreBotCommands() []models.BotCommand {
	return []models.BotCommand{
		{Command: "status", Description: "查看当前状态与快捷控制面板"},
		{Command: "agent", Description: "切换底层 Harness (pi / opencode)"},
		{Command: "model", Description: "切换模型 (下一轮生效)"},
		{Command: "reasoning", Description: "切换思考强度 (下一轮生效)"},
		{Command: "skills", Description: "列出全部可用 Skills"},
		{Command: "commands", Description: "列出当前 Harness 原生命令"},
		{Command: "list", Description: "会话列表与批量归档面板"},
		{Command: "main", Description: "一键回到常驻主会话"},
		{Command: "new", Description: "开启新的临时支线会话"},
		{Command: "archive", Description: "批量归档旧会话"},
		{Command: "compact", Description: "压缩当前会话上下文"},
		{Command: "reload", Description: "重载工作区上下文"},
		{Command: "stop", Description: "停止当前正在生成的回复"},
		{Command: "cron", Description: "查看与管理定时任务"},
		{Command: "heartbeat", Description: "查看或立即触发 Heartbeat 巡检"},
		{Command: "dream", Description: "查看或立即运行 Dream 记忆整理"},
		{Command: "memory", Description: "查看长期记忆 MEMORY.md"},
		{Command: "help", Description: "查看完整命令帮助"},
	}
}

func (p *TelegramPlatform) registerCommands(ctx context.Context, b *bot.Bot) {
	if b == nil {
		return
	}
	cmds := coreBotCommands()
	scopes := []models.BotCommandScope{
		&models.BotCommandScopeDefault{},
		&models.BotCommandScopeAllPrivateChats{},
		&models.BotCommandScopeAllGroupChats{},
	}
	for _, scope := range scopes {
		if _, err := b.SetMyCommands(ctx, &bot.SetMyCommandsParams{
			Commands: cmds,
			Scope:    scope,
		}); err != nil {
			slog.Warn("chief telegram: SetMyCommands failed", "error", err)
		}
	}
}

func MakeTelegramSessionKey(chatID int64, threadID int) string {
	if threadID > 0 {
		return fmt.Sprintf("telegram:%d:topic:%d", chatID, threadID)
	}
	return fmt.Sprintf("telegram:%d", chatID)
}

// DefaultTelegramSessionKey returns the configured Telegram default conversation key,
// deriving one from DefaultChatID when no explicit session key is set.
func DefaultTelegramSessionKey(cfg TelegramConfig) string {
	if key := strings.TrimSpace(cfg.DefaultSessionKey); key != "" {
		return key
	}
	if cfg.DefaultChatID != 0 {
		return MakeTelegramSessionKey(cfg.DefaultChatID, 0)
	}
	return ""
}

func (p *TelegramPlatform) onMessage(ctx context.Context, msg *models.Message) {
	if msg.From == nil {
		return
	}
	userID := strconv.FormatInt(msg.From.ID, 10)
	userName := strings.TrimSpace(msg.From.FirstName + " " + msg.From.LastName)
	if msg.From.Username != "" {
		userName = "@" + msg.From.Username
	}

	chatID := msg.Chat.ID
	threadID := msg.MessageThreadID
	sessionKey := MakeTelegramSessionKey(chatID, threadID)
	rctx := TelegramReplyContext{ChatID: chatID, MessageID: msg.ID, ThreadID: threadID}

	text := strings.TrimSpace(msg.Text)
	if text == "" {
		text = strings.TrimSpace(msg.Caption)
	}

	p.mu.Lock()
	pairToken := p.pairToken
	allowFrom := p.cfg.AllowFrom
	groupReplyAll := p.cfg.GroupReplyAll
	botUsername := p.botUsername
	workspace := p.workspace
	p.mu.Unlock()

	if pairToken != "" && strings.HasPrefix(text, "/start ") {
		tokenArg := strings.TrimSpace(strings.TrimPrefix(text, "/start "))
		if tokenArg == pairToken {
			p.mu.Lock()
			if p.pairToken != pairToken {
				p.mu.Unlock()
				return
			}
			p.pairToken = ""
			p.mu.Unlock()
			if p.onPaired != nil {
				if err := p.onPaired(userID, chatID, sessionKey, userName); err != nil {
					p.mu.Lock()
					if p.pairToken == "" {
						p.pairToken = pairToken
					}
					p.mu.Unlock()
					slog.Warn("chief: cannot save Telegram pairing", "err", err)
					_ = p.Reply(ctx, rctx, "Pairing could not be saved. Check the host configuration and retry.")
					return
				}
			}
			p.mu.Lock()
			p.cfg.AllowFrom = MergeAllowedUser(p.cfg.AllowFrom, userID)
			if p.cfg.DefaultChatID == 0 {
				p.cfg.DefaultChatID = chatID
			}
			if p.cfg.DefaultSessionKey == "" {
				p.cfg.DefaultSessionKey = sessionKey
			}
			p.mu.Unlock()
			_ = p.Reply(ctx, rctx, fmt.Sprintf("✅ **Paired successfully!**\nWelcome %s (`%s`). Your Chief workspace is ready at `%s`.\nSend any message or `/help` to begin.", userName, userID, workspace))
			return
		}
	}

	p.mu.Lock()
	allowFrom = p.cfg.AllowFrom
	p.mu.Unlock()

	if strings.TrimSpace(allowFrom) == "" {
		slog.Warn("chief telegram: message received before pairing", "user_id", userID, "user_name", userName)
		_ = p.Reply(ctx, rctx, "🔒 **ByChief is not paired yet.**\nPlease open BySpace Settings → Agents → Chief and scan the QR code or click the pairing link to pair your Telegram account.")
		return
	}
	if !AllowList(allowFrom, userID) {
		slog.Warn("chief telegram: unauthorized user ignored", "user_id", userID, "user_name", userName)
		return
	}

	if msg.Chat.Type == models.ChatTypeGroup || msg.Chat.Type == models.ChatTypeSupergroup {
		if !groupReplyAll && !p.isGroupMessageForBot(msg, text) {
			return
		}
		if botUsername != "" {
			text = strings.TrimSpace(strings.ReplaceAll(text, "@"+botUsername, ""))
		}
	}

	if msg.ReplyToMessage != nil && msg.ReplyToMessage.ID != threadID {
		quote := strings.TrimSpace(msg.ReplyToMessage.Text)
		if quote == "" {
			quote = strings.TrimSpace(msg.ReplyToMessage.Caption)
		}
		if quote != "" {
			if len([]rune(quote)) > 300 {
				quote = string([]rune(quote)[:300]) + "..."
			}
			text = fmt.Sprintf("[Replying to: %s]\n%s", quote, text)
		}
	}

	var images []ImageAttachment
	var files []FileAttachment

	if len(msg.Photo) > 0 {
		best := msg.Photo[len(msg.Photo)-1]
		if data, err := p.downloadFile(ctx, best.FileID); err == nil {
			images = append(images, ImageAttachment{
				MimeType: "image/jpeg",
				Data:     data,
				FileName: best.FileUniqueID + ".jpg",
			})
		}
	}

	if msg.Document != nil {
		if data, err := p.downloadFile(ctx, msg.Document.FileID); err == nil {
			if strings.HasPrefix(msg.Document.MimeType, "image/") {
				images = append(images, ImageAttachment{
					MimeType: msg.Document.MimeType,
					Data:     data,
					FileName: msg.Document.FileName,
				})
			} else {
				files = append(files, FileAttachment{
					MimeType: msg.Document.MimeType,
					Data:     data,
					FileName: msg.Document.FileName,
				})
			}
		}
	}

	if text == "" && len(images) == 0 && len(files) == 0 {
		return
	}

	if p.handler != nil {
		go p.handler(p, &TelegramMessage{
			SessionKey: sessionKey,
			MessageID:  strconv.Itoa(msg.ID),
			UserID:     userID,
			UserName:   userName,
			ChatName:   msg.Chat.Title,
			Content:    text,
			Images:     images,
			Files:      files,
			ReplyCtx:   rctx,
		})
	}
}

func (p *TelegramPlatform) isGroupMessageForBot(msg *models.Message, text string) bool {
	p.mu.Lock()
	botUsername := p.botUsername
	botID := p.botID
	p.mu.Unlock()
	if botUsername != "" {
		lower := strings.ToLower(text)
		mention := "@" + strings.ToLower(botUsername)
		if strings.Contains(lower, mention) {
			return true
		}
	}
	if msg.ReplyToMessage != nil && msg.ReplyToMessage.From != nil {
		if msg.ReplyToMessage.From.ID == botID {
			return true
		}
	}
	return false
}

func (p *TelegramPlatform) onCallbackQuery(ctx context.Context, cq *models.CallbackQuery) {
	p.mu.Lock()
	b := p.bot
	allowFrom := p.cfg.AllowFrom
	p.mu.Unlock()
	if b == nil {
		return
	}
	_, _ = b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: cq.ID})
	userID := strconv.FormatInt(cq.From.ID, 10)
	if !AllowList(allowFrom, userID) {
		return
	}
	msg := cq.Message.Message
	if msg == nil {
		return
	}
	chatID := msg.Chat.ID
	threadID := msg.MessageThreadID
	sessionKey := MakeTelegramSessionKey(chatID, threadID)
	rctx := TelegramReplyContext{ChatID: chatID, MessageID: msg.ID, ThreadID: threadID}

	data := cq.Data
	if strings.HasPrefix(data, "cmd:") {
		data = strings.TrimPrefix(data, "cmd:")
	}

	if p.handler != nil {
		go p.handler(p, &TelegramMessage{
			SessionKey: sessionKey,
			MessageID:  strconv.Itoa(msg.ID),
			UserID:     userID,
			Content:    data,
			ReplyCtx:   rctx,
		})
	}
}

func (p *TelegramPlatform) downloadFile(ctx context.Context, fileID string) ([]byte, error) {
	p.mu.Lock()
	b := p.bot
	p.mu.Unlock()
	if b == nil {
		return nil, fmt.Errorf("telegram bot not connected")
	}
	f, err := b.GetFile(ctx, &bot.GetFileParams{FileID: fileID})
	if err != nil {
		return nil, err
	}
	url := b.FileDownloadLink(f)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}

func (p *TelegramPlatform) Reply(ctx context.Context, rc TelegramReplyContext, content string) error {
	return p.sendChunks(ctx, rc, content, true)
}

func (p *TelegramPlatform) Send(ctx context.Context, rc TelegramReplyContext, content string) error {
	return p.sendChunks(ctx, rc, content, false)
}

func (p *TelegramPlatform) sendChunks(ctx context.Context, rc TelegramReplyContext, content string, asReply bool) error {
	p.mu.Lock()
	b := p.bot
	p.mu.Unlock()
	if b == nil {
		return fmt.Errorf("telegram bot not connected")
	}
	chunks := splitMessage(content, maxTelegramLen)
	for i, chunk := range chunks {
		htmlText := MarkdownToSimpleHTML(chunk)
		params := &bot.SendMessageParams{
			ChatID:          rc.ChatID,
			MessageThreadID: rc.ThreadID,
			Text:            htmlText,
			ParseMode:       models.ParseModeHTML,
		}
		if asReply && i == 0 && rc.MessageID > 0 {
			params.ReplyParameters = &models.ReplyParameters{MessageID: rc.MessageID}
		}
		if _, err := b.SendMessage(ctx, params); err != nil {
			params.Text = chunk
			params.ParseMode = ""
			if _, err2 := b.SendMessage(ctx, params); err2 != nil {
				return err2
			}
		}
	}
	return nil
}

func (p *TelegramPlatform) SendPreviewStart(ctx context.Context, rc TelegramReplyContext, content string) (*TelegramPreviewMessage, error) {
	p.mu.Lock()
	b := p.bot
	p.mu.Unlock()
	if b == nil {
		return nil, fmt.Errorf("telegram bot not connected")
	}
	params := &bot.SendMessageParams{
		ChatID:          rc.ChatID,
		MessageThreadID: rc.ThreadID,
		Text:            MarkdownToSimpleHTML(content),
		ParseMode:       models.ParseModeHTML,
	}
	sent, err := b.SendMessage(ctx, params)
	if err != nil {
		params.Text = content
		params.ParseMode = ""
		sent, err = b.SendMessage(ctx, params)
		if err != nil {
			return nil, err
		}
	}
	return &TelegramPreviewMessage{ChatID: rc.ChatID, MessageID: sent.ID, ThreadID: rc.ThreadID}, nil
}

func (p *TelegramPlatform) UpdateMessage(ctx context.Context, pm *TelegramPreviewMessage, content string) error {
	if pm == nil {
		return fmt.Errorf("nil preview message")
	}
	p.mu.Lock()
	b := p.bot
	p.mu.Unlock()
	if b == nil {
		return fmt.Errorf("telegram bot not connected")
	}
	params := &bot.EditMessageTextParams{
		ChatID:    pm.ChatID,
		MessageID: pm.MessageID,
		Text:      MarkdownToSimpleHTML(content),
		ParseMode: models.ParseModeHTML,
	}
	if _, err := b.EditMessageText(ctx, params); err != nil {
		if strings.Contains(err.Error(), "message is not modified") {
			return nil
		}
		params.Text = content
		params.ParseMode = ""
		_, err2 := b.EditMessageText(ctx, params)
		return err2
	}
	return nil
}

func (p *TelegramPlatform) SendWithButtons(ctx context.Context, rc TelegramReplyContext, content string, buttons [][]ButtonOption) error {
	p.mu.Lock()
	b := p.bot
	p.mu.Unlock()
	if b == nil {
		return fmt.Errorf("telegram bot not connected")
	}
	var kb [][]models.InlineKeyboardButton
	for _, row := range buttons {
		var krow []models.InlineKeyboardButton
		for _, btn := range row {
			krow = append(krow, models.InlineKeyboardButton{
				Text:         btn.Text,
				CallbackData: btn.Data,
			})
		}
		kb = append(kb, krow)
	}
	params := &bot.SendMessageParams{
		ChatID:          rc.ChatID,
		MessageThreadID: rc.ThreadID,
		Text:            MarkdownToSimpleHTML(content),
		ParseMode:       models.ParseModeHTML,
		ReplyMarkup:     &models.InlineKeyboardMarkup{InlineKeyboard: kb},
	}
	if _, err := b.SendMessage(ctx, params); err != nil {
		params.Text = content
		params.ParseMode = ""
		_, err = b.SendMessage(ctx, params)
		return err
	}
	return nil
}

func (p *TelegramPlatform) StartTyping(ctx context.Context, rc TelegramReplyContext) (stop func()) {
	p.mu.Lock()
	b := p.bot
	p.mu.Unlock()
	if b == nil {
		return func() {}
	}
	done := make(chan struct{})
	sendAction := func() {
		_, _ = b.SendChatAction(ctx, &bot.SendChatActionParams{
			ChatID:          rc.ChatID,
			MessageThreadID: rc.ThreadID,
			Action:          models.ChatActionTyping,
		})
	}
	sendAction()
	go func() {
		ticker := time.NewTicker(4 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				sendAction()
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() { close(done) })
	}
}

func ReconstructTelegramReplyCtx(sessionKey string) (TelegramReplyContext, error) {
	parts := strings.Split(sessionKey, ":")
	if len(parts) < 2 || parts[0] != "telegram" {
		return TelegramReplyContext{}, fmt.Errorf("invalid telegram session key: %s", sessionKey)
	}
	chatID, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return TelegramReplyContext{}, err
	}
	threadID := 0
	if len(parts) == 4 && parts[2] == "topic" {
		threadID, err = strconv.Atoi(parts[3])
		if err != nil {
			return TelegramReplyContext{}, err
		}
	}
	if chatID == 0 || MakeTelegramSessionKey(chatID, threadID) != sessionKey {
		return TelegramReplyContext{}, fmt.Errorf("invalid telegram session key: %s", sessionKey)
	}
	return TelegramReplyContext{ChatID: chatID, ThreadID: threadID}, nil
}
