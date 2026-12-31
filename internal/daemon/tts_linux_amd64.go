//go:build !android && byspace_tts

package daemon

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

func speechCommand(ctx context.Context) (*exec.Cmd, error) {
	cmd := exec.CommandContext(ctx, "/proc/self/exe", "__tts")
	cmd.Env = []string{}
	cmd.SysProcAttr = &unix.SysProcAttr{Pdeathsig: unix.SIGKILL}
	return cmd, nil
}

// Only the original executable can start a worker. It gets one request over
// inherited anonymous pipes, no configurable library path and no listener.
func ServeTTS() error {
	for _, fd := range []string{"0", "1"} {
		name, e := os.Readlink("/proc/self/fd/" + fd)
		if e != nil || !strings.HasPrefix(name, "pipe:[") {
			return offlineFailure
		}
	}
	parent, e := os.Stat(fmt.Sprintf("/proc/%d/exe", os.Getppid()))
	self, err := os.Stat("/proc/self/exe")
	if e != nil || err != nil || !os.SameFile(parent, self) || !ttsReady() {
		return offlineFailure
	}
	// PR_SET_NO_NEW_PRIVS applies to the calling thread and its descendants.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0) != nil || unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) != nil {
		return offlineFailure
	}
	return serveUtterance()
}

// Use sealed anonymous files. Preloading ORT by its SONAME satisfies the
// API library's dependency without extracting shared objects into a workspace.
func loadSpeechLibrary(data string) (uintptr, *os.File, error) {
	fd, e := unix.MemfdCreate("byspace-speech", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if e != nil {
		return 0, nil, offlineFailure
	}
	f := os.NewFile(uintptr(fd), "speech")
	if _, e = f.WriteString(data); e != nil {
		f.Close()
		return 0, nil, offlineFailure
	}
	if _, e = unix.FcntlInt(f.Fd(), unix.F_ADD_SEALS, unix.F_SEAL_SEAL|unix.F_SEAL_WRITE|unix.F_SEAL_SHRINK|unix.F_SEAL_GROW); e != nil {
		f.Close()
		return 0, nil, offlineFailure
	}
	h, e := purego.Dlopen(fmt.Sprintf("/proc/self/fd/%d", fd), purego.RTLD_NOW|purego.RTLD_LOCAL)
	if e != nil {
		f.Close()
		return 0, nil, offlineFailure
	}
	return h, f, nil
}

func withSpeechLibrary(render speechRender) ([]byte, error) {
	ort, of, e := loadSpeechLibrary(ttsORT)
	if e != nil {
		return nil, e
	}
	defer of.Close()
	defer purego.Dlclose(ort)
	api, af, e := loadSpeechLibrary(ttsAPI)
	if e != nil {
		return nil, e
	}
	defer af.Close()
	defer purego.Dlclose(api)
	return render(func(name string) (uintptr, error) { return purego.Dlsym(api, name) })
}
