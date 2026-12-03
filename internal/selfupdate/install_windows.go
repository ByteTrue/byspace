//go:build windows

package selfupdate

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	defaultInstallKey = `Software\BySpace`
	installDirValue   = "InstallLocation"
	declinedValue     = "NotInstalled"
)

func userHomeDir() string {
	if h := strings.TrimSpace(os.Getenv("USERPROFILE")); h != "" {
		return h
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return h
}

func installPath() string {
	home := userHomeDir()
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".local", "bin", exeName)
}

func isDownloadFolder(dir string) bool {
	var dirs []string
	if h := userHomeDir(); h != "" {
		dirs = append(dirs, filepath.Join(h, "Downloads"), filepath.Join(h, "Desktop"))
	}
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_Downloads, windows.FOLDERID_Desktop} {
		if p, err := windows.KnownFolderPath(id, 0); err == nil && p != "" {
			dirs = append(dirs, p)
		}
	}
	for _, d := range dirs {
		if samePath(dir, d) {
			return true
		}
	}
	for _, t := range []string{os.TempDir(), os.Getenv("TEMP"), os.Getenv("TMP")} {
		if inFolder(dir, t) {
			return true
		}
	}
	return false
}

func inFolder(path, dir string) bool {
	if dir == "" || !filepath.IsAbs(dir) {
		return false
	}
	rel, err := filepath.Rel(strings.ToLower(filepath.Clean(dir)), strings.ToLower(filepath.Clean(path)))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func exeVersion(path string) uint64 {
	n, err := windows.GetFileVersionInfoSize(path, nil)
	if err != nil || n == 0 {
		return 0
	}
	buf := make([]byte, n)
	if err := windows.GetFileVersionInfo(path, 0, n, unsafe.Pointer(&buf[0])); err != nil {
		return 0
	}
	var fixed *windows.VS_FIXEDFILEINFO
	var size uint32
	if err := windows.VerQueryValue(unsafe.Pointer(&buf[0]), `\`, unsafe.Pointer(&fixed), &size); err != nil || fixed == nil || size == 0 {
		return 0
	}
	return uint64(fixed.FileVersionMS)<<32 | uint64(fixed.FileVersionLS)
}

func readRegistryString(keyPath, valueName string) string {
	k, err := registry.OpenKey(registry.CURRENT_USER, keyPath, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, err := k.GetStringValue(valueName)
	if err != nil {
		return ""
	}
	return v
}

func writeRegistryString(keyPath, valueName, value string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, keyPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue(valueName, value)
}

func readInstallDir() string {
	return readRegistryString(defaultInstallKey, installDirValue)
}

func writeInstallDir(dir string) error {
	return writeRegistryString(defaultInstallKey, installDirValue, dir)
}

func readDeclinedListAt(keyPath string) []string {
	k, err := registry.OpenKey(registry.CURRENT_USER, keyPath, registry.QUERY_VALUE)
	if err != nil {
		return nil
	}
	defer k.Close()
	list, _, err := k.GetStringsValue(declinedValue)
	if err == nil {
		return list
	}
	if single, _, singleErr := k.GetStringValue(declinedValue); singleErr == nil && single != "" {
		return []string{single}
	}
	return nil
}

func hasDeclinedAt(keyPath, exe string) bool {
	return slices.ContainsFunc(readDeclinedListAt(keyPath), func(entry string) bool {
		return samePath(entry, exe)
	})
}

func writeDeclinedAt(keyPath, exe string) error {
	existing := readDeclinedListAt(keyPath)
	if slices.ContainsFunc(existing, func(entry string) bool { return samePath(entry, exe) }) {
		return nil
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, keyPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringsValue(declinedValue, append(existing, filepath.Clean(exe)))
}

func hasDeclinedExe(exe string) bool {
	return hasDeclinedAt(defaultInstallKey, exe)
}

func writeDeclined(exe string) error {
	return writeDeclinedAt(defaultInstallKey, exe)
}
