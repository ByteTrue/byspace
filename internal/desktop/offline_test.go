package desktop_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/ByteTrue/byspace/internal/desktop"
)

func TestOfflineRunningWindowsImage(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows image lock")
	}
	if os.Getenv("BYSPACE_TEST_HOLD_IMAGE") == "1" {
		var b [1]byte
		os.Stdin.Read(b[:])
		return
	}
	testOfflinePackage(t, true)
}

func TestOfflinePackageRequiresPublisherConsentAndRollback(t *testing.T) {
	testOfflinePackage(t, false)
}

func testOfflinePackage(t *testing.T, running bool) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	home := desktop.TempHome(t)
	h, err := desktop.New(home)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "updates", "stable")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	payload := []byte("isolated synthetic package, not an executable")
	sum := sha256.Sum256(payload)
	manifest := []byte(fmt.Sprintf(`{"product":"BySpace","channel":"stable","platform":%q,"arch":%q,"version":"9.0.0","sha256":"%x"}`, runtime.GOOS, runtime.GOARCH, sum))
	put := func(name string, b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	name := "byspace"
	if runtime.GOOS == "windows" {
		name = "BySpace.exe"
	}
	put("manifest.json", manifest)
	put("manifest.sig", ed25519.Sign(key, manifest))
	put(name, payload)
	w := h.Window(func(any) {})
	call := func(cmd string) map[string]any {
		t.Helper()
		reply, err := w.Invoke(t.Context(), "http://wails.localhost/", "http://wails.localhost/", cmd, json.RawMessage(`{"releaseChannel":"stable","intent":"manual"}`))
		if err != nil {
			t.Fatal(err)
		}
		return reply.(map[string]any)
	}
	if call("check_app_update")["readyToInstall"] != false {
		t.Fatal("missing key accepted")
	}
	h.Offline.PublicKey = base64.StdEncoding.EncodeToString(pub)
	put("manifest.sig", make([]byte, ed25519.SignatureSize))
	if call("check_app_update")["readyToInstall"] != false {
		t.Fatal("invalid signature accepted")
	}
	put("manifest.sig", ed25519.Sign(key, manifest))
	if got := call("check_app_update"); got["readyToInstall"] != true {
		t.Fatal(got)
	}
	if call("install_app_update")["installed"] != false {
		t.Fatal("missing confirmation")
	}

	old := filepath.Join(t.TempDir(), name)
	previous := []byte("old")
	if running {
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		previous, err = os.ReadFile(self)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(old, previous, 0600); err != nil {
		t.Fatal(err)
	}
	if running {
		cmd := exec.Command(old, "-test.run=^TestOfflineRunningWindowsImage$")
		cmd.Env = append(os.Environ(), "BYSPACE_TEST_HOLD_IMAGE=1")
		stdin, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err = cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			stdin.Close()
			if err := cmd.Wait(); err != nil {
				t.Error(err)
			}
		}()
	}
	h.Offline.Executable = old
	restarted := 0
	h.Offline.Restart = func() error { restarted++; return errors.New("fixture busy") }
	w.ConfirmUpdate = func(string) bool { return false }
	if call("install_app_update")["installed"] != false || restarted != 0 {
		t.Fatal("refusal ignored")
	}
	w.ConfirmUpdate = func(version string) bool { return version == "9.0.0" }
	put(name, []byte("different"))
	if call("install_app_update")["installed"] != false || restarted != 0 {
		t.Fatal("tampered candidate")
	}
	put(name, payload)
	if got := call("install_app_update"); got["installed"] != false || restarted != 1 {
		t.Fatal(got, restarted)
	}
	if b, _ := os.ReadFile(old); sha256.Sum256(b) != sha256.Sum256(previous) {
		t.Fatal("failed to recover prior fixture")
	}
	h.Offline.Restart = func() error { restarted++; return nil }
	if got := call("install_app_update"); got["installed"] != true || restarted != 2 {
		t.Fatal(got)
	}
	if b, _ := os.ReadFile(old); string(b) != string(payload) {
		t.Fatal("wrong staged package")
	}
	before := desktop.Version
	defer func() { desktop.Version = before }()
	desktop.Version = "9.0.0"
	if got := call("check_app_update"); got["errorMessage"] != nil || got["hasUpdate"] != false || got["readyToInstall"] != false {
		t.Fatal("installed manifest should not trigger another update", got)
	}
	if got := call("install_app_update"); got["installed"] != false || restarted != 2 {
		t.Fatal("same version reinstalled", got)
	}
	desktop.Version = "9.0.1"
	if got := call("check_app_update"); got["errorMessage"] == nil || got["hasUpdate"] != false {
		t.Fatal("downgrade accepted", got)
	}
}
