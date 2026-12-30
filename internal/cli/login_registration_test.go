package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/server"
	"github.com/ByteTrue/byspace/internal/store"
)

// Start at login and the installed service are one registration, and the CLI is a door onto it:
// install-service and uninstall-service ask the daemon that owns the home to set its preference,
// and render what it answers.

// errRefusedRegistration is why a machine refuses a registration.
var errRefusedRegistration = errors.New("move BySpace.app to /Applications first")

// registrationDaemon is an isolated in-process daemon whose login registration is recorded
// instead of being written to the machine.
type registrationDaemon struct {
	srv     *server.Server
	addr    string
	home    string
	refuse  error
	mu      sync.Mutex
	applied []bool
}

func startRegistrationDaemon(t *testing.T) *registrationDaemon {
	t.Helper()
	return startRegistrationDaemonAt(t, daemonHome(t))
}

func startRegistrationDaemonAt(t *testing.T, homeDir string) *registrationDaemon {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_HOME", homeDir)
	srv, err := server.New(isolatedCLIServerOptions(t, server.Options{HomeDir: homeDir, Version: "0.21.2"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	d := &registrationDaemon{home: homeDir, srv: srv}
	srv.SetStartAtLoginApplier(func(enabled bool, persist func() error) error {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.applied = append(d.applied, enabled)
		if d.refuse != nil {
			return d.refuse
		}
		return persist()
	})
	host := httptest.NewServer(srv)
	t.Cleanup(host.Close)
	d.addr = strings.TrimPrefix(host.URL, "http://")
	// This daemon is the only one the CLI may dial: an address it cannot reach must never fall
	// through to the daemon on the default port.
	t.Setenv("BYSPACE_HOST", d.addr)
	owner, err := daemon.AcquirePIDLock(homeDir, daemon.PIDLockInfo{PID: os.Getpid(), Listen: &d.addr})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { daemon.RemovePID(homeDir, owner) })
	return d
}

func (d *registrationDaemon) asks() []bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]bool{}, d.applied...)
}

// install-service registers the home by asking the daemon that owns it, and says what the machine
// will do.
func TestInstallServiceAsksTheDaemonToRegisterTheHome(t *testing.T) {
	d := startRegistrationDaemon(t)

	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"daemon", "install-service", "--home", d.home, "--addr", d.addr}, &out, &errOut); code != 0 {
		t.Fatalf("install-service failed (code %d): %s", code, errOut.String())
	}

	if got := d.asks(); !reflect.DeepEqual(got, []bool{true}) {
		t.Fatalf("the daemon was asked to start at login %v, want once with true", got)
	}
	if !strings.Contains(out.String(), "the daemon starts at login") {
		t.Fatalf("output = %q, want it to say the daemon starts at login", out.String())
	}
}

// uninstall-service removes the registration by asking the daemon that owns the home.
func TestUninstallServiceAsksTheDaemonToRemoveTheRegistration(t *testing.T) {
	d := startRegistrationDaemon(t)

	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"daemon", "uninstall-service", "--home", d.home, "--addr", d.addr}, &out, &errOut); code != 0 {
		t.Fatalf("uninstall-service failed (code %d): %s", code, errOut.String())
	}

	if got := d.asks(); !reflect.DeepEqual(got, []bool{false}) {
		t.Fatalf("the daemon was asked to start at login %v, want once with false", got)
	}
	if !strings.Contains(out.String(), "login registration removed") {
		t.Fatalf("output = %q, want it to say the registration was removed", out.String())
	}
}

// A registration the machine refuses is reported with the daemon's reason, and the command fails.
func TestInstallServiceReportsARegistrationTheMachineRefuses(t *testing.T) {
	d := startRegistrationDaemon(t)
	d.refuse = errRefusedRegistration

	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"daemon", "install-service", "--home", d.home, "--addr", d.addr}, &out, &errOut); code == 0 {
		t.Fatalf("install-service succeeded although the machine refused: %q", out.String())
	}

	if !strings.Contains(errOut.String(), errRefusedRegistration.Error()) {
		t.Fatalf("stderr = %q, want the reason the machine refused", errOut.String())
	}
}

// With no daemon running for the home there is nobody to ask, so the command registers the home
// itself and stores the preference the daemon reads the next time it starts. The registration
// itself is inert under the suite (see TestMain), which is what keeps this off the machine.
func TestInstallServiceWithoutADaemonStoresThePreferenceTheDaemonReadsAtStart(t *testing.T) {
	homeDir := t.TempDir()
	t.Setenv("BYSPACE_HOME", homeDir)

	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"daemon", "install-service", "--home", homeDir}, &out, &errOut); code != 0 {
		t.Fatalf("install-service failed (code %d): %s", code, errOut.String())
	}

	if got := store.New(homeDir).LoadDaemonConfig()["startAtLogin"]; got != true {
		t.Fatalf("the stored preference = %v, want true", got)
	}
	if code := Main("0.21.2", []string{"daemon", "uninstall-service", "--home", homeDir}, &out, &errOut); code != 0 {
		t.Fatalf("uninstall-service failed (code %d): %s", code, errOut.String())
	}
	if got := store.New(homeDir).LoadDaemonConfig()["startAtLogin"]; got != false {
		t.Fatalf("the stored preference = %v, want false", got)
	}
}

// service-status renders what the machine does for a home at login.
func TestServiceStatusRendersTheRegistrationOfAHome(t *testing.T) {
	homeDir := t.TempDir()
	t.Setenv("BYSPACE_HOME", homeDir)

	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"daemon", "service-status", "--home", homeDir, "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("service-status failed (code %d): %s", code, errOut.String())
	}

	var status map[string]any
	if err := json.Unmarshal(out.Bytes(), &status); err != nil {
		t.Fatalf("service-status --json printed %q: %v", out.String(), err)
	}
	if status["registered"] != false || status["state"] != string(daemon.LoginAbsent) {
		t.Fatalf("status = %v, want a home nothing registered", status)
	}
	if label, _ := status["label"].(string); label == "" {
		t.Fatalf("status = %v, want the name the home's entry would have", status)
	}
}
