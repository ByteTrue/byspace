package chief

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
)

type TelegramConfig struct {
	Enabled           bool   `json:"enabled"`
	Token             string `json:"token,omitempty"`
	AllowFrom         string `json:"allowFrom,omitempty"`
	DefaultChatID     int64  `json:"defaultChatId,omitempty"`
	DefaultSessionKey string `json:"defaultSessionKey,omitempty"`
	GroupReplyAll     bool   `json:"groupReplyAll,omitempty"`
	ShowThinking      bool   `json:"showThinking,omitempty"`
	ShowTools         bool   `json:"showTools,omitempty"`
}

type HeartbeatConfig struct {
	Enabled      bool `json:"enabled"`
	IntervalMins int  `json:"intervalMins"`
}

type DreamConfig struct {
	Enabled       bool   `json:"enabled"`
	IntervalHours int    `json:"intervalHours"`
	Cron          string `json:"cron,omitempty"`
	ModelOverride string `json:"modelOverride,omitempty"`
}

// DefaultSessionTTLMinutes is how long a Chief session may sit without any activity before it
// archives a checkpoint on its own.
const DefaultSessionTTLMinutes = 15

const (
	// SessionTTLMinutesKey is the canonical config key of the idle archive window.
	SessionTTLMinutesKey = "sessionTtlMinutes"
	// SessionTTLMinutesAliasKey is the documented alias of SessionTTLMinutesKey, kept so a config
	// written against the old spelling keeps working. It is read but never written back.
	SessionTTLMinutesAliasKey = "idleCompactAfterMinutes"
)

type Config struct {
	Workspace       string         `json:"workspace,omitempty"`
	Provider        string         `json:"provider"`
	ProviderOptions map[string]any `json:"providerOptions,omitempty"`
	Model           string         `json:"model,omitempty"`
	Thinking        string         `json:"thinkingOptionId,omitempty"`
	Mode            string         `json:"modeId,omitempty"`
	Timezone        string         `json:"timezone,omitempty"`
	TimezoneMode    string         `json:"timezoneMode,omitempty"`
	// SessionTTLMinutes is the idle archive window in minutes: a Chief session with no activity for
	// this long archives a checkpoint without compacting its provider context. 0 turns idle
	// archiving off. Configured as sessionTtlMinutes, or as the alias idleCompactAfterMinutes.
	SessionTTLMinutes int             `json:"sessionTtlMinutes"`
	Telegram          TelegramConfig  `json:"telegram"`
	Heartbeat         HeartbeatConfig `json:"heartbeat"`
	Dream             DreamConfig     `json:"dream"`
}

func DefaultConfig() Config {
	return Config{
		Provider:     "pi",
		Model:        "",
		Thinking:     "medium",
		Mode:         "yolo",
		TimezoneMode: TimezoneModeAuto,

		SessionTTLMinutes: DefaultSessionTTLMinutes,
		Telegram: TelegramConfig{
			Enabled:       false,
			Token:         "",
			AllowFrom:     "",
			GroupReplyAll: false,
			ShowThinking:  false,
			ShowTools:     false,
		},
		Heartbeat: HeartbeatConfig{
			Enabled:      true,
			IntervalMins: 30,
		},
		Dream: DreamConfig{
			Enabled:       true,
			IntervalHours: 2,
		},
	}
}

func NormalizeProvider(provider string) string {
	p := strings.ToLower(strings.TrimSpace(provider))
	if p == "" {
		return "pi"
	}
	return p
}

func ParseConfigAny(rawAny any) Config {
	if rawAny == nil {
		return DefaultConfig()
	}
	if m, ok := rawAny.(map[string]any); ok {
		return ParseConfigMap(m)
	}
	return DefaultConfig()
}

func ParseConfigMap(raw map[string]any) Config {
	cfg := DefaultConfig()
	if raw == nil {
		return cfg
	}
	if v, ok := raw["workspace"].(string); ok {
		cfg.Workspace = ExpandPath(v)
	}
	if v, ok := raw["provider"].(string); ok && strings.TrimSpace(v) != "" {
		cfg.Provider = NormalizeProvider(v)
	}
	if v, ok := raw["providerOptions"].(map[string]any); ok {
		cfg.ProviderOptions = v
	}
	if v, ok := raw["model"].(string); ok {
		cfg.Model = strings.TrimSpace(v)
	}
	if v, ok := raw["thinkingOptionId"].(string); ok {
		cfg.Thinking = strings.TrimSpace(v)
	} else if v, ok := raw["thinking"].(string); ok {
		cfg.Thinking = strings.TrimSpace(v)
	}
	if v, ok := raw["modeId"].(string); ok && strings.TrimSpace(v) != "" {
		cfg.Mode = strings.TrimSpace(v)
	} else if v, ok := raw["mode"].(string); ok && strings.TrimSpace(v) != "" {
		cfg.Mode = strings.TrimSpace(v)
	}
	if v, ok := raw["timezoneMode"].(string); ok && strings.TrimSpace(v) != "" {
		cfg.TimezoneMode = strings.TrimSpace(v)
	} else if v, ok := raw["timezone"].(string); ok && strings.TrimSpace(v) != "" {
		// A zone written without a mode pins it, so an explicit zone is never silently ignored.
		cfg.TimezoneMode = TimezoneModeManual
	}
	if v, ok := raw["timezone"].(string); ok {
		cfg.Timezone = strings.TrimSpace(v)
	}
	cfg.SessionTTLMinutes = parseSessionTTLMinutes(raw, cfg.SessionTTLMinutes)

	if tgRaw, ok := raw["telegram"].(map[string]any); ok && tgRaw != nil {
		if v, ok := tgRaw["enabled"].(bool); ok {
			cfg.Telegram.Enabled = v
		}
		if v, ok := tgRaw["token"].(string); ok {
			cfg.Telegram.Token = strings.TrimSpace(v)
		}
		switch v := tgRaw["allowFrom"].(type) {
		case string:
			cfg.Telegram.AllowFrom = strings.TrimSpace(v)
		case []string:
			cfg.Telegram.AllowFrom = strings.Join(v, ",")
		case []any:
			var parts []string
			for _, item := range v {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
					parts = append(parts, strings.TrimSpace(s))
				}
			}
			cfg.Telegram.AllowFrom = strings.Join(parts, ",")
		}
		switch v := tgRaw["defaultChatId"].(type) {
		case float64:
			cfg.Telegram.DefaultChatID = int64(v)
		case int64:
			cfg.Telegram.DefaultChatID = v
		case int:
			cfg.Telegram.DefaultChatID = int64(v)
		}
		if v, ok := tgRaw["defaultSessionKey"].(string); ok {
			cfg.Telegram.DefaultSessionKey = strings.TrimSpace(v)
		}
		if v, ok := tgRaw["groupReplyAll"].(bool); ok {
			cfg.Telegram.GroupReplyAll = v
		}
		if v, ok := tgRaw["showThinking"].(bool); ok {
			cfg.Telegram.ShowThinking = v
		}
		if v, ok := tgRaw["showTools"].(bool); ok {
			cfg.Telegram.ShowTools = v
		}
	}

	if hbRaw, ok := raw["heartbeat"].(map[string]any); ok && hbRaw != nil {
		if v, ok := hbRaw["enabled"].(bool); ok {
			cfg.Heartbeat.Enabled = v
		}
		switch v := hbRaw["intervalMins"].(type) {
		case float64:
			if int(v) > 0 {
				cfg.Heartbeat.IntervalMins = int(v)
			}
		case int:
			if v > 0 {
				cfg.Heartbeat.IntervalMins = v
			}
		}
	}

	if drRaw, ok := raw["dream"].(map[string]any); ok && drRaw != nil {
		if v, ok := drRaw["enabled"].(bool); ok {
			cfg.Dream.Enabled = v
		}
		switch v := drRaw["intervalHours"].(type) {
		case float64:
			if int(v) > 0 {
				cfg.Dream.IntervalHours = int(v)
			}
		case int:
			if v > 0 {
				cfg.Dream.IntervalHours = v
			}
		}
		// An older daemon wrote a minimum-entry threshold under "minEntries". Dream has no
		// threshold any more, so the key is ignored whatever it holds.
		if v, ok := drRaw["cron"].(string); ok {
			cfg.Dream.Cron = strings.TrimSpace(v)
		}
		if v, ok := drRaw["modelOverride"].(string); ok {
			cfg.Dream.ModelOverride = strings.TrimSpace(v)
		}
	}

	return cfg
}

// parseSessionTTLMinutes reads the idle archive window from the canonical key or its documented
// alias; the canonical key wins when both are usable. Config validation refuses anything but a
// non-negative integer, so a value that is not one (a hand-edited file) leaves the fallback in
// place instead of turning into a window that never elapses or one that elapses instantly.
func parseSessionTTLMinutes(raw map[string]any, fallback int) int {
	for _, key := range []string{SessionTTLMinutesKey, SessionTTLMinutesAliasKey} {
		value, present := raw[key]
		if !present {
			continue
		}
		if minutes, ok := nonNegativeIntValue(value); ok {
			return minutes
		}
	}
	return fallback
}

func nonNegativeIntValue(value any) (int, bool) {
	switch v := value.(type) {
	case int:
		return v, v >= 0
	case int64:
		if v < 0 || v > math.MaxInt32 {
			return 0, false
		}
		return int(v), true
	case float64:
		if v < 0 || v > math.MaxInt32 || v != math.Trunc(v) {
			return 0, false
		}
		return int(v), true
	}
	return 0, false
}

func (c Config) ToMap() map[string]any {
	tg := map[string]any{
		"enabled":       c.Telegram.Enabled,
		"token":         c.Telegram.Token,
		"allowFrom":     c.Telegram.AllowFrom,
		"groupReplyAll": c.Telegram.GroupReplyAll,
		"showThinking":  c.Telegram.ShowThinking,
		"showTools":     c.Telegram.ShowTools,
	}
	if c.Telegram.DefaultChatID != 0 {
		tg["defaultChatId"] = c.Telegram.DefaultChatID
	}
	if c.Telegram.DefaultSessionKey != "" {
		tg["defaultSessionKey"] = c.Telegram.DefaultSessionKey
	}
	dream := map[string]any{
		"enabled":       c.Dream.Enabled,
		"intervalHours": c.Dream.IntervalHours,
	}
	if c.Dream.Cron != "" {
		dream["cron"] = c.Dream.Cron
	}
	if c.Dream.ModelOverride != "" {
		dream["modelOverride"] = c.Dream.ModelOverride
	}
	cfg := map[string]any{
		"provider":           NormalizeProvider(c.Provider),
		"model":              c.Model,
		"thinking":           c.Thinking,
		"mode":               c.Mode,
		SessionTTLMinutesKey: c.SessionTTLMinutes,
		"telegram":           tg,
		"heartbeat": map[string]any{
			"enabled":      c.Heartbeat.Enabled,
			"intervalMins": c.Heartbeat.IntervalMins,
		},
		"dream": dream,
	}
	if c.TimezoneMode != "" {
		cfg["timezoneMode"] = c.TimezoneMode
	}
	if c.Timezone != "" {
		cfg["timezone"] = c.Timezone
	}
	return cfg
}

func ExpandPath(p string) string {
	if strings.HasPrefix(p, "~/") || p == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func AtomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func AllowList(allowFrom, userID string) bool {
	allowFrom = strings.TrimSpace(allowFrom)
	if allowFrom == "" {
		return false
	}
	if allowFrom == "*" {
		return true
	}
	for _, id := range strings.Split(allowFrom, ",") {
		if strings.EqualFold(strings.TrimSpace(id), userID) {
			return true
		}
	}
	return false
}

func MergeAllowedUser(allowFrom, userID string) string {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return allowFrom
	}
	var existing []string
	for _, p := range strings.Split(allowFrom, ",") {
		p = strings.TrimSpace(p)
		if p != "" && p != "*" {
			if strings.EqualFold(p, userID) {
				return allowFrom
			}
			existing = append(existing, p)
		}
	}
	existing = append(existing, userID)
	return strings.Join(existing, ",")
}

func FormatCronSummary(j *CronJob) string {
	sched := j.CronExpr
	if sched == "" {
		sched = j.RunAt
	}
	return fmt.Sprintf("[%s] %s — %s", j.ID, sched, j.Description)
}
