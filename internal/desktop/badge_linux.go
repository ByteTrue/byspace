//go:build desktop && cgo && amd64

package desktop

import (
	"errors"
	"os"
	"strings"

	"github.com/godbus/dbus/v5"
)

// Keep the sender alive until quit. Launchers discard the badge when the
// application loses its bus name. Never autolaunch a session bus.
func bindNativeServices(h *Host) {
	var session *dbus.Conn
	h.SetBadge = func(count int64) error {
		if session == nil || !session.Connected() {
			address := os.Getenv("DBUS_SESSION_BUS_ADDRESS")
			if !strings.HasPrefix(address, "unix:") || strings.Contains(address, ";") {
				return errors.New("local session bus unavailable")
			}
			conn, err := dbus.Connect(address)
			if err != nil {
				return err
			}
			session = conn
		}
		return session.Emit("/org/byspace/LauncherEntry", "com.canonical.Unity.LauncherEntry.Update", "application://byspace.desktop", map[string]dbus.Variant{
			"count": dbus.MakeVariant(count), "count-visible": dbus.MakeVariant(count > 0),
		})
	}
	h.closeOutput = func() {
		if session != nil {
			session.Close()
		}
	}
}
