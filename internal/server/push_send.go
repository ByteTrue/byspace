package server

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/attention"
	"github.com/ByteTrue/byspace/internal/push"
)

type pushEvent struct {
	AgentID, TerminalID        string
	Reason, Timestamp, Preview string
}

func (e pushEvent) eventKey() string {
	if e.AgentID != "" {
		switch e.Reason {
		case AttentionReasonError:
			return "agentError"
		case AttentionReasonPermission:
			return "agentPermission"
		case AttentionReasonFinished:
			return "agentFinished"
		}
	} else if e.TerminalID != "" {
		switch e.Reason {
		case "needs_input":
			return "terminalNeedsInput"
		case "finished":
			return "terminalFinished"
		}
	}
	return ""
}

var pushTitles = map[string][2]string{
	"agentPermission":    {"Agent needs permission", "代理需要权限"},
	"agentError":         {"Agent needs attention", "代理需要关注"},
	"agentFinished":      {"Agent finished", "代理已完成"},
	"terminalNeedsInput": {"Terminal needs input", "终端需要输入"},
	"terminalFinished":   {"Terminal finished", "终端已完成"},
}

var previewControls = regexp.MustCompile(`(?i)\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07]*(?:\x07|\x1b\\))|</?[a-z][^>]*>|[\x00-\x08\x0b\x0c\x0e-\x1f\x7f-\x{009f}\x{200b}-\x{200f}\x{202a}-\x{202e}\x{2066}-\x{2069}]`)

func pushPreview(text string) string {
	plain := strings.Join(strings.Fields(previewControls.ReplaceAllString(text, "")), " ")
	if runes := []rune(plain); len(runes) > 220 {
		return string(runes[:217]) + "..."
	}
	return plain
}

// Construct a new payload per recipient. Never include arbitrary source data
// (workspace hints, paths or terminal output) in a hidden notification.
func (e pushEvent) payload(serverID string, d pushDevice) []byte {
	key := e.eventKey()
	if key == "" || !d.Preferences.Enabled || !d.Preferences.Events[key] {
		return nil
	}
	language := 0
	if d.Locale == "zh-CN" {
		language = 1
	}
	title := "BySpace"
	body := [2]string{"Open BySpace to view the update.", "打开 BySpace 查看更新。"}[language]
	if d.Preferences.HidePreviews != nil && !*d.Preferences.HidePreviews {
		title = pushTitles[key][language]
		if preview := pushPreview(e.Preview); preview != "" {
			body = preview
		}
	}
	fields := map[string]string{"serverId": serverID, "timestamp": e.Timestamp, "reason": e.Reason, "title": title, "body": body}
	if e.AgentID != "" {
		fields["agentId"] = e.AgentID
	} else {
		fields["terminalId"] = e.TerminalID
	}
	raw, _ := json.Marshal(fields)
	return raw
}

// Keep a short replay fence even for events routed to the live client: a
// reconnect must not turn the same attention event into a background alert.
func (s *Server) notifyAttention(event pushEvent, plan attention.Plan) int {
	stamp, err := time.Parse(time.RFC3339Nano, event.Timestamp)
	if err != nil || event.eventKey() == "" {
		return -1
	}
	key := event.eventKey() + ":" + event.AgentID + event.TerminalID
	registry := &s.pushRegistry
	registry.mu.Lock()
	if registry.latest == nil {
		registry.latest = make(map[string]time.Time)
	}
	if !stamp.After(registry.latest[key]) {
		registry.mu.Unlock()
		return -1
	}
	if len(registry.latest) >= 512 {
		var oldest string
		for k, t := range registry.latest {
			if oldest == "" || t.Before(registry.latest[oldest]) {
				oldest = k
			}
		}
		delete(registry.latest, oldest)
	}
	registry.latest[key] = stamp
	registry.mu.Unlock()
	if !plan.ShouldPush || !s.registerBackgroundGoroutine() {
		return plan.InAppRecipient
	}
	go func() {
		defer s.bgWg.Done()
		ctx, cancel := context.WithTimeout(s.backgroundContext(), 30*time.Second)
		defer cancel()
		s.sendPush(ctx, event)
	}()
	return -1
}

func (s *Server) sendPush(ctx context.Context, event pushEvent) {
	client := push.Client{Keys: push.Keys{PublicKey: s.vapidKeys.PublicKey, PrivateKey: s.vapidKeys.PrivateKey}, HTTP: s.pushHTTPClient}
	devices := s.pushDevices(time.Now())
	for endpoint, device := range devices {
		if ctx.Err() != nil {
			return
		}
		// Another recipient's HTTP request may have taken seconds. Recheck the
		// lease and preferences before preparing the next delivery.
		if len(devices) > 1 {
			device = s.pushDevices(time.Now())[endpoint]
		}
		body := event.payload(s.serverID, device)
		if body == nil {
			continue
		}
		sub, err := push.ParseSubscription(device.Token)
		if err != nil {
			continue
		}
		status, err := client.Send(ctx, *sub, body)
		if err != nil && push.IsGone(status) {
			_ = s.updatePushDevice(device, true)
		}
	}
}
