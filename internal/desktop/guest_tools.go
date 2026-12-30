package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

type browserRequest struct {
	ID, ServerID, WorkspaceID, AgentID, BrowserID, Command, Ref, Value string
	Execute                                                            bool
}

var testControl = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,47}$`)

func (w *Window) targetTab(r browserRequest) *guestTab {
	g := &w.guests
	g.Lock()
	defer g.Unlock()
	var target *guestTab
	if r.BrowserID == "" {
		r.BrowserID = g.active[[2]string{r.ServerID, r.WorkspaceID}]
	}
	for _, t := range g.tabs {
		if !t.visible || t.ServerID != r.ServerID || t.WorkspaceID != r.WorkspaceID || r.BrowserID != "" && t.BrowserID != r.BrowserID {
			continue
		}
		if target != nil {
			return nil
		}
		target = t
	}
	return target
}

// The only source of this channel is the verified local pipe, never SSH,
// a renderer event, a guest page or a network daemon.
func (w *Window) browserTool(ctx context.Context, c *websocket.Conn, session string, r browserRequest, execute <-chan string) {
	reply := func(data fields) bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.sessions[session] != c {
			return false
		}
		data["id"] = r.ID
		c.SetWriteDeadline(time.Now().Add(5 * time.Second))
		return c.WriteJSON(fields{"type": "desktop.browser.result", "message": data}) == nil
	}
	value := ""
	defer func() {
		if value == "" || len(value) > 650000 {
			reply(fields{"error": "unavailable"})
			return
		}
		reply(fields{"value": value})
	}()
	if w.Browser == nil || w.ConfirmBrowser == nil || r.AgentID == "" || r.WorkspaceID == "" || r.ID == "" {
		return
	}
	switch r.Command {
	case "browser_snapshot", "browser_screenshot":
	case "browser_fill", "browser_upload":
		if !testControl.MatchString(r.Ref) || len(r.Value) > 2000 {
			return
		}
	default:
		return
	}
	tab := w.targetTab(r)
	if tab == nil {
		return
	}
	id := tab.WebContentsID
	target, e := w.Browser.Do(ctx, id, "inspect", GuestAction{})
	raw, _, _ := strings.Cut(target, "\n")
	u, err := url.Parse(raw)
	if e != nil || err != nil || testOrigin(raw) == "" || u.RawQuery != "" || u.Fragment != "" {
		return
	}
	prompt := fmt.Sprintf("Agent %s requests %s %s\nWorkspace %s · %s · tab %s\n%s\nAllow once only on your own marked test page without sensitive data?", r.AgentID, r.Command, r.Ref, r.WorkspaceID, tab.slug, tab.BrowserID, raw)
	if r.Command == "browser_fill" {
		prompt += fmt.Sprintf("\nTest input: %q", r.Value)
	}
	if !w.ConfirmBrowser(prompt) || ctx.Err() != nil || !reply(fields{"ready": true}) {
		return
	}
	select {
	case <-ctx.Done():
		return
	case id := <-execute:
		if id != r.ID {
			return
		}
	}
	if w.targetTab(r) != tab || ctx.Err() != nil {
		return
	}
	result, err := w.Browser.Do(ctx, id, r.Command, GuestAction{URL: target, Ref: r.Ref, Value: r.Value})
	if err == nil && w.targetTab(r) == tab {
		value = result
	}
}

func readBrowserFrame(b []byte) (browserRequest, bool) {
	if !bytes.Contains(b, []byte(`"desktop.browser"`)) {
		return browserRequest{}, false
	}
	var envelope struct {
		Type    string
		Message json.RawMessage
	}
	if json.Unmarshal(b, &envelope) != nil || envelope.Type != "desktop.browser" {
		return browserRequest{}, false
	}
	var r browserRequest
	err := json.Unmarshal(envelope.Message, &r)
	return r, err == nil
}
