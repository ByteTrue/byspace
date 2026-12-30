package daemon

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// The login registration is the one thing BySpace registers on a machine: an entry that starts a
// home's daemon when the user logs in. These tests drive it through an in-memory store, so nothing
// here writes to the machine's registry, LaunchAgents directory or autostart directory.

// memoryLoginStore is a machine's login entries kept in memory.
type memoryLoginStore struct {
	mu          sync.Mutex
	entries     map[string][]string
	switchedOff map[string]bool
}

func newMemoryLoginStore() *memoryLoginStore {
	return &memoryLoginStore{entries: map[string][]string{}, switchedOff: map[string]bool{}}
}

func (s *memoryLoginStore) Exists(label string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, found := s.entries[label]
	return found, nil
}

func (s *memoryLoginStore) Put(label string, args []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries[label] = append([]string{}, args...)
	return nil
}

func (s *memoryLoginStore) Drop(label string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.entries, label)
	return nil
}

func (s *memoryLoginStore) SwitchedOff(label string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.switchedOff[label]
}

func (s *memoryLoginStore) Location(label string) string { return "memory:" + label }

func (s *memoryLoginStore) snapshot() map[string][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string][]string, len(s.entries))
	for label, args := range s.entries {
		out[label] = append([]string{}, args...)
	}
	return out
}

// userHome points the platform's idea of the user's home at a temporary directory, so the default
// home (~/.byspace) is a directory the test owns.
func userHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	return dir
}

// Registering a home makes the machine start the running executable for that home at login. The
// entry names no subcommand, because running the executable is the daemon.
func TestRegisterRefusesDevelopmentMode(t *testing.T) {
	t.Setenv("BYSPACE_DEV_MODE", "1")
	store := newMemoryLoginStore()
	registrar := Registrar{
		Store:      store,
		Executable: func() (string, error) { return filepath.Join("opt", "byspace", "byspace"), nil },
	}
	err := registrar.Register(t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "development") {
		t.Fatalf("Register in development mode = %v, want development-mode refusal", err)
	}
	if entries := store.snapshot(); len(entries) != 0 {
		t.Fatalf("development mode created a login entry: %v", entries)
	}
}

func TestRegisteringAHomeStartsTheRunningExecutableAtLogin(t *testing.T) {
	home := filepath.Join(userHome(t), ".byspace")
	store := newMemoryLoginStore()
	registrar := Registrar{
		Store:      store,
		Executable: func() (string, error) { return filepath.Join("opt", "byspace", "byspace"), nil },
	}

	if err := registrar.Register(home); err != nil {
		t.Fatalf("Register: %v", err)
	}

	entry, err := registrar.Entry(home)
	if err != nil {
		t.Fatalf("Entry: %v", err)
	}
	entries := store.snapshot()
	if len(entries) != 1 {
		t.Fatalf("login entries = %v, want exactly the one this home registered", entries)
	}
	want := []string{filepath.Join("opt", "byspace", "byspace"), "--home", home}
	if got := entries[entry.Label]; !reflect.DeepEqual(got, want) {
		t.Fatalf("entry %q = %v, want %v", entry.Label, got, want)
	}
	if entry.State != LoginRegistered {
		t.Fatalf("state = %q, want %q", entry.State, LoginRegistered)
	}
}

// Every home has an entry of its own. A second home - a development checkout, a throwaway
// installation - never overwrites the registration of the packaged home.
func TestEveryHomeHasItsOwnEntry(t *testing.T) {
	user := userHome(t)
	packaged := filepath.Join(user, ".byspace")
	dev := filepath.Join(user, "workspace", "byspace", ".dev", "byspace-home")
	store := newMemoryLoginStore()
	registrar := Registrar{
		Store:      store,
		Executable: func() (string, error) { return filepath.Join("opt", "byspace", "byspace"), nil },
	}

	if err := registrar.Register(packaged); err != nil {
		t.Fatalf("Register(packaged): %v", err)
	}
	if err := registrar.Register(dev); err != nil {
		t.Fatalf("Register(dev): %v", err)
	}

	packagedEntry, err := registrar.Entry(packaged)
	if err != nil {
		t.Fatalf("Entry(packaged): %v", err)
	}
	devEntry, err := registrar.Entry(dev)
	if err != nil {
		t.Fatalf("Entry(dev): %v", err)
	}
	if packagedEntry.Label == devEntry.Label {
		t.Fatalf("both homes registered %q, want an entry per home", packagedEntry.Label)
	}
	entries := store.snapshot()
	if len(entries) != 2 {
		t.Fatalf("login entries = %v, want one per home", entries)
	}
	if got, want := entries[packagedEntry.Label], []string{filepath.Join("opt", "byspace", "byspace"), "--home", packaged}; !reflect.DeepEqual(got, want) {
		t.Fatalf("the packaged home's entry = %v, want %v", got, want)
	}
	if got, want := entries[devEntry.Label], []string{filepath.Join("opt", "byspace", "byspace"), "--home", dev}; !reflect.DeepEqual(got, want) {
		t.Fatalf("the development home's entry = %v, want %v", got, want)
	}

	// A development daemon that registers again - from another build, with another executable -
	// rewrites its own entry and leaves the packaged home's alone.
	other := Registrar{
		Store:      store,
		Executable: func() (string, error) { return filepath.Join("workspace", "byspace", ".dev", "bin", "byspace"), nil },
	}
	if err := other.Register(dev); err != nil {
		t.Fatalf("Register(dev) from the development build: %v", err)
	}
	entries = store.snapshot()
	if got, want := entries[packagedEntry.Label], []string{filepath.Join("opt", "byspace", "byspace"), "--home", packaged}; !reflect.DeepEqual(got, want) {
		t.Fatalf("the development home overwrote the packaged home's entry: %v, want %v", got, want)
	}
}

// A registration that points at a path that is gone, or at a subcommand that no longer exists,
// would start nothing at the next login. Registering replaces it with the running executable.
func TestRegisteringReplacesAStaleEntry(t *testing.T) {
	home := filepath.Join(userHome(t), ".byspace")
	store := newMemoryLoginStore()
	registrar := Registrar{
		Store:      store,
		Executable: func() (string, error) { return filepath.Join("opt", "byspace", "byspace"), nil },
	}
	entry, err := registrar.Entry(home)
	if err != nil {
		t.Fatalf("Entry: %v", err)
	}
	store.entries[entry.Label] = []string{filepath.Join("Users", "byte", "app", "Tools", "byspace-windows-amd64.exe"), "tray"}

	if err := registrar.Register(home); err != nil {
		t.Fatalf("Register: %v", err)
	}

	want := []string{filepath.Join("opt", "byspace", "byspace"), "--home", home}
	if got := store.snapshot()[entry.Label]; !reflect.DeepEqual(got, want) {
		t.Fatalf("the stale entry still reads %v, want %v", got, want)
	}
}

// Removing a registration takes away that home's entry and nothing else, and removing one that is
// not there is not an error.
func TestUnregisteringRemovesOnlyThatHomesEntry(t *testing.T) {
	user := userHome(t)
	packaged := filepath.Join(user, ".byspace")
	dev := filepath.Join(user, "workspace", "byspace", ".dev", "byspace-home")
	store := newMemoryLoginStore()
	registrar := Registrar{
		Store:      store,
		Executable: func() (string, error) { return filepath.Join("opt", "byspace", "byspace"), nil },
	}
	if err := registrar.Register(packaged); err != nil {
		t.Fatalf("Register(packaged): %v", err)
	}
	if err := registrar.Register(dev); err != nil {
		t.Fatalf("Register(dev): %v", err)
	}

	if err := registrar.Unregister(dev); err != nil {
		t.Fatalf("Unregister(dev): %v", err)
	}

	packagedEntry, err := registrar.Entry(packaged)
	if err != nil {
		t.Fatalf("Entry(packaged): %v", err)
	}
	devEntry, err := registrar.Entry(dev)
	if err != nil {
		t.Fatalf("Entry(dev): %v", err)
	}
	if packagedEntry.State != LoginRegistered {
		t.Fatalf("the packaged home's entry is %q, want it untouched", packagedEntry.State)
	}
	if devEntry.State != LoginAbsent {
		t.Fatalf("the development home's entry is %q, want it removed", devEntry.State)
	}
	if entries := store.snapshot(); len(entries) != 1 {
		t.Fatalf("login entries = %v, want only the packaged home's", entries)
	}
	if err := registrar.Unregister(dev); err != nil {
		t.Fatalf("Unregister(dev) a second time: %v", err)
	}
}

// An entry the platform's own startup settings switched off is reported as it is: the daemon
// says what the machine does rather than what it wrote.
func TestAnEntryThePlatformSwitchedOffIsReportedAsSwitchedOff(t *testing.T) {
	home := filepath.Join(userHome(t), ".byspace")
	store := newMemoryLoginStore()
	registrar := Registrar{
		Store:      store,
		Executable: func() (string, error) { return filepath.Join("opt", "byspace", "byspace"), nil },
	}
	if err := registrar.Register(home); err != nil {
		t.Fatalf("Register: %v", err)
	}
	entry, err := registrar.Entry(home)
	if err != nil {
		t.Fatalf("Entry: %v", err)
	}

	store.switchedOff[entry.Label] = true

	after, err := registrar.Entry(home)
	if err != nil {
		t.Fatalf("Entry: %v", err)
	}
	if after.State != LoginSwitchedOff {
		t.Fatalf("state = %q, want %q", after.State, LoginSwitchedOff)
	}
}

// legacyServiceDefinition is a service definition as older builds installed it for a home.
func legacyServiceDefinition(home string) string {
	return "# Written by byspace daemon install\n" +
		"[Service]\nExecStart=\"/usr/local/bin/byspace\" \"--home\" \"" + home + "\"\n"
}

// installedLegacyService writes a service definition older builds installed for a home, and the
// link that makes it start at login, into a directory of its own.
func installedLegacyService(t *testing.T, definition string) LegacyService {
	t.Helper()
	dir := t.TempDir()
	svc := LegacyService{
		Definition: filepath.Join(dir, "byspace.service"),
		Enabled:    filepath.Join(dir, "default.target.wants", "byspace.service"),
	}
	writeLegacyFile(t, svc.Definition, definition)
	writeEnablement(t, svc.Enabled, svc.Definition)
	return svc
}

func writeLegacyFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}

func legacyFileExists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	return err == nil
}

// Older builds installed a second registration on the same machine: a launchd job or a systemd
// unit that ran the daemon as a service. Applying a preference takes that definition away when it
// is one of theirs for this home, whichever way the preference goes.
func TestApplyingRemovesTheServiceDefinitionOlderBuildsInstalled(t *testing.T) {
	applies := []struct {
		name  string
		apply func(Registrar, string) error
	}{
		{"registering", Registrar.Register},
		{"removing", Registrar.Unregister},
	}
	for _, apply := range applies {
		t.Run(apply.name, func(t *testing.T) {
			home := filepath.Join(userHome(t), ".byspace")
			store := newMemoryLoginStore()
			legacy := installedLegacyService(t, legacyServiceDefinition(home))
			registrar := Registrar{
				Store:          store,
				Executable:     func() (string, error) { return filepath.Join("opt", "byspace", "byspace"), nil },
				LegacyServices: []LegacyService{legacy},
				// Not under a service manager. A runner that starts its jobs through systemd would
				// otherwise look supervised, and a supervised process keeps the definition its
				// manager restarts it with — which the test below is not about.
				Supervised: func() bool { return false },
			}

			if err := apply.apply(registrar, home); err != nil {
				t.Fatalf("apply: %v", err)
			}

			if legacyFileExists(t, legacy.Definition) {
				t.Fatalf("the service definition older builds installed for this home is still at %s", legacy.Definition)
			}
			if legacyFileExists(t, legacy.Enabled) {
				t.Fatalf("the link that started the older service at login is still at %s", legacy.Enabled)
			}
		})
	}
}

// A definition that is not this home's registration stays where it is: another home's service,
// and a unit the operator wrote for their own service manager.
func TestAServiceDefinitionThatIsNotThisHomesIsLeftAlone(t *testing.T) {
	user := userHome(t)
	home := filepath.Join(user, ".byspace")
	other := filepath.Join(user, "workspace", ".dev", "byspace-home")
	definitions := map[string]string{
		"another home's service":      legacyServiceDefinition(other),
		"an operator's own unit":      "[Service]\nExecStart=\"/usr/local/bin/byspace\" \"--home\" \"" + home + "\"\n",
		"a definition without a home": "# Written by byspace daemon install\n[Service]\nExecStart=\"/usr/local/bin/byspace\"\n",
		// The path of a home that merely starts or ends with this home's path is not this home's path.
		"a home whose path starts with this home's": legacyServiceDefinition(home + "-dev"),
		"a home whose path ends with this home's":   legacyServiceDefinition(filepath.Join("elsewhere", home)),
	}
	for name, definition := range definitions {
		t.Run(name, func(t *testing.T) {
			store := newMemoryLoginStore()
			legacy := installedLegacyService(t, definition)
			registrar := Registrar{
				Store:          store,
				Executable:     func() (string, error) { return filepath.Join("opt", "byspace", "byspace"), nil },
				LegacyServices: []LegacyService{legacy},
			}

			if err := registrar.Register(home); err != nil {
				t.Fatalf("Register: %v", err)
			}

			if !legacyFileExists(t, legacy.Definition) || !legacyFileExists(t, legacy.Enabled) {
				t.Fatalf("a definition that is not this home's registration was removed")
			}
		})
	}
}

// A service manager that supervises this process needs its definition to restart it. What would
// start it at the next login is the link, and that goes either way: the registration is gone, and
// the process the manager owns can still be restarted.
func TestASupervisedProcessKeepsTheDefinitionItsManagerRestartsItWith(t *testing.T) {
	home := filepath.Join(userHome(t), ".byspace")
	store := newMemoryLoginStore()
	legacy := installedLegacyService(t, legacyServiceDefinition(home))
	registrar := Registrar{
		Store:          store,
		Executable:     func() (string, error) { return filepath.Join("opt", "byspace", "byspace"), nil },
		LegacyServices: []LegacyService{legacy},
		Supervised:     func() bool { return true },
	}

	if err := registrar.Register(home); err != nil {
		t.Fatalf("Register: %v", err)
	}

	if !legacyFileExists(t, legacy.Definition) {
		t.Fatal("the definition the supervising manager restarts this process with was removed")
	}
	if legacyFileExists(t, legacy.Enabled) {
		t.Fatalf("the link that would start the supervised service at login is still at %s", legacy.Enabled)
	}
}

// startStandingInProcess starts a real process that stands in for the daemon a registration
// started, and returns its pid.
func startStandingInProcess(t *testing.T) int {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestLoginRegistrationStandingInProcess$")
	cmd.Env = append(os.Environ(), "BYSPACE_TEST_STAND_IN_PROCESS=1")
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting the stand-in process: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd.Process.Pid
}

// TestLoginRegistrationStandingInProcess is the stand-in for a daemon a registration started. It
// is not a test: it runs only when the test above starts it.
func TestLoginRegistrationStandingInProcess(t *testing.T) {
	if os.Getenv("BYSPACE_TEST_STAND_IN_PROCESS") != "1" {
		return
	}
	time.Sleep(time.Minute)
}

// Removing a registration leaves the daemon it belongs to running. The ways to stop a process
// from here are the platform's own commands and the home's pid lock, so this records a real
// process in the lock, puts stand-ins for those commands on PATH, and removes the registration.
func TestRemovingARegistrationLeavesTheRunningProcessAlone(t *testing.T) {
	home := filepath.Join(userHome(t), ".byspace")
	running := startStandingInProcess(t)
	if err := WritePIDLock(home, PIDLockInfo{PID: running}); err != nil {
		t.Fatal(err)
	}
	ran := fakePlatformCommands(t)
	store := newMemoryLoginStore()
	registrar := Registrar{
		Store:          store,
		Executable:     func() (string, error) { return filepath.Join("opt", "byspace", "byspace"), nil },
		LegacyServices: []LegacyService{installedLegacyService(t, legacyServiceDefinition(home))},
	}
	if err := registrar.Register(home); err != nil {
		t.Fatalf("Register: %v", err)
	}

	if err := registrar.Unregister(home); err != nil {
		t.Fatalf("Unregister: %v", err)
	}

	if !ProcessAlive(running) {
		t.Fatal("removing the registration stopped the process this home's pid lock points at")
	}
	if _, err := os.Stat(ran); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("applying the preference ran a platform command")
	}
	entry, err := registrar.Entry(home)
	if err != nil {
		t.Fatalf("Entry: %v", err)
	}
	if entry.State != LoginAbsent {
		t.Fatalf("state = %q, want %q", entry.State, LoginAbsent)
	}
}

// The file a platform reads at login starts exactly what was registered - the running executable,
// the home it serves, and no subcommand - and removing it leaves nothing behind.
func TestTheFileAPlatformReadsAtLoginStartsWhatWasRegistered(t *testing.T) {
	stores := map[string]LoginStore{
		"a LaunchAgent":      fileLoginStore{dir: t.TempDir(), suffix: ".plist", render: renderLaunchAgent},
		"an autostart entry": fileLoginStore{dir: t.TempDir(), suffix: ".desktop", render: renderAutostartEntry},
	}
	args := []string{"/opt/By Space/byspace", "--home", "/home/u/.byspace"}
	for name, store := range stores {
		t.Run(name, func(t *testing.T) {
			label := "com.bytetrue.byspace.a1b2c3d4"
			if exists, err := store.Exists(label); err != nil || exists {
				t.Fatalf("Exists before registering = (%v, %v), want (false, nil)", exists, err)
			}

			if err := store.Put(label, args); err != nil {
				t.Fatalf("Put: %v", err)
			}

			if exists, err := store.Exists(label); err != nil || !exists {
				t.Fatalf("Exists after registering = (%v, %v), want (true, nil)", exists, err)
			}
			contents, err := os.ReadFile(store.Location(label))
			if err != nil {
				t.Fatalf("reading the entry: %v", err)
			}
			for _, want := range []string{label, args[0], "--home", args[2]} {
				if !strings.Contains(string(contents), want) {
					t.Fatalf("the entry does not carry %q: %s", want, contents)
				}
			}
			if store.SwitchedOff(label) {
				t.Fatal("a file the platform reads at login was reported as switched off")
			}

			if err := store.Drop(label); err != nil {
				t.Fatalf("Drop: %v", err)
			}
			if exists, err := store.Exists(label); err != nil || exists {
				t.Fatalf("Exists after removing = (%v, %v), want (false, nil)", exists, err)
			}
			if err := store.Drop(label); err != nil {
				t.Fatalf("Dropping an entry that is not there: %v", err)
			}
		})
	}
}

// A Windows Run value holds one command line. The shell that reads it splits it back into the
// registered arguments, so every argument is quoted.
func TestTheRunValueQuotesEveryArgument(t *testing.T) {
	got := renderRunCommand([]string{`C:\Program Files\BySpace\byspace.exe`, "--home", `C:\Users\me\.byspace`})
	want := `"C:\Program Files\BySpace\byspace.exe" "--home" "C:\Users\me\.byspace"`
	if got != want {
		t.Fatalf("command line = %s, want %s", got, want)
	}
}

// A registration that starts BySpace.app tells macOS which app it belongs to, so the login item
// is shown as BySpace's rather than as an unknown program.
func TestALaunchAgentForAnAppBundleNamesTheBundle(t *testing.T) {
	contents := filepath.Join(t.TempDir(), "BySpace.app", "Contents")
	exe := filepath.Join(contents, "MacOS", "byspace")
	writeLegacyFile(t, filepath.Join(contents, "Info.plist"),
		`<key>CFBundleIdentifier</key><string>cc.cd.byspace</string>`)

	plist := string(renderLaunchAgent("com.bytetrue.byspace", []string{exe, "--home", filepath.Join("home", "u", ".byspace")}))

	if !strings.Contains(plist, "<key>AssociatedBundleIdentifiers</key>") || !strings.Contains(plist, "cc.cd.byspace") {
		t.Fatalf("the LaunchAgent does not name the app bundle: %s", plist)
	}
}

// The default home keeps the entry name older builds registered, so an existing registration is
// healed rather than orphaned by a second entry. Another home's name is its own, and the same
// home always gets the same name.
func TestTheDefaultHomeKeepsTheEntryNameOlderBuildsRegistered(t *testing.T) {
	names := map[string]string{
		"windows": "BySpace",
		"darwin":  "com.bytetrue.byspace",
		"linux":   "byspace",
	}
	want, known := names[runtime.GOOS]
	if !known {
		want = "byspace"
	}
	user := userHome(t)

	if got := loginEntryName(filepath.Join(user, ".byspace")); got != want {
		t.Fatalf("the default home's entry name = %q, want %q", got, want)
	}
	other := loginEntryName(filepath.Join(user, "workspace", ".dev", "byspace-home"))
	if other == want || !strings.HasPrefix(other, want) {
		t.Fatalf("another home's entry name = %q, want a name of its own derived from %q", other, want)
	}
	if again := loginEntryName(filepath.Join(user, "workspace", ".dev", "byspace-home")); again != other {
		t.Fatalf("the same home got two entry names: %q and %q", other, again)
	}
}

func (s *memoryLoginStore) Snapshot(label string) (func() error, error) {
	s.mu.Lock()
	args, present := s.entries[label]
	off := s.switchedOff[label]
	s.mu.Unlock()
	return func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if present {
			s.entries[label] = args
		} else {
			delete(s.entries, label)
		}
		s.switchedOff[label] = off
		return nil
	}, nil
}
