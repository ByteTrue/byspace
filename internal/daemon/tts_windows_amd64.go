//go:build byspace_tts

package daemon

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

func speechCommand(ctx context.Context) (*exec.Cmd, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	root, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, exe, "__tts")
	// Sherpa initializes its temporary storage while loading the DLL.
	// Keep the worker environment minimal and independent of the workspace.
	tmp := os.TempDir()
	if !filepath.IsAbs(tmp) {
		return nil, errSpeechRuntime
	}
	cmd.Env = []string{"SystemRoot=" + root, "TEMP=" + tmp, "TMP=" + tmp}
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd, nil
}

// The worker is private to the same binary, with inherited pipes only. Don't
// accept a DLL directory, model path, or text on the command line.
func ServeTTS() error {
	pid := uint32(os.Getppid())
	if pid == 0 || !ttsReady() {
		return offlineFailure
	}
	for _, f := range []*os.File{os.Stdin, os.Stdout} {
		h := windows.Handle(f.Fd())
		kind, err := windows.GetFileType(h)
		var owner uint32
		if err != nil || kind != windows.FILE_TYPE_PIPE || windows.GetNamedPipeServerProcessId(h, &owner) != nil || owner != pid {
			return offlineFailure
		}
	}
	parent, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return offlineFailure
	}
	size := uint32(32768)
	buf := make([]uint16, size)
	exe, err := os.Executable()
	if err != nil || windows.QueryFullProcessImageName(parent, 0, &buf[0], &size) != nil || !strings.EqualFold(exe, windows.UTF16ToString(buf[:size])) {
		windows.CloseHandle(parent)
		return offlineFailure
	}
	go func() {
		windows.WaitForSingleObject(parent, windows.INFINITE)
		os.Exit(1)
	}()
	// Limit even delay-loaded dependencies to the OS directory.
	if windows.SetDefaultDllDirectories(windows.LOAD_LIBRARY_SEARCH_SYSTEM32) != nil {
		return errSpeechRuntime
	}
	return serveUtterance()
}

// Only the short-lived worker extracts the two pinned images. Never search
// PATH, the working directory, a provider installation, or an npm package.
func withSpeechLibrary(render speechRender) ([]byte, error) {
	root, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil || len(filepath.VolumeName(root)) != 2 {
		return nil, errSpeechRuntime
	}
	volume, err := windows.UTF16PtrFromString(filepath.VolumeName(root) + "\\")
	if err != nil || windows.GetDriveType(volume) != windows.DRIVE_FIXED {
		return nil, errSpeechRuntime
	}
	dir, err := os.MkdirTemp(root, "BySpace-tts-")
	if err != nil {
		return nil, errSpeechRuntime
	}
	defer os.Remove(dir)
	// Keep the directory itself stable across verification and LoadLibraryEx.
	dirName, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return nil, errSpeechRuntime
	}
	handle, err := windows.CreateFile(dirName, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, errSpeechRuntime
	}
	defer windows.CloseHandle(handle)
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(handle, &info) != nil || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return nil, errSpeechRuntime
	}
	var api windows.Handle
	for _, dll := range []struct{ name, data, hash string }{
		{"onnxruntime.dll", ttsORT, ttsORTHash},
		{"sherpa-onnx-c-api.dll", ttsAPI, ttsAPIHash},
	} {
		path := filepath.Join(dir, dll.name)
		f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return nil, errSpeechRuntime
		}
		defer os.Remove(path)
		_, e = f.WriteString(dll.data)
		if f.Close() != nil || e != nil {
			return nil, errSpeechRuntime
		}
		// Reopen without share-write or share-delete, verify the exact bytes
		// under this lock, and keep the handle until the library is unloaded.
		ptr, e := windows.UTF16PtrFromString(path)
		if e != nil {
			return nil, errSpeechRuntime
		}
		h, e := windows.CreateFile(ptr, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if e != nil {
			return nil, errSpeechRuntime
		}
		lock := os.NewFile(uintptr(h), path)
		defer lock.Close()
		st, e := lock.Stat()
		if e != nil || !st.Mode().IsRegular() || st.Size() != int64(len(dll.data)) || !singleFileLink(lock, st) || !matchesSpeechFile(lock, dll.hash) {
			return nil, errSpeechRuntime
		}
		mod, e := windows.LoadLibraryEx(path, 0, windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
		if e != nil {
			return nil, errSpeechRuntime
		}
		defer windows.FreeLibrary(mod)
		api = mod
	}
	return render(func(name string) (uintptr, error) { return windows.GetProcAddress(api, name) })
}

func matchesSpeechFile(f *os.File, want string) bool {
	h := sha256.New()
	_, err := io.Copy(h, f)
	return err == nil && fmt.Sprintf("%x", h.Sum(nil)) == want
}
