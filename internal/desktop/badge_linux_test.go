//go:build desktop && cgo && amd64

package desktop

import (
	"bufio"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestDesktopBadgeOnPrivateBus(t *testing.T) {
	bin, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("requires private session bus")
	}
	cmd := exec.CommandContext(t.Context(), bin, "--session", "--nofork", "--nopidfile", "--print-address=1")
	cmd.Env = []string{"HOME=" + t.TempDir()}
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	line, err := bufio.NewReader(pipe).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "unix:") {
		t.Fatal(err)
	}
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", strings.TrimSpace(line))
	monitor, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	defer monitor.Close()
	events := make(chan *dbus.Signal, 4)
	monitor.Signal(events)
	if err := monitor.AddMatchSignal(dbus.WithMatchInterface("com.canonical.Unity.LauncherEntry"), dbus.WithMatchMember("Update")); err != nil {
		t.Fatal(err)
	}
	h, err := New(TempHome(t))
	if err != nil {
		t.Fatal(err)
	}
	bindOutput(h)
	defer h.stopOutput()
	w := h.Window(nil)
	defer w.Close()
	const app = "wails://localhost/"
updates:
	for _, count := range []int64{8, 0} {
		args, _ := json.Marshal(map[string]int64{"count": count})
		if _, err := w.Invoke(t.Context(), app, app, "setBadgeCount", args); err != nil {
			t.Fatal(err)
		}
		deadline := time.After(2 * time.Second)
		for {
			select {
			case event := <-events:
				if event.Name != "com.canonical.Unity.LauncherEntry.Update" {
					continue
				}
				if event.Body[0] != "application://byspace.desktop" {
					t.Fatal(event)
				}
				data := event.Body[1].(map[string]dbus.Variant)
				if data["count"].Value() != count || data["count-visible"].Value() != (count > 0) {
					t.Fatal(data)
				}
				continue updates
			case <-deadline:
				t.Fatal("no badge update")
			}
		}
	}
}
