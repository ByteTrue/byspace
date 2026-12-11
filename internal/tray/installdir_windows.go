//go:build windows

package tray

import (
	"encoding/binary"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/ByteTrue/byspace/internal/selfupdate"
)

const (
	idInstall        = 100
	idChange         = 101
	vtUnknownRelease = 2
)

type installDialogDriver struct {
	showTaskDialog func(w installWords, dir, note, footer string) (int, error)
	pickFolder     func(title, dir string) (string, error)
}

// AskInstallFolder returns the prompt that asks where a downloaded Windows executable should
// live, or nil when nobody can be asked. It is what process start hands to selfupdate.Settle.
func AskInstallFolder() func(suggest string, check func(string) error) string {
	if why := dialogSkipReason(os.Getenv("CI"), visibleDesktop()); why != "" {
		log.Println("install: not asking where to install:", why)
		return nil
	}
	driver := installDialogDriver{
		showTaskDialog: taskDialog,
		pickFolder:     pickInstallFolder,
	}
	return func(suggest string, check func(string) error) string {
		w := installWordsFor(systemDialogLang())
		exe, err := selfupdate.Executable()
		if err != nil {
			exe = ""
		}
		var out string
		done := make(chan struct{})
		go func() {
			runtime.LockOSThread()
			defer close(done)
			out = installDialog(w, suggest, w.footer(exe), check, driver)
		}()
		<-done
		return out
	}
}

func installDialog(w installWords, dir, footer string, check func(string) error, driver installDialogDriver) string {
	note := ""
	for {
		btn, err := driver.showTaskDialog(w, dir, note, footer)
		if err != nil {
			log.Println("install: folder dialog:", err)
			return dir
		}
		switch btn {
		case idInstall:
			if err := check(dir); err != nil {
				note = w.refusal(dir, err)
				continue
			}
			return dir
		case idChange:
			picked, err := driver.pickFolder(w.pick, dir)
			if err != nil {
				log.Println("install: folder picker:", err)
			}
			if picked == "" {
				continue
			}
			// Check the picked folder itself before appending \BySpace so picking Downloads or
			// Desktop refuses the download folder rather than slipping into Downloads\BySpace.
			candidate := picked
			if err := check(candidate); err == nil {
				candidate = selfupdate.InstallDir(picked)
				err = check(candidate)
			} else {
				note = w.refusal(candidate, err)
				continue
			}
			dir, note = candidate, ""
			if err != nil {
				note = w.refusal(dir, err)
			}
		default:
			return ""
		}
	}
}

func systemDialogLang() string {
	id, _, _ := procGetUserDefaultUILang.Call()
	primary := id & 0x3ff
	sub := (id >> 10) & 0x3f
	if primary == 0x04 && (sub == 0x02 || sub == 0x04) {
		return "zh-CN"
	}
	return "en"
}

func visibleDesktop() bool {
	ws, _, _ := procGetWinStation.Call()
	if ws == 0 {
		return true
	}
	var flags struct{ inherit, reserved, flags uint32 }
	var n uint32
	const uoiFlags, wsfVisible = 1, 1
	ok, _, _ := procGetUserObjInfo.Call(ws, uoiFlags, uintptr(unsafe.Pointer(&flags)), unsafe.Sizeof(flags), uintptr(unsafe.Pointer(&n)))
	if ok == 0 {
		return true
	}
	return flags.flags&wsfVisible != 0
}

var (
	procGetWinStation        = windows.NewLazySystemDLL("user32.dll").NewProc("GetProcessWindowStation")
	procGetUserObjInfo       = windows.NewLazySystemDLL("user32.dll").NewProc("GetUserObjectInformationW")
	procGetUserDefaultUILang = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetUserDefaultUILanguage")
	comctl32                 = windows.NewLazySystemDLL("comctl32.dll")
	procTaskDialogIndi       = comctl32.NewProc("TaskDialogIndirect")
	procSHCreateItem         = windows.NewLazySystemDLL("shell32.dll").NewProc("SHCreateItemFromParsingName")
	ole32                    = windows.NewLazySystemDLL("ole32.dll")
	procCoInitializeEx       = ole32.NewProc("CoInitializeEx")
	procCoUninitialize       = ole32.NewProc("CoUninitialize")
	procCoCreateInstance     = ole32.NewProc("CoCreateInstance")
)

func taskDialog(w installWords, dir, note, footer string) (int, error) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		return 0, syscall.ENOTSUP
	}
	if err := procTaskDialogIndi.Find(); err != nil {
		return 0, err
	}
	var keep [][]uint16
	str := func(s string) (uintptr, error) {
		clean := strings.ReplaceAll(s, "\x00", "")
		u, err := windows.UTF16FromString(clean)
		if err != nil {
			return 0, err
		}
		keep = append(keep, u)
		return uintptr(unsafe.Pointer(&u[0])), nil
	}
	titlePtr, err := str(w.title)
	if err != nil {
		return 0, err
	}
	askPtr, err := str(w.ask)
	if err != nil {
		return 0, err
	}
	content := dir
	if note != "" {
		content = note
	}
	contentPtr, err := str(content)
	if err != nil {
		return 0, err
	}
	var footerPtr uintptr
	if footer != "" {
		footerPtr, err = str(footer)
		if err != nil {
			return 0, err
		}
	}
	// TASKDIALOG_BUTTON and TASKDIALOGCONFIG use pshpack1 (1-byte alignment).
	buttons := make([]byte, 2*12)
	for i, b := range []struct {
		id    int32
		label string
	}{{idInstall, w.install}, {idChange, w.change}} {
		labelPtr, labelErr := str(b.label)
		if labelErr != nil {
			return 0, labelErr
		}
		binary.LittleEndian.PutUint32(buttons[i*12:], uint32(b.id))
		binary.LittleEndian.PutUint64(buttons[i*12+4:], uint64(labelPtr))
	}
	const (
		tdfAllowCancel = 0x0008
		tdfSizeToFit   = 0x01000000
		tdcbfCancel    = 0x0008
		tdWarningIcon  = 0xFFFF
		appIcon        = 3
		cfgSize        = 160
	)
	var mod windows.Handle
	_ = windows.GetModuleHandleEx(0, nil, &mod)
	show := func(icon uintptr) (int, uintptr) {
		cfg := make([]byte, cfgSize)
		le := binary.LittleEndian
		le.PutUint32(cfg[0:], cfgSize)
		le.PutUint64(cfg[12:], uint64(mod))
		le.PutUint32(cfg[20:], tdfAllowCancel|tdfSizeToFit)
		le.PutUint32(cfg[24:], tdcbfCancel)
		le.PutUint64(cfg[28:], uint64(titlePtr))
		le.PutUint64(cfg[36:], uint64(icon))
		le.PutUint64(cfg[44:], uint64(askPtr))
		le.PutUint64(cfg[52:], uint64(contentPtr))
		le.PutUint32(cfg[60:], 2)
		le.PutUint64(cfg[64:], uint64(uintptr(unsafe.Pointer(&buttons[0]))))
		le.PutUint32(cfg[72:], idInstall)
		if footerPtr != 0 {
			le.PutUint64(cfg[132:], uint64(footerPtr))
		}
		var pressed int32
		hr, _, _ := procTaskDialogIndi.Call(uintptr(unsafe.Pointer(&cfg[0])), uintptr(unsafe.Pointer(&pressed)), 0, 0)
		runtime.KeepAlive(cfg)
		return int(pressed), hr
	}
	icon := uintptr(appIcon)
	if note != "" {
		icon = tdWarningIcon
	}
	pressed, hr := show(icon)
	if hr != 0 && icon == appIcon {
		pressed, hr = show(0)
	}
	runtime.KeepAlive(keep)
	runtime.KeepAlive(buttons)
	if hr != 0 {
		return 0, syscall.Errno(hr)
	}
	return pressed, nil
}

func callCOM(target unsafe.Pointer, idx int, args ...uintptr) uintptr {
	vt := *(*unsafe.Pointer)(target)
	fn := *(*uintptr)(unsafe.Add(vt, idx*int(unsafe.Sizeof(uintptr(0)))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{uintptr(target)}, args...)...)
	return r
}

func setInitialPickerFolder(dialogObj unsafe.Pointer, setFolderIdx int, dir string) {
	start := filepath.Dir(filepath.Clean(dir))
	for !isExistingDir(start) && filepath.Dir(start) != start {
		start = filepath.Dir(start)
	}
	if !isExistingDir(start) {
		return
	}
	p, err := windows.UTF16PtrFromString(start)
	if err != nil {
		return
	}
	iidShellItem, err := windows.GUIDFromString("{43826d1e-e718-42ee-bc55-a1e261c37bfe}")
	if err != nil {
		return
	}
	var item unsafe.Pointer
	hr, _, _ := procSHCreateItem.Call(uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&iidShellItem)), uintptr(unsafe.Pointer(&item)))
	if hr != 0 || item == nil {
		return
	}
	callCOM(dialogObj, setFolderIdx, uintptr(item))
	callCOM(item, vtUnknownRelease)
}

func pickInstallFolder(title, dir string) (string, error) {
	const (
		coinitApartmentThreaded = 0x2
		coinitDisableOle1DDE    = 0x4
		clsctxInprocServer      = 0x1
	)
	hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded|coinitDisableOle1DDE)
	if int32(hr) < 0 {
		return "", syscall.Errno(hr)
	}
	defer procCoUninitialize.Call()

	clsid, err := windows.GUIDFromString("{DC1C5A9C-E88A-4dde-A5A1-60F82A20AEF7}")
	if err != nil {
		return "", err
	}
	iid, err := windows.GUIDFromString("{d57c7288-d4ad-4768-be02-9d969532d960}")
	if err != nil {
		return "", err
	}
	var obj unsafe.Pointer
	hr, _, _ = procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsid)),
		0,
		clsctxInprocServer,
		uintptr(unsafe.Pointer(&iid)),
		uintptr(unsafe.Pointer(&obj)),
	)
	if int32(hr) < 0 || obj == nil {
		return "", syscall.Errno(hr)
	}
	defer callCOM(obj, vtUnknownRelease)

	const (
		show        = 3
		setOptions  = 9
		getOptions  = 10
		setFolder   = 12
		setTitle    = 17
		getResult   = 20
		pickFolders = 0x20
		forceFS     = 0x40
		pathMust    = 0x800
		cancelled   = 0x800704C7
	)
	var opts uint32
	if r := callCOM(obj, getOptions, uintptr(unsafe.Pointer(&opts))); r != 0 {
		return "", syscall.Errno(r)
	}
	if r := callCOM(obj, setOptions, uintptr(opts|pickFolders|forceFS|pathMust)); r != 0 {
		return "", syscall.Errno(r)
	}
	if t, err := windows.UTF16PtrFromString(title); err == nil {
		callCOM(obj, setTitle, uintptr(unsafe.Pointer(t)))
	}
	setInitialPickerFolder(obj, setFolder, dir)
	switch showHR := uint32(callCOM(obj, show, 0)); showHR {
	case 0:
	case cancelled:
		return "", nil
	default:
		return "", syscall.Errno(showHR)
	}
	var res unsafe.Pointer
	if r := callCOM(obj, getResult, uintptr(unsafe.Pointer(&res))); r != 0 || res == nil {
		return "", syscall.Errno(r)
	}
	defer callCOM(res, vtUnknownRelease)
	const getDisplayName, sigdnFileSysPath = 5, 0x80058000
	var name *uint16
	if r := callCOM(res, getDisplayName, sigdnFileSysPath, uintptr(unsafe.Pointer(&name))); r != 0 || name == nil {
		return "", syscall.Errno(r)
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(name))
	return windows.UTF16PtrToString(name), nil
}

func isExistingDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
