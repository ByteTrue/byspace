package selfupdate

import (
	"debug/pe"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/proc"
)

// NoInstallEnv, set to "1", keeps a Windows executable launched from a download folder running in place.
const NoInstallEnv = "BYSPACE_NO_INSTALL"

const (
	installedFromEnv = "BYSPACE_INSTALLED_FROM"
	startedEnv       = "BYSPACE_STARTED"
	portableMarker   = ".portable"
	exeName          = "byspace.exe"
)

var (
	installTarget  = installPath
	downloadFolder = isDownloadFolder
	fileVersion    = exeVersion
	legacyCLI      = isLegacyCLIBinary
	installCLI     = installCLIToUserPath
	recordedDir    = readInstallDir
	recordDir      = writeInstallDir
	declinedExe    = readDeclined
	declineExe     = writeDeclined
	launchProcess  = startForwardedProcess
)

// AskFolder, when set, asks the user where to install a Windows download, offering suggest and
// validating choices with check. Returning "" keeps the download running in place.
var AskFolder func(suggest string, check func(dir string) error) string

// ErrNeedsAdmin reports that the chosen folder requires administrator elevation to write.
var ErrNeedsAdmin = errors.New("only an administrator can write to this folder")

// ErrDownloadFolder reports that the chosen folder is one browser downloads land in.
var ErrDownloadFolder = errors.New("downloads land in this folder")

var downloadName = regexp.MustCompile(`(?i)^byspace-windows-(amd64|arm64)\b[^\\/]*\.exe$`)

func isLegacyCLIBinary(path string) bool {
	f, err := pe.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	const subsystemWindowsCUI = 3
	switch oh := f.OptionalHeader.(type) {
	case *pe.OptionalHeader64:
		return oh.Subsystem == subsystemWindowsCUI
	case *pe.OptionalHeader32:
		return oh.Subsystem == subsystemWindowsCUI
	default:
		return false
	}
}

func hasPortableMarker(exe string) bool {
	if exe == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(filepath.Dir(exe), portableMarker))
	return err == nil
}

func isDownload(exe string, ask bool) bool {
	if downloadFolder(filepath.Dir(exe)) {
		return true
	}
	if !ask || !downloadName.MatchString(filepath.Base(exe)) {
		return false
	}
	d := declinedExe()
	return d == "" || !samePath(exe, d)
}

// InstallDir maps a folder picked in the Windows folder picker to the destination directory.
// Folders ending in "bin" or "BySpace" are used directly; any other folder gets a "BySpace" subfolder.
func InstallDir(picked string) string {
	picked = filepath.Clean(picked)
	base := filepath.Base(picked)
	if strings.EqualFold(base, "byspace") || strings.EqualFold(base, "bin") {
		return picked
	}
	return filepath.Join(picked, "BySpace")
}

// Installable reports whether dir can host a settled Windows executable.
func Installable(dir string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("%s is not a full path", dir)
	}
	if downloadFolder(dir) {
		return ErrDownloadFolder
	}
	var missing []string
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		there, err := present(d)
		if err != nil {
			return fmt.Errorf("can't tell whether %s is there: %w", d, err)
		}
		if there {
			break
		}
		if filepath.Dir(d) == d {
			return fmt.Errorf("%s is not there", d)
		}
		missing = append([]string{d}, missing...)
	}
	var made []string
	defer func() {
		for i := len(made) - 1; i >= 0; i-- {
			_ = os.Remove(made[i])
		}
	}()
	for _, d := range missing {
		if err := os.Mkdir(d, 0o755); err != nil {
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			return writeErr(err)
		}
		made = append(made, d)
	}
	f, err := os.CreateTemp(dir, ".byspace-install-*")
	if err != nil {
		return writeErr(err)
	}
	_ = f.Close()
	_ = os.Remove(f.Name())
	return nil
}

func writeErr(err error) error {
	if errors.Is(err, fs.ErrPermission) {
		return ErrNeedsAdmin
	}
	return err
}

func present(path string) (bool, error) {
	_, err := os.Lstat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func exists(path string) bool {
	ok, _ := present(path)
	return ok
}

func installed() (to string, ok bool) {
	def := installTarget()
	if def == "" {
		return "", false
	}
	var chosen string
	if d := recordedDir(); d != "" && filepath.IsAbs(d) {
		chosen = filepath.Join(d, exeName)
		if exists(chosen) || restoreAside(chosen) {
			return chosen, true
		}
	}
	if exists(def) || restoreAside(def) {
		return def, true
	}
	if chosen != "" {
		return chosen, false
	}
	return def, false
}

func restoreAside(exe string) bool {
	if _, err := os.Lstat(exe); !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	olds, _ := filepath.Glob(exe + ".old-*")
	olds = append([]string{exe + ".old"}, olds...)
	var best string
	var bestV uint64
	for _, o := range olds {
		fi, err := os.Stat(o)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
			continue
		}
		if v := fileVersion(o); best == "" || v > bestV {
			best, bestV = o, v
		}
	}
	if best == "" {
		return false
	}
	if err := moveIn(best, exe); err != nil {
		log.Printf("install: putting %s back from %s: %v", exe, filepath.Base(best), err)
		return false
	}
	log.Printf("install: %s was missing; put back from %s", exe, filepath.Base(best))
	return true
}

// Settle installs a Windows download into its permanent user directory when appropriate and returns
// (from, to) when execution should forward to the settled copy, or ("", "") to run in place.
func Settle() (from, to string) {
	if runtime.GOOS != "windows" || os.Getenv(NoInstallEnv) == "1" {
		return "", ""
	}
	exe, err := Executable()
	if err != nil {
		return "", ""
	}
	to, err = settle(exe)
	if err != nil {
		log.Println("install:", err)
		return "", ""
	}
	if to == "" {
		return "", ""
	}
	return exe, to
}

func settle(exe string) (string, error) {
	to, ok := installed()
	if to == "" || samePath(exe, to) || !isDownload(exe, ok || AskFolder != nil) || hasPortableMarker(exe) {
		return "", nil
	}
	if !ok {
		dir := filepath.Dir(to)
		if AskFolder != nil {
			if dir = AskFolder(dir, Installable); dir == "" {
				if !downloadFolder(filepath.Dir(exe)) {
					if err := declineExe(exe); err != nil {
						log.Println("install: keeping the answer:", err)
					}
				}
				return "", nil
			}
		}
		to = filepath.Join(dir, exeName)
		if samePath(exe, to) {
			return "", nil
		}
		if !samePath(to, installTarget()) || recordedDir() != "" {
			if err := recordDir(dir); err != nil {
				log.Println("install: keeping the folder chosen:", err)
			}
		}
		there, err := present(to)
		if err != nil {
			return "", fmt.Errorf("can't tell whether %s is there: %w", to, err)
		}
		if !there {
			if err := installFresh(exe, to); err != nil {
				return "", err
			}
			return to, nil
		}
	}
	if sameFile(exe, to) || sameBytes(exe, to) {
		return to, nil
	}
	if !shouldUpgradeInstalled(exe, to) {
		return to, nil
	}
	staged, err := copyBeside(exe, to)
	if err != nil {
		return "", err
	}
	if err := InstallBinary(staged, to); err != nil {
		_ = os.Remove(staged)
		return "", fmt.Errorf("putting %s in place of %s: %w", filepath.Base(exe), to, err)
	}
	return to, nil
}

func shouldUpgradeInstalled(exe, to string) bool {
	if legacyCLI(to) {
		return true
	}
	mine, theirs := fileVersion(exe), fileVersion(to)
	return mine > 0 && theirs > 0 && mine > theirs
}

func installFresh(exe, to string) error {
	dir := filepath.Dir(to)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	staged, err := copyBeside(exe, to)
	if err != nil {
		return err
	}
	if err := moveIn(staged, to); err != nil {
		_ = os.Remove(staged)
		return fmt.Errorf("installing to %s: %w", to, err)
	}
	if err := installCLI(to); err != nil {
		log.Println("install: adding byspace to PATH:", err)
	}
	return nil
}

func copyBeside(exe, to string) (string, error) {
	src, err := os.Open(exe)
	if err != nil {
		return "", err
	}
	defer src.Close()
	f, err := os.CreateTemp(filepath.Dir(to), ".byspace-install-*")
	if err != nil {
		return "", err
	}
	_, err = io.Copy(f, src)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", fmt.Errorf("copying %s to %s: %w", filepath.Base(exe), filepath.Dir(to), err)
	}
	return f.Name(), nil
}

func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func sameBytes(a, b string) bool {
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	if err1 != nil || err2 != nil || sa.Size() != sb.Size() {
		return false
	}
	ha, hb := fileSHA256(a), fileSHA256(b)
	return ha != "" && ha == hb
}

func startForwardedProcess(exe string, args []string, env []string) (<-chan error, func(), error) {
	cmd := proc.Command(exe, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	cmd.Env = env
	detachProcess(cmd)
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()
	kill := func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}
	return done, kill, nil
}

// Forward launches the settled executable at to with this process's CLI arguments, waits until
// it signals readiness (or exits cleanly via single-instance handoff), and returns nil so the
// caller can exit. If launching fails, the caller continues running in place.
func Forward(from, to string) error {
	marker := filepath.Join(os.TempDir(), fmt.Sprintf(".byspace-started-%d-%d", os.Getpid(), time.Now().UnixNano()))
	_ = os.Remove(marker)
	defer os.Remove(marker)

	var env []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, startedEnv+"=") && !strings.HasPrefix(e, installedFromEnv+"=") {
			env = append(env, e)
		}
	}
	env = append(env, startedEnv+"="+marker, installedFromEnv+"="+from)

	exited, kill, err := launchProcess(to, os.Args[1:], env)
	if err != nil {
		return fmt.Errorf("opening %s: %w", to, err)
	}
	if err := awaitStarted(marker, exited, kill); err != nil {
		return fmt.Errorf("opening %s: %w", to, err)
	}
	ReportStarted()
	return nil
}

func awaitStarted(marker string, exited <-chan error, kill func()) error {
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := os.Stat(marker); err == nil {
			return nil
		}
		select {
		case err := <-exited:
			if _, statErr := os.Stat(marker); statErr == nil {
				return nil
			}
			if err == nil {
				return nil
			}
			return err
		case <-deadline.C:
			if kill != nil {
				kill()
			}
			return errors.New("timed out waiting for settled executable to start")
		case <-tick.C:
		}
	}
}

// ReportStarted signals to a forwarding parent process that this executable has started.
func ReportStarted() {
	marker := os.Getenv(startedEnv)
	_ = os.Unsetenv(startedEnv)
	if marker == "" || !filepath.IsAbs(marker) {
		return
	}
	_ = os.WriteFile(marker, []byte("ok\n"), 0o600)
}

// Settled clears BySpace-owned leftovers beside the download executable that forwarded here.
func Settled() {
	from := os.Getenv(installedFromEnv)
	_ = os.Unsetenv(installedFromEnv)
	if from == "" || !filepath.IsAbs(from) {
		return
	}
	clearBeside(from)
}

func clearBeside(from string) {
	RemoveOld(from)
	_ = os.Remove(from + ".new")
	shim := filepath.Join(filepath.Dir(from), shimName)
	if shimRuns(shim, from) {
		if err := os.Remove(shim); err != nil && !os.IsNotExist(err) {
			log.Println("install: removing", shim+":", err)
		}
	}
}
