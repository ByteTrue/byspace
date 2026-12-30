package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// A BrowserSurface belongs to exactly one native window. No untrusted
// document receives a reference to the Expo bridge or this interface.
type BrowserSurface interface {
	Open(context.Context, string, int) error
	Do(context.Context, int, string, GuestAction) (string, error)
}
type GuestAction struct {
	Left, Top, Right, Bottom int
	URL                      string
	Ref, Value               string
}
type guestRequest struct {
	GuestAction
	WebContentsID                               int
	BrowserID, ServerID, WorkspaceID, Partition string
}
type guestTab struct {
	guestRequest
	slug, origin string
	visible      bool
}
type guestWindow struct {
	sync.Mutex
	tabs   map[int]*guestTab
	active map[[2]string]string
	closed bool
}

func testOrigin(raw string) string {
	if strings.ContainsAny(raw, "\\\r\n\t\x00") {
		return ""
	}
	u, e := url.Parse(raw)
	if e != nil || u.User != nil || u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
	default:
		return ""
	}
	port, e := strconv.Atoi(u.Port())
	if e != nil || port < 1024 || port > 65535 || strconv.Itoa(port) != u.Port() {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func (w *Window) attachGuest(ctx context.Context, r guestRequest) error {
	g, h := &w.guests, w.host
	if r.BrowserID == "" || r.ServerID == "" || r.WorkspaceID == "" || r.WebContentsID <= 0 || g.tabs[r.WebContentsID] != nil {
		return errors.New("Invalid browser identity")
	}
	slug := "default"
	h.mu.Lock()
	if r.Partition != "persist:byspace-browser" {
		list, err := h.profiles()
		slug = strings.TrimPrefix(r.Partition, "persist:byspace-profile-")
		if err != nil || r.Partition == slug || !slices.ContainsFunc(list, func(p profile) bool { return p.Slug == slug }) {
			h.mu.Unlock()
			return errors.New("Unknown browser profile")
		}
	}
	if h.profileUse == nil {
		h.profileUse = map[string]int{}
	}
	h.profileUse[slug]++
	h.mu.Unlock()
	if g.tabs == nil {
		g.tabs = map[int]*guestTab{}
	}
	id := r.WebContentsID
	tab := &guestTab{guestRequest: r, slug: slug}
	g.tabs[id] = tab
	key, _ := json.Marshal([]string{r.ServerID, r.WorkspaceID})
	dir := filepath.Join(h.profileRoot(slug), fmt.Sprintf("%x", sha256.Sum256(key)))
	g.Unlock()
	err := w.Browser.Open(ctx, dir, id)
	g.Lock()
	if err != nil && g.tabs[id] == tab {
		w.closeGuest(id)
	}
	if g.closed {
		return errors.New("Browser closed")
	}
	return err
}

func (w *Window) closeGuest(id int) {
	t := w.guests.tabs[id]
	if t == nil {
		return
	}
	delete(w.guests.tabs, id)
	w.Browser.Do(context.Background(), id, "close", GuestAction{})
	w.host.mu.Lock()
	w.host.profileUse[t.slug]--
	w.host.mu.Unlock()
}

func (w *Window) guest(ctx context.Context, cmd string, raw json.RawMessage) (any, error) {
	var r guestRequest
	g := &w.guests
	g.Lock()
	defer g.Unlock()
	if w.Browser == nil || g.closed || json.Unmarshal(raw, &r) != nil {
		return nil, errors.New("Workspace browser unavailable")
	}
	id := r.WebContentsID
	switch cmd {
	case "attach":
		return nil, w.attachGuest(ctx, r)
	case "active":
		if g.active == nil {
			g.active = map[[2]string]string{}
		}
		key := [2]string{r.ServerID, r.WorkspaceID}
		if r.BrowserID == "" {
			delete(g.active, key)
		} else {
			g.active[key] = r.BrowserID
		}
		return nil, nil
	case "close":
		w.closeGuest(id)
		return nil, nil
	}
	t := g.tabs[id]
	if t == nil || !t.visible && cmd != "bounds" {
		return nil, errors.New("Browser tab is not visible")
	}
	action := GuestAction{}
	switch cmd {
	case "bounds":
		if r.Left < 0 || r.Top < 0 || r.Right > 32768 || r.Bottom > 32768 {
			return nil, errors.New("Invalid browser bounds")
		}
		action = GuestAction{Left: r.Left, Top: r.Top, Right: r.Right, Bottom: r.Bottom}
		t.visible = r.Right > r.Left && r.Bottom > r.Top
	case "navigate":
		origin := testOrigin(r.URL)
		if origin == "" || w.ConfirmBrowser == nil {
			return nil, errors.New("Choose an owned loopback test page with an explicit port")
		}
		if origin != t.origin {
			g.Unlock()
			yes := w.ConfirmBrowser("Open your own local test site in this workspace?\n" + origin)
			g.Lock()
			if !yes || g.tabs[id] != t || !t.visible {
				return nil, errors.New("Navigation cancelled")
			}
			t.origin = origin
		}
		action.URL = r.URL
	case "focus", "back", "forward", "stop", "reload", "devtools", "capture":
	default:
		return nil, errors.New("Unsupported browser action")
	}
	g.Unlock()
	result, err := w.Browser.Do(ctx, id, cmd, action)
	g.Lock()
	if cmd == "focus" {
		return err == nil, err
	}
	return result, err
}
