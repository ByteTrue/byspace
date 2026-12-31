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
	if id == "pi" && strings.EqualFold(filepath.Base(path), "pi.cmd") {
		root, err := os.OpenRoot(filepath.Dir(path))
		if err != nil {
			return ""
		}
		defer root.Close()
		const pkg = "@earendil-works/pi-coding-agent"
		f, err := root.Open("node_modules/" + pkg + "/package.json")
		if err != nil {
			return ""
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() || st.Size() > 65536 || !singleFileLink(f, st) {
			return ""
		}
		b, err := io.ReadAll(io.LimitReader(f, 65537))
		var info struct{ Name, Version string }
		if err == nil && len(b) <= 65536 && json.Unmarshal(b, &info) == nil && info.Name == pkg && len(info.Version) <= 64 && packageRelease.MatchString(info.Version) {
			return info.Version
		}
		return ""
	}
	if !strings.EqualFold(filepath.Ext(path), ".exe") {
		return ""
	}
	return windowsProductVersion(path)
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
