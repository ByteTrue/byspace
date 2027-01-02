package desktop_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/desktop"
)

func TestWindowSettingsAndIsolation(t *testing.T) {
	dir := desktop.TempHome(t)
	host, err := desktop.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	w := host.Window(func(any) {})
	const app = "http://wails.localhost/"
	for _, origin := range []string{"", "http://localhost/", "http://wails.localhost.example/", "http://user@wails.localhost/", "file:///x"} {
		for _, pair := range [][2]string{{origin, app}, {app, origin}} {
			if _, err := w.Invoke(context.Background(), pair[0], pair[1], "get_desktop_settings", nil); err == nil {
				t.Fatalf("trusted %v", pair)
			}
		}
	}
	if _, err := w.Invoke(t.Context(), app, app, "patch_desktop_settings", json.RawMessage(`{"daemon":{"manageBuiltInDaemon":false,"keepRunningAfterQuit":true}}`)); err != nil {
		t.Fatal(err)
	}
	host2, err := desktop.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	settings, err := host2.Window(func(any) {}).Invoke(t.Context(), app, app, "get_desktop_settings", nil)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(settings)
	var v struct {
		Daemon struct{ ManageBuiltInDaemon, KeepRunningAfterQuit bool }
	}
	if json.Unmarshal(data, &v) != nil || v.Daemon.ManageBuiltInDaemon || !v.Daemon.KeepRunningAfterQuit {
		t.Fatal(string(data))
	}
}

func TestSSHApprovalDoesNotBlockWindow(t *testing.T) {
	h, err := desktop.New(desktop.TempHome(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	const app = "http://wails.localhost/"
	for _, action := range []string{"cancel", "quit"} {
		t.Run(action, func(t *testing.T) {
			w := h.Window(func(any) { t.Error("cancelled connection opened") })
			asked := make(chan string, 1)
			answer := make(chan struct{})
			w.ConfirmSSH = func(ctx context.Context, label string) bool {
				asked <- label
				<-answer
				if ctx.Err() == nil {
					t.Error("confirmation still active after close")
				}
				return true
			}
			done := make(chan error, 1)
			go func() {
				data := json.RawMessage(`{"sessionId":"pending","target":{"transportType":"ssh","host":"test-box","daemonPort":6767}}`)
				_, err := w.Invoke(t.Context(), app, app, "open_local_daemon_transport", data)
				done <- err
			}()
			select {
			case label := <-asked:
				if label != "test-box → 127.0.0.1:6767" {
					t.Errorf("wrong endpoint %s", label)
				}
			case err := <-done:
				t.Fatalf("no confirmation: %v", err)
			}
			stopped := make(chan struct{})
			go func() {
				defer close(stopped)
				if action == "quit" {
					w.Close()
					return
				}
				_, err := w.Invoke(t.Context(), app, app, "close_local_daemon_transport", json.RawMessage(`{"sessionId":"pending"}`))
				if err != nil {
					t.Error(err)
				}
			}()
			select {
			case <-stopped:
			case <-time.After(time.Second):
				t.Error("waiting for SSH approval blocked shutdown")
			}
			close(answer)
			if err := <-done; err == nil || !strings.Contains(err.Error(), "canceled") {
				t.Fatalf("late answer accepted: %v", err)
			}
			<-stopped
			if action != "quit" {
				w.Close()
			}
		})
	}
}

func TestSSHRequiresConsentAndReportsFailure(t *testing.T) {
	dir := t.TempDir()
	name := "ssh"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	build := exec.CommandContext(t.Context(), "go", "build", "-o", filepath.Join(dir, name), "./testdata/ssh")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatal(err, string(output))
	}
	t.Setenv("PATH", dir)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	h, err := desktop.New(desktop.TempHome(t))
	if err != nil {
		t.Fatal(err)
	}
	w := h.Window(func(any) { t.Error("failed SSH emitted a successful connection") })
	const local = "http://wails.localhost/"
	open := func(dest string) error {
		data, _ := json.Marshal(map[string]any{"sessionId": "ssh", "target": map[string]any{"transportType": "ssh", "host": dest}})
		_, err := w.Invoke(t.Context(), local, local, "open_local_daemon_transport", data)
		return err
	}
	if err := open("test-box"); err == nil || !strings.Contains(err.Error(), "approval") {
		t.Fatal(err)
	}
	w.ConfirmSSH = func(_ context.Context, host string) bool { return host == "test-box → 127.0.0.1:6867" }
	for _, detail := range []string{"Host key verification failed", "Permission denied (publickey)", "connect failed: Connection refused", "Could not resolve hostname"} {
		t.Setenv("BYSPACE_TEST_SSH_ERROR", detail)
		if err := open("test-box"); err == nil || !strings.Contains(err.Error(), detail) {
			t.Fatal(err)
		}
	}
	if err := open("-option"); err == nil || !strings.Contains(err.Error(), "Invalid") {
		t.Fatal(err)
	}
}

func TestCLIInstallRespectsOtherCommands(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	h, err := desktop.New(filepath.Join(dir, ".byspace"))
	if err != nil {
		t.Fatal(err)
	}
	w := h.Window(func(any) {})
	cmd := func(name string) (any, error) {
		return w.Invoke(t.Context(), "http://wails.localhost/", "http://wails.localhost/", name, nil)
	}
	got, err := cmd("install_cli")
	if err != nil || got.(map[string]any)["installed"] != true {
		t.Fatal(got, err)
	}
	p := filepath.Join(dir, ".local", "bin", "byspace")
	if runtime.GOOS == "windows" {
		p += ".cmd"
	} else if info, err := os.Stat(p); err != nil || info.Mode().Perm()&0100 == 0 {
		t.Fatal("expected executable byspace", err)
	}
	if _, err := cmd("uninstall_cli"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("someone else"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := cmd("install_cli"); err == nil {
		t.Fatal("overwrote command")
	}
	if _, err := cmd("uninstall_cli"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p); string(got) != "someone else" {
		t.Fatal("removed command")
	}
}

func TestBySpaceNavigation(t *testing.T) {
	for _, raw := range []string{"paseo://settings", "byspace://app", "byspace://h/one/script/run", "byspace://settings/bad", "byspace://user@new"} {
		if got := desktop.Navigation(raw); got != nil {
			t.Fatal(raw, got)
		}
	}
	if got := desktop.Navigation("byspace://h/one/workspace/test%20project"); got["kind"] != "workspace" || got["workspaceId"] != "test project" {
		t.Fatal(got)
	}
	if got := desktop.Navigation("byspace://settings/general"); got["route"] != "/settings/general" {
		t.Fatal(got)
	}
}

func TestUpdateFailurePersistsDiagnosticWithoutInstalling(t *testing.T) {
	dir := desktop.TempHome(t)
	h, err := desktop.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	const app = "http://wails.localhost/"
	_, err = h.Window(func(any) {}).Invoke(t.Context(), app, app, "check_app_update", json.RawMessage(`{"intent":"manual","releaseChannel":"stable"}`))
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := desktop.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	diag, err := reopened.Window(func(any) {}).Invoke(t.Context(), app, app, "desktop_update_diagnostics", nil)
	if err != nil || diag.(map[string]any)["targetVersionError"] == nil {
		t.Fatal(diag, err)
	}
}

func TestAttachmentPreviewConfinedToDesktopStore(t *testing.T) {
	home := desktop.TempHome(t)
	h, err := desktop.New(home)
	if err != nil {
		t.Fatal(err)
	}
	w := h.Window(func(any) {})
	call := func(command string, args map[string]any) (any, error) {
		data, _ := json.Marshal(args)
		return w.Invoke(t.Context(), "http://wails.localhost", "http://wails.localhost", command, data)
	}
	got, err := call("write_attachment_base64", map[string]any{"attachmentId": "file-1", "extension": "txt", "base64": "aGk="})
	if err != nil {
		t.Fatal(err)
	}
	file := got.(map[string]any)["path"]
	data, err := call("read_file_base64", map[string]any{"path": file})
	if err != nil || data != "aGk=" {
		t.Fatal(data, err)
	}
	other := filepath.Join(home, "private.txt")
	os.WriteFile(other, []byte("private"), 0600)
	for _, command := range []string{"read_file_base64", "delete_attachment_file"} {
		if _, err := call(command, map[string]any{"path": other}); err == nil {
			t.Fatalf("unexpected %s", command)
		}
	}
	if _, err := call("delete_attachment_file", map[string]any{"path": file}); err != nil {
		t.Fatal(err)
	}
	if _, err := call("read_file_base64", map[string]any{"path": file}); err == nil {
		t.Fatal("deleted file remains")
	}
}

func TestIsolatedUpdateSourceDoesNotRedirect(t *testing.T) {
	var calls atomic.Int32
	source := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/stable/"+runtime.GOOS+"/"+runtime.GOARCH+"/latest.json" {
			t.Errorf("unexpected update path: %s", r.URL.Path)
		}
		http.Redirect(w, r, "/other", http.StatusFound)
	}))
	defer source.Close()
	oldOrigin, oldTransport := desktop.UpdateOrigin, http.DefaultTransport
	desktop.UpdateOrigin = source.URL
	http.DefaultTransport = source.Client().Transport
	defer func() { desktop.UpdateOrigin = oldOrigin; http.DefaultTransport = oldTransport }()
	dir := desktop.TempHome(t)
	h, err := desktop.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	const app = "http://wails.localhost/"
	resp, err := h.Window(func(any) {}).Invoke(t.Context(), app, app, "check_app_update", json.RawMessage(`{"intent":"manual","releaseChannel":"stable"}`))
	if err != nil || calls.Load() != 1 || resp.(map[string]any)["readyToInstall"] != false {
		t.Fatal(resp, err, calls.Load())
	}
	reopened, err := desktop.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	diag, err := reopened.Window(func(any) {}).Invoke(t.Context(), app, app, "desktop_update_diagnostics", nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(diag)
	if !strings.Contains(string(b), "302") {
		t.Fatal(string(b))
	}
}

func TestWindowsPreservesUpstreamBadgeAndMuteGates(t *testing.T) {
	h, err := desktop.New(desktop.TempHome(t))
	if err != nil {
		t.Fatal(err)
	}
	const app = "http://wails.localhost/"
	w := h.Window(func(any) { t.Fatal("unexpected native callback") })
	for _, command := range []string{"set_output_mute_desired", "setBadgeCount"} {
		if _, err := w.Invoke(t.Context(), app, app, command, json.RawMessage(`{"muted":true,"count":12}`)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWebKitSandboxDiagnostics(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("WebKit platforms")
	}
	h, err := desktop.New(desktop.TempHome(t))
	if err != nil {
		t.Fatal(err)
	}
	w := h.Window(func(any) {})
	defer w.Close()
	const app = "wails://localhost/"
	result, err := w.Invoke(t.Context(), app, app, "desktop_sandbox_diagnostics", nil)
	if err != nil || !strings.Contains(result.(map[string]any)["reason"].(string), "WebKit") {
		t.Fatal(result, err)
	}
}

func TestDesktopRejectsWrongUpdatePlatform(t *testing.T) {
	source := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"product":"BySpace","platform":"other","arch":"other","version":"9.0.0","channel":"stable"}`))
	}))
	defer source.Close()
	oldOrigin, oldTransport := desktop.UpdateOrigin, http.DefaultTransport
	desktop.UpdateOrigin = source.URL
	http.DefaultTransport = source.Client().Transport
	defer func() { desktop.UpdateOrigin = oldOrigin; http.DefaultTransport = oldTransport }()
	h, err := desktop.New(desktop.TempHome(t))
	if err != nil {
		t.Fatal(err)
	}
	w := h.Window(func(any) {})
	defer w.Close()
	const app = "wails://localhost/"
	got, err := w.Invoke(t.Context(), app, app, "check_app_update", json.RawMessage(`{"intent":"manual","releaseChannel":"stable"}`))
	if err != nil || got.(map[string]any)["latestVersion"] != nil || got.(map[string]any)["errorMessage"] == nil || got.(map[string]any)["hasUpdate"] != false {
		t.Fatal(got, err)
	}
}
