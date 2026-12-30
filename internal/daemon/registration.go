package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/ByteTrue/byspace/internal/home"
)

// The login registration: the one thing BySpace registers on a machine, so that a home's daemon
// starts when the user logs in.
//
// Start-at-login and the installed service used to be two registrations - a login item and a
// launchd job or systemd unit - that could both exist without knowing about each other. They are
// one registration now: a single entry per home, named after the home, that starts the running
// executable with no subcommand. Applying a preference writes or deletes that entry and nothing
// else: it never asks the platform to start or stop anything, so a registration can change while
// the daemon it belongs to keeps running.

// NoLoginRegistrationEnv keeps a daemon a test suite starts from writing the machine's login
// registration. The suite drives the real entry point, and a registration written from a
// throwaway home would outlive the test that made it.
const NoLoginRegistrationEnv = "BYSPACE_NO_LOGIN_REGISTRATION"

// legacyInstallMarker is the comment every service definition BySpace installed carries.
const legacyInstallMarker = "Written by byspace daemon install"

// LoginState is what the machine currently does for a home at login.
type LoginState string

const (
	// LoginAbsent means nothing is registered for the home.
	LoginAbsent LoginState = "absent"
	// LoginRegistered means the home's entry is in place and the platform honours it.
	LoginRegistered LoginState = "registered"
	// LoginSwitchedOff means the entry is in place but the platform's own startup settings
	// switched it off.
	LoginSwitchedOff LoginState = "switched-off"
)

// LoginStore is where one platform keeps the entries that start a program at login.
type LoginStore interface {
	// Snapshot returns a function restoring this entry, including startup overrides.
	Snapshot(label string) (func() error, error)
	// Exists reports whether the entry is there.
	Exists(label string) (bool, error)
	// Put writes the entry so that login starts args, replacing whatever the entry held.
	Put(label string, args []string) error
	// Drop removes the entry. An entry that is not there is not an error.
	Drop(label string) error
	// SwitchedOff reports whether the platform's own startup settings disabled the entry.
	SwitchedOff(label string) bool
	// Location describes where the entry lives, for a human.
	Location(label string) string
}

// LoginEntry describes a home's login registration.
type LoginEntry struct {
	// Label is the entry's name: a launchd label, a registry value name or an autostart file name.
	Label string
	// Location is where the entry lives, for a human.
	Location string
	// State is what the machine currently does for the home.
	State LoginState
}

// Registrar applies a home's start-at-login preference to a machine. The zero value is not usable:
// Store has to say where entries live. The package-level functions use the platform's own store.
type Registrar struct {
	// Store is where login entries live.
	Store LoginStore
	// Executable resolves the program a registration starts. Nil means the running executable.
	Executable func() (string, error)
	// LegacyServices are the service definitions older builds installed, which this registration
	// replaced. Nil means none.
	LegacyServices []LegacyService
	// Supervised reports whether a service manager owns this process. Nil means the environment's.
	Supervised func() bool
}

func (r Registrar) executable() (string, error) {
	if r.Executable != nil {
		return r.Executable()
	}
	return registrationExecutable()
}

func (r Registrar) supervised() bool {
	if r.Supervised != nil {
		return r.Supervised()
	}
	return Supervised()
}

// removeLegacyServices takes away the service definitions older builds installed for a home.
func (r Registrar) removeLegacyServices(homeDir string) error {
	supervised := r.supervised()
	for _, legacy := range r.LegacyServices {
		// A manager that supervises this process needs the definition to restart it. What would
		// start it at the next login is the link, and that goes either way.
		if _, err := legacy.removeFor(homeDir, supervised && legacy.Enabled != ""); err != nil {
			return err
		}
	}
	return nil
}

// Register makes the machine start this home's daemon at login, replacing whatever the home's
// entry held.
func (r Registrar) Register(homeDir string) error {
	if home.DevMode() {
		return fmt.Errorf("start at login is disabled in development mode")
	}
	exe, err := r.executable()
	if err != nil {
		return err
	}
	if err := r.Store.Put(loginEntryName(homeDir), []string{exe, "--home", homeDir}); err != nil {
		return err
	}
	return r.removeLegacyServices(homeDir)
}

// Unregister takes away this home's login entry. The daemon it belongs to keeps running:
// removing a registration never starts or stops anything.
func (r Registrar) Unregister(homeDir string) error {
	if err := r.Store.Drop(loginEntryName(homeDir)); err != nil {
		return err
	}
	return r.removeLegacyServices(homeDir)
}

// Entry reports what the machine currently does for a home at login.
func (r Registrar) Entry(homeDir string) (LoginEntry, error) {
	label := loginEntryName(homeDir)
	entry := LoginEntry{Label: label, Location: r.Store.Location(label), State: LoginAbsent}
	exists, err := r.Store.Exists(label)
	if err != nil {
		return entry, err
	}
	if !exists {
		return entry, nil
	}
	entry.State = LoginRegistered
	if r.Store.SwitchedOff(label) {
		entry.State = LoginSwitchedOff
	}
	return entry, nil
}

// SetLoginRegistration makes the machine's login registration for a home match the preference.
func SetLoginRegistration(homeDir string, enabled bool, persist func() error) error {
	registrar, err := platformRegistrar()
	if err != nil {
		return err
	}
	return registrar.Change(homeDir, enabled, persist)
}

// DescribeLoginRegistration reports what the machine currently does for a home at login.
func DescribeLoginRegistration(homeDir string) (LoginEntry, error) {
	registrar, err := platformRegistrar()
	if err != nil {
		return LoginEntry{}, err
	}
	return registrar.Entry(homeDir)
}

func platformRegistrar() (Registrar, error) {
	if os.Getenv(NoLoginRegistrationEnv) == "1" {
		return Registrar{Store: inertLoginStore{}}, nil
	}
	store, err := platformLoginStore()
	if err != nil {
		return Registrar{}, err
	}
	return Registrar{Store: store, LegacyServices: platformLegacyServices()}, nil
}

// inertLoginStore is a machine with no login entries, for a daemon that must not write any.
type inertLoginStore struct{}

func (inertLoginStore) Exists(string) (bool, error) { return false, nil }
func (inertLoginStore) Put(string, []string) error  { return nil }
func (inertLoginStore) Drop(string) error           { return nil }
func (inertLoginStore) SwitchedOff(string) bool     { return false }
func (inertLoginStore) Location(string) string      { return "" }

// loginEntryName is the name of a home's login entry.
//
// The default home keeps the name older builds used, so an existing registration is healed instead
// of being orphaned by a second entry. Every other home gets a name of its own derived from its
// path, so a development home can never overwrite the registration of the packaged one.
func loginEntryName(homeDir string) string {
	base, separator := loginEntryBase()
	if isDefaultHome(homeDir) {
		return base
	}
	return base + separator + homeKey(homeDir)
}

// isDefaultHome reports whether a home is the one a packaged BySpace uses: ~/.byspace.
func isDefaultHome(homeDir string) bool {
	userHome, err := userHomeDir()
	if err != nil {
		return false
	}
	return samePath(filepath.Join(userHome, ".byspace"), homeDir)
}

// homeKey is a short, stable identifier for a home's path.
func homeKey(homeDir string) string {
	sum := sha256.Sum256([]byte(cleanPath(homeDir)))
	return hex.EncodeToString(sum[:4])
}

func cleanPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(p)
}

// samePath compares two paths the way the filesystem does: case-insensitively where the platform's
// paths are.
func samePath(a, b string) bool {
	a, b = cleanPath(a), cleanPath(b)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// LegacyService is a service definition older builds installed for a home, back when start at
// login and the installed service were two registrations.
type LegacyService struct {
	// Definition is the plist or unit file the older build wrote.
	Definition string
	// Enabled is the file that makes the definition start at login, where the platform needs one:
	// a systemd unit is enabled by a link, while a LaunchAgent is its own registration. Empty
	// otherwise.
	Enabled string
}

// removeFor takes away what older builds installed for a home, when the definition on disk is one
// of theirs for this home, and reports whether it removed anything. keepDefinition leaves the
// definition in place for a service manager that is still supervising this process, and drops only
// what would start it at the next login.
//
// It only deletes files. Nothing here asks launchd, systemd or anything else to stop a process:
// removing a registration leaves the daemon it belongs to running.
func (l LegacyService) removeFor(homeDir string, keepDefinition bool) (bool, error) {
	removed := false
	definitionIsThisHomes := false
	switch definition, err := os.ReadFile(l.Definition); {
	case err == nil:
		definitionIsThisHomes = legacyDefinitionNamesHome(string(definition), homeDir)
	case !os.IsNotExist(err):
		return false, err
	}
	if l.Enabled != "" {
		// A link whose target is gone starts nothing, so it goes with the definition it enabled.
		startsThisHome := true
		switch enabled, err := os.ReadFile(l.Enabled); {
		case err == nil:
			startsThisHome = legacyDefinitionNamesHome(string(enabled), homeDir)
		case !os.IsNotExist(err):
			return removed, err
		}
		if _, err := os.Lstat(l.Enabled); err == nil && startsThisHome {
			if err := os.Remove(l.Enabled); err != nil && !os.IsNotExist(err) {
				return removed, err
			}
			removed = true
		} else if err != nil && !os.IsNotExist(err) {
			return removed, err
		}
	}
	if definitionIsThisHomes && !keepDefinition {
		if err := os.Remove(l.Definition); err != nil && !os.IsNotExist(err) {
			return removed, err
		}
		removed = true
	}
	return removed, nil
}

// legacyDefinitionNamesHome reports whether a service definition is one BySpace installed, and
// for this home. A definition that names another home, and one the operator wrote for their own
// service manager, are not this home's registration.
func legacyDefinitionNamesHome(definition, homeDir string) bool {
	if !strings.Contains(definition, legacyInstallMarker) || !strings.Contains(definition, "--home") {
		return false
	}
	// The path reaches the file the way each renderer wrote it: verbatim, quoted for a unit, or
	// escaped for a plist.
	for _, form := range []string{homeDir, unitQuote(homeDir), html.EscapeString(homeDir)} {
		if carriesWholeArgument(definition, form) {
			return true
		}
	}
	return false
}

// carriesWholeArgument reports whether text carries path as a whole argument, so a home is never
// found inside another one whose path merely starts or ends with it.
func carriesWholeArgument(text, path string) bool {
	if path == "" {
		return false
	}
	const boundary = `"'<= 	
`
	for from := 0; from+len(path) <= len(text); {
		at := strings.Index(text[from:], path)
		if at < 0 {
			return false
		}
		start := from + at
		end := start + len(path)
		startsArgument := start == 0 || strings.IndexByte(boundary, text[start-1]) >= 0
		endsArgument := end == len(text) || strings.IndexByte(boundary, text[end]) >= 0
		if startsArgument && endsArgument {
			return true
		}
		from = start + 1
	}
	return false
}

// fileLoginStore keeps one file per entry in a directory the platform reads at login. macOS and
// every other platform differ only in the file's suffix and in what goes inside it.
type fileLoginStore struct {
	dir    string
	suffix string
	render func(label string, args []string) []byte
}

func (s fileLoginStore) path(label string) string {
	return filepath.Join(s.dir, label+s.suffix)
}

func (s fileLoginStore) Exists(label string) (bool, error) {
	switch _, err := os.Stat(s.path(label)); {
	case err == nil:
		return true, nil
	case os.IsNotExist(err):
		return false, nil
	default:
		return false, err
	}
}

func (s fileLoginStore) Put(label string, args []string) error {
	path := s.path(label)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return home.WriteAtomic(path, s.render(label, args), 0o644)
}

func (s fileLoginStore) Drop(label string) error {
	if err := os.Remove(s.path(label)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// SwitchedOff is always false: a file the platform reads at login has no switch of its own.
func (s fileLoginStore) SwitchedOff(string) bool { return false }

func (s fileLoginStore) Location(label string) string { return s.path(label) }

// renderLaunchAgent is the LaunchAgent macOS reads at login. It starts the registered program
// with the registered arguments and nothing else: running the executable is the daemon.
func renderLaunchAgent(label string, args []string) []byte {
	program := ""
	if len(args) > 0 {
		program = args[0]
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>` + html.EscapeString(label) + `</string>
	<key>ProgramArguments</key>
	<array>`)
	for _, arg := range args {
		b.WriteString("<string>" + html.EscapeString(arg) + "</string>")
	}
	b.WriteString(`</array>
	<key>RunAtLoad</key><true/>
	<key>LimitLoadToSessionType</key><string>Aqua</string>
	<key>ProcessType</key><string>Interactive</string>
	<key>AbandonProcessGroup</key><true/>
`)
	b.WriteString(associatedBundleIdentifiers(program))
	b.WriteString("</dict>\n</plist>\n")
	return []byte(b.String())
}

var bundleID = regexp.MustCompile(`<key>CFBundleIdentifier</key>\s*<string>([^<]+)</string>`)

// associatedBundleIdentifiers names the app bundle a registration starts, so macOS shows the
// login item as belonging to BySpace.app. An executable that is not inside a bundle has none.
func associatedBundleIdentifiers(exe string) string {
	macos := filepath.Dir(exe)
	if filepath.Base(macos) != "MacOS" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(macos), "Info.plist"))
	if err != nil {
		return ""
	}
	m := bundleID.FindSubmatch(b)
	if m == nil {
		return ""
	}
	return fmt.Sprintf("\t<key>AssociatedBundleIdentifiers</key>\n\t<array><string>%s</string></array>\n",
		html.EscapeString(html.UnescapeString(string(m[1]))))
}

// renderAutostartEntry is the XDG autostart file a desktop session reads at login.
func renderAutostartEntry(label string, args []string) []byte {
	exec := make([]string, 0, len(args))
	for _, arg := range args {
		exec = append(exec, `"`+desktopQuote(arg)+`"`)
	}
	name := "BySpace"
	if base, _ := loginEntryBase(); label != base {
		// A second home's entry says which home it is, so two entries are told apart where the
		// desktop lists them.
		name = "BySpace (" + label + ")"
	}
	return []byte("[Desktop Entry]\nType=Application\nName=" + name +
		"\nComment=Your dev environment, in your pocket\nExec=" + strings.Join(exec, " ") +
		"\nTerminal=false\nX-GNOME-Autostart-enabled=true\n")
}

func desktopQuote(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", `$`, `\$`).Replace(s)
}

// renderRunCommand is the command line a Windows Run value holds: every argument quoted the way
// the shell that reads the value splits it.
func renderRunCommand(args []string) string {
	quoted := make([]string, 0, len(args))
	for _, arg := range args {
		quoted = append(quoted, windowsQuote(arg))
	}
	return strings.Join(quoted, " ")
}

func windowsQuote(arg string) string {
	var b strings.Builder
	b.WriteByte('"')
	backslashes := 0
	for _, r := range arg {
		switch r {
		case '\\':
			backslashes++
		case '"':
			b.WriteString(strings.Repeat(`\`, backslashes*2+1))
			b.WriteRune('"')
			backslashes = 0
		default:
			b.WriteString(strings.Repeat(`\`, backslashes))
			b.WriteRune(r)
			backslashes = 0
		}
	}
	b.WriteString(strings.Repeat(`\`, backslashes*2))
	b.WriteByte('"')
	return b.String()
}
