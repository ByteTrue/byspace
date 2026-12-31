package daemon

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var packageRelease = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.+-]+)?$`)

// Read local installation metadata only. Never run a provider to get a version.
func installedFileVersion(id, path string) string {
	volume := filepath.VolumeName(path)
	if len(volume) != 2 || !filepath.IsAbs(path) {
		return ""
	}
	drive, err := windows.UTF16PtrFromString(volume + "\\")
	if err != nil || windows.GetDriveType(drive) != windows.DRIVE_FIXED {
		return ""
	}
	// Avoid redirections to unrelated files and remote volumes.
	for p := path; len(p) > 3; p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || p == path && !info.Mode().IsRegular() {
			return ""
		}
	}
	if id == "codex" || id == "opencode" {
		if !strings.EqualFold(filepath.Base(path), id+".cmd") {
			return ""
		}
		pkg := "@openai/codex"
		if id == "opencode" {
			pkg = "@opencode/cli"
		}
		root, err := os.OpenRoot(filepath.Dir(path))
		if err != nil {
			return ""
		}
		defer root.Close()
		return manifestVersion(readInstallationMetadata(root, "node_modules/"+pkg+"/package.json", 65536), pkg)
	}
	if id == "pi" && strings.EqualFold(filepath.Base(path), "pi.cmd") {
		return piInstallationVersion(filepath.Dir(path))
	}
	if !strings.EqualFold(filepath.Ext(path), ".exe") {
		return ""
	}
	return windowsProductVersion(path)
}

func readInstallationMetadata(root *os.Root, name string, limit int64) []byte {
	st, err := safeEntry(root, name)
	if err != nil || !st.Mode().IsRegular() || st.Size() > limit {
		return nil
	}
	f, err := root.Open(name)
	if err != nil {
		return nil
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(st, actual) || !singleFileLink(f, actual) {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) > limit {
		return nil
	}
	return b
}

func piInstallationVersion(bin string) string {
	const pkg = "@earendil-works/pi-coding-agent"
	const manifest = "node_modules/" + pkg + "/package.json"
	root, err := os.OpenRoot(bin)
	if err != nil {
		return ""
	}
	defer root.Close()
	data := readInstallationMetadata(root, manifest, 65536)
	var current string
	if data == nil {
		// Managed Pi's bin/pi-launcher.js selects install/releases/<version>.
		// Only consult that layout when the launcher is present, without running it.
		launcher, err := root.Lstat("pi-launcher.js")
		if err != nil || !launcher.Mode().IsRegular() || !strings.EqualFold(filepath.Base(bin), "bin") {
			return ""
		}
		parent, err := os.OpenRoot(filepath.Dir(bin))
		if err != nil {
			return ""
		}
		defer parent.Close()
		current = strings.TrimSpace(string(readInstallationMetadata(parent, "install/current-version", 66)))
		if len(current) > 64 || !packageRelease.MatchString(current) {
			return ""
		}
		data = readInstallationMetadata(parent, "install/releases/"+current+"/"+manifest, 65536)
	}
	version := manifestVersion(data, pkg)
	if current != "" && version != current {
		return ""
	}
	return version
}

func manifestVersion(data []byte, pkg string) string {
	var info struct{ Name, Version string }
	if json.Unmarshal(data, &info) != nil || info.Name != pkg || len(info.Version) > 64 || !packageRelease.MatchString(info.Version) {
		return ""
	}
	return info.Version
}

func windowsProductVersion(path string) string {
	size, err := windows.GetFileVersionInfoSize(path, nil)
	if err != nil || size == 0 || size > 1<<20 {
		return ""
	}
	data := make([]byte, size)
	ptr := unsafe.Pointer(&data[0])
	if windows.GetFileVersionInfo(path, 0, size, ptr) != nil {
		return ""
	}
	var info *windows.VS_FIXEDFILEINFO
	var n uint32
	if windows.VerQueryValue(ptr, "\\", unsafe.Pointer(&info), &n) != nil || info == nil || n < uint32(unsafe.Sizeof(*info)) || info.Signature != 0xfeef04bd {
		return ""
	}
	hi, lo := info.ProductVersionMS, info.ProductVersionLS
	if hi == 0 && lo == 0 {
		hi, lo = info.FileVersionMS, info.FileVersionLS
	}
	if hi == 0 && lo == 0 {
		return ""
	}
	version := fmt.Sprintf("%d.%d.%d", hi>>16, hi&65535, lo>>16)
	if lo&65535 != 0 {
		version += fmt.Sprintf(".%d", lo&65535)
	}
	return version
}
