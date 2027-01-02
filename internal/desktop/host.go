// Package desktop owns the desktop session. Only the Windows adapter binds
// it to WebView2. The public web export never receives a desktop host.
package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/local"
	"github.com/gorilla/websocket"
)

var Version = daemon.Version

type fields = map[string]any
type settings struct {
	Channel string `json:"releaseChannel"`
	Updates struct {
		Mode string `json:"mode"`
	} `json:"updates"`
	Notifications struct {
		PlaySound bool `json:"playSound"`
	} `json:"notifications"`
	Daemon struct {
		Manage bool `json:"manageBuiltInDaemon"`
		Keep   bool `json:"keepRunningAfterQuit"`
	} `json:"daemon"`
}

type Host struct {
	SetBadge          func(int64) error
	MuteIfUnmuted     func() (func() error, error)
	outputMu          sync.Mutex
	muting            map[*Window]bool
	restore           func() error
	shuttingDown      bool
	closeOutput       func()
	clearNativeStore  func(string) error
	profileUse        map[string]int
	Offline           OfflineUpdate
	windows           map[*Window]bool
	mu                sync.Mutex
	home              string
	settings          settings
	preferenceWarning string
	owned             instance
}

type Window struct {
	promptLocale   atomic.Pointer[promptText]
	outputClosed   bool
	Browser        BrowserSurface
	ConfirmBrowser func(string) bool
	guests         guestWindow
	ConfirmUpdate  func(string) bool
	refs           map[string]bool
	ConfirmFile    func(string) bool
	ConfirmSSH     func(context.Context, string) bool
	host           *Host
	emit           func(any)
	mu             sync.Mutex
	sessions       map[string]*websocket.Conn
	pendingSSH     map[string]context.CancelFunc
}

func (s settings) validPreferences() bool {
	return (s.Channel == "stable" || s.Channel == "nightly") && (s.Updates.Mode == "automatic" || s.Updates.Mode == "notify" || s.Updates.Mode == "off")
}

// encoding/json ignores null for scalar and struct fields. Do not silently
// turn a damaged opt-out into the default value or overwrite the source.
func validPreferenceDocument(b []byte) bool {
	var document fields
	if !utf8.Valid(b) || json.Unmarshal(b, &document) != nil || document == nil {
		return false
	}
	for key, value := range document {
		switch strings.ToLower(key) {
		case "releasechannel", "updates", "notifications", "daemon":
			if value == nil {
				return false
			}
			group, _ := value.(fields)
			for field, v := range group {
				switch strings.ToLower(field) {
				case "mode", "playsound", "managebuiltindaemon", "keeprunningafterquit":
					if v == nil {
						return false
					}
				}
			}
		}
	}
	return true
}

func New(home string) (*Host, error) {
	home, err := local.Home(home)
	if err != nil {
		return nil, err
	}
	if err = local.Prepare(home); err != nil {
		return nil, err
	}
	h := &Host{home: home, windows: map[*Window]bool{}}
	h.settings.Channel = "stable"
	h.settings.Updates.Mode = "automatic"
	h.settings.Notifications.PlaySound = true
	h.settings.Daemon.Manage = true
	b, err := os.ReadFile(filepath.Join(home, "desktop.json"))
	if os.IsNotExist(err) {
		return h, nil
	}
	if err != nil {
		return nil, err
	}
	// Decode a copy: a type error can leave partially applied preferences.
	next := h.settings
	if !validPreferenceDocument(b) || json.Unmarshal(b, &next) != nil || !next.validPreferences() {
		// Preserve the original for recovery. Never opt the user into background
		// management or automatic updates because a preference could not be read.
		// Recover only an explicit, independently valid notification opt-out.
		// Never reuse the partially decoded settings or coerce other types.
		var doc fields
		if utf8.Valid(b) && json.Unmarshal(b, &doc) == nil {
			notifications, _ := doc["notifications"].(fields)
			if notifications["playSound"] == false {
				h.settings.Notifications.PlaySound = false
			}
		}
		h.settings.Daemon.Manage = false
		h.settings.Updates.Mode = "off"
		h.preferenceWarning = "Desktop preferences in desktop.json are invalid. The file has been preserved. Temporary settings are read-only, with automatic updates and built-in daemon management off. Repair the file and restart BySpace."
	} else {
		h.settings = next
	}
	return h, nil
}

func (h *Host) Window(emit func(any)) *Window {
	h.mu.Lock()
	defer h.mu.Unlock()
	w := &Window{host: h, emit: emit, sessions: map[string]*websocket.Conn{}}
	h.windows[w] = true
	return w
}

func save(home, name string, v any) error {
	f, err := os.CreateTemp(home, ".desktop-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(v)
	if e := f.Close(); err != nil {
		return err
	} else if e != nil {
		return e
	}
	return os.Rename(f.Name(), filepath.Join(home, name))
}

func originOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func (w *Window) Invoke(ctx context.Context, source, top, command string, args json.RawMessage) (any, error) {
	if origin := originOf(source); (origin != "http://wails.localhost" && origin != "wails://localhost") || origin != originOf(top) {
		return nil, errors.New("Untrusted desktop origin")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if strings.HasPrefix(command, "guest.") {
		return w.guest(ctx, strings.TrimPrefix(command, "guest."), args)
	}
	switch command {
	case "set_output_mute_desired", "setBadgeCount":
		w.output(command, args)
		return nil, nil
	case "open_local_daemon_transport", "send_local_daemon_transport_message", "close_local_daemon_transport":
		return nil, w.transport(ctx, command, args)
	}
	h := w.host
	h.mu.Lock()
	defer h.mu.Unlock()
	switch command {
	case "start_desktop_daemon", "stop_desktop_daemon", "restart_desktop_daemon", "desktop_daemon_status", "cli_daemon_status":
		return h.lifecycle(ctx, command, args)
	case "check_app_update", "desktop_update_diagnostics", "install_app_update", "run_local_daemon_update":
		return h.updates(ctx, command, args, w.ConfirmUpdate)
	case "get_local_daemon_version":
		return fields{"version": Version}, nil
	case "write_attachment_bytes", "write_attachment_base64", "garbage_collect_attachment_files", "copy_attachment_file", "delete_attachment_file", "find_attachment_file", "read_file_base64":
		return w.attachment(command, args)
	case "get_cli_install_status", "install_cli", "uninstall_cli":
		return cliCommand(command)
	case "desktop_daemon_logs":
		return logs(h.home, "daemon.log")
	case "desktop_app_logs":
		return logs(h.home, "desktop.log")
	case "desktop_get_runtime_info":
		return fields{"appVersion": Version, "runningUnderARM64Translation": false}, nil
	case "desktop_sandbox_diagnostics":
		if runtime.GOOS == "linux" {
			return fields{"enabled": os.Getenv("WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS") == "", "reason": "WebKitGTK process sandbox"}, nil
		}
		if runtime.GOOS == "darwin" {
			return fields{"enabled": true, "reason": "WebKit process isolation (WKWebView)"}, nil
		}
		return fields{"enabled": true, "reason": "WebView2 process isolation"}, nil
	case "read_legacy_skill_selection", "migrate_legacy_desktop_settings", "delete_legacy_skill_selection":
		// There is no legacy installation under this product identity.
		return nil, nil
	case "browser.listProfiles", "browser.createProfile", "browser.renameProfile", "browser.removeProfile", "browser.clearProfile":
		return h.profileCommand(command, args)
	case "get_desktop_settings":
		return h.settings, nil
	case "patch_desktop_settings":
		if h.preferenceWarning != "" {
			return nil, errors.New(h.preferenceWarning)
		}
		next := h.settings
		if err := json.Unmarshal(args, &next); err != nil {
			return nil, err
		}
		if !next.validPreferences() {
			return nil, errors.New("Invalid desktop update preferences")
		}
		if err := save(h.home, "desktop.json", next); err != nil {
			return nil, err
		}
		h.settings = next
		return next, nil
	}
	return nil, errors.New("Unsupported desktop command: " + command)
}

type instance struct {
	PID       int
	StartedAt string
}

func identity(status fields) instance {
	pid, _ := status["pid"].(float64)
	stamp, _ := status["startedAt"].(string)
	return instance{int(pid), stamp}
}

func (h *Host) lifecycle(ctx context.Context, command string, args json.RawMessage) (any, error) {
	switch command {
	case "start_desktop_daemon":
		r, err := daemon.Start(ctx, h.home)
		if err != nil {
			return nil, err
		}
		if r["action"] == "started" {
			h.owned = identity(r)
		}
	case "stop_desktop_daemon":
		var request struct {
			Reason string
			instance
		}
		if err := json.Unmarshal(args, &request); err != nil {
			return nil, err
		}
		id := h.owned
		if request.Reason == "quit" && h.settings.Daemon.Keep {
			id = instance{}
		}
		if request.Reason == "manual_ipc" && request.PID != 0 && request.StartedAt != "" {
			id = request.instance
		}
		if id.PID != 0 {
			if err := daemon.StopInstance(ctx, h.home, id.PID, id.StartedAt); err != nil {
				return nil, err
			}
			h.owned = instance{}
		}
	case "restart_desktop_daemon":
		if h.owned.PID == 0 {
			return nil, errors.New("Daemon is not managed by this desktop session")
		}
		if err := daemon.RestartInstance(ctx, h.home, h.owned.PID, h.owned.StartedAt); err != nil {
			return nil, err
		}
	}
	r, err := daemon.Status(ctx, h.home)
	if err != nil {
		return nil, err
	}
	if command == "cli_daemon_status" {
		return r["localDaemon"], nil
	}
	managed := h.owned.PID != 0 && identity(r) == h.owned
	r["status"] = r["localDaemon"]
	r["ownedByDesktop"] = managed
	r["desktopManaged"] = managed
	r["hostname"], _ = os.Hostname()
	r["ownerEndpoint"] = local.DesktopPath(h.home)
	return r, nil
}
