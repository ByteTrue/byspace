//go:build !windows

package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/daemon"
)

// With no daemon running for the home, install-service writes the registration the platform reads
// at login, and uninstall-service takes it away. The suite keeps the machine's own registration
// untouched (see TestMain); this test switches that gate off and points the user's home at a
// directory of its own.
func TestInstallServiceWithoutADaemonWritesTheRegistrationThePlatformReads(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("USERPROFILE", user)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(user, ".config"))
	t.Setenv(daemon.NoLoginRegistrationEnv, "")
	homeDir := filepath.Join(user, ".byspace")
	t.Setenv("BYSPACE_HOME", homeDir)

	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"daemon", "install-service", "--home", homeDir}, &out, &errOut); code != 0 {
		t.Fatalf("install-service failed (code %d): %s", code, errOut.String())
	}

	entry, err := daemon.DescribeLoginRegistration(homeDir)
	if err != nil {
		t.Fatalf("DescribeLoginRegistration: %v", err)
	}
	if entry.State != daemon.LoginRegistered {
		t.Fatalf("the home's registration is %q, want %q", entry.State, daemon.LoginRegistered)
	}
	contents, err := os.ReadFile(entry.Location)
	if err != nil {
		t.Fatalf("reading the registration: %v", err)
	}
	if !strings.Contains(string(contents), "--home") || !strings.Contains(string(contents), homeDir) {
		t.Fatalf("the registration does not start this home's daemon: %s", contents)
	}

	if code := Main("0.21.2", []string{"daemon", "uninstall-service", "--home", homeDir}, &out, &errOut); code != 0 {
		t.Fatalf("uninstall-service failed (code %d): %s", code, errOut.String())
	}

	entry, err = daemon.DescribeLoginRegistration(homeDir)
	if err != nil {
		t.Fatalf("DescribeLoginRegistration: %v", err)
	}
	if entry.State != daemon.LoginAbsent {
		t.Fatalf("the home's registration is %q, want %q", entry.State, daemon.LoginAbsent)
	}
	if _, err := os.Stat(entry.Location); !os.IsNotExist(err) {
		t.Fatalf("the registration file is still at %s", entry.Location)
	}
}

// Starting the daemon applies its start-at-login preference: while it is serving, the home is
// already registered to start at login, because that is what a home that never wrote the setting
// resolves to. The suite keeps the machine's own registration untouched (see TestMain); this test
// switches that gate off and points the user's home at a directory of its own.
func TestTheDaemonRegistersItsHomeToStartAtLoginAsItStarts(t *testing.T) {
	homeDir := isolatedDaemonHome(t)
	t.Setenv(daemon.NoLoginRegistrationEnv, "")
	addr := freeLoopbackAddr(t)

	var out, errOut bytes.Buffer
	exited := startTheDaemon(t, homeDir, addr, &out, &errOut)

	entry, err := daemon.DescribeLoginRegistration(homeDir)
	if err != nil {
		t.Fatalf("DescribeLoginRegistration: %v", err)
	}
	if entry.State != daemon.LoginRegistered {
		t.Fatalf("the home's registration is %q, want %q", entry.State, daemon.LoginRegistered)
	}

	askTheDaemonToStop(t, addr)
	awaitExit(t, exited, &errOut)
}
