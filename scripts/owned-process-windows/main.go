//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type options struct {
	verbatim       bool
	hide           bool
	statusPath     string
	rootStatusPath string
	controlPath    string
	parentPid      uint32
	drainMs        int64
	command        string
	args           []string
}

// Node's child_process cannot create a Job Object atomically at process creation. This
// helper owns a private kill-on-close job and creates the requested command directly inside
// it through PROC_THREAD_ATTRIBUTE_JOB_LIST, matching internal/proc/owned_windows.go.
// The helper stays alive until every process in the job exits, reporting the root exit code
// and allowing the parent to stop the job after a root exit. It also exits if its Node parent
// disappears so the job handle closes and the kernel terminates the whole tree.
func main() {
	opts, err := parseArgs(os.Args[1:])
	if err != nil {
		reportFailure(opts.statusPath, "launch", err)
		os.Exit(2)
	}
	code, launched, err := run(opts)
	if err != nil {
		kind := "launch"
		if launched {
			kind = "cleanup"
		}
		reportFailure(opts.statusPath, kind, err)
		os.Exit(1)
	}
	os.Exit(int(code))
}

func reportFailure(statusPath, kind string, err error) {
	if statusPath != "" {
		writeErr := os.WriteFile(statusPath, []byte(kind+"\t"+err.Error()), 0o600)
		if writeErr == nil {
			return
		}
		fmt.Fprintf(os.Stderr, "owned-process: write status: %v\n", writeErr)
	}
	fmt.Fprintln(os.Stderr, err)
}

func parseArgs(argv []string) (options, error) {
	opts := options{drainMs: -1}
	for len(argv) > 0 {
		switch argv[0] {
		case "--":
			argv = argv[1:]
			if len(argv) == 0 || argv[0] == "" {
				return opts, errors.New("owned-process: missing command")
			}
			opts.command, opts.args = argv[0], argv[1:]
			return opts, nil
		case "--verbatim":
			opts.verbatim = true
		case "--hide":
			opts.hide = true
		case "--status":
			if len(argv) < 2 || argv[1] == "" {
				return opts, errors.New("owned-process: --status requires a path")
			}
			opts.statusPath = argv[1]
			argv = argv[1:]
		case "--root-status":
			if len(argv) < 2 || argv[1] == "" {
				return opts, errors.New("owned-process: --root-status requires a path")
			}
			opts.rootStatusPath = argv[1]
			argv = argv[1:]
		case "--control":
			if len(argv) < 2 || argv[1] == "" {
				return opts, errors.New("owned-process: --control requires a path")
			}
			opts.controlPath = argv[1]
			argv = argv[1:]
		case "--parent-pid":
			if len(argv) < 2 {
				return opts, errors.New("owned-process: --parent-pid requires a pid")
			}
			value, err := strconv.ParseUint(argv[1], 10, 32)
			if err != nil {
				return opts, fmt.Errorf("owned-process: invalid --parent-pid value %q", argv[1])
			}
			opts.parentPid = uint32(value)
			argv = argv[1:]
		case "--drain-ms":
			if len(argv) < 2 {
				return opts, errors.New("owned-process: --drain-ms requires milliseconds")
			}
			value, err := strconv.ParseInt(argv[1], 10, 64)
			if err != nil || value < 0 {
				return opts, fmt.Errorf("owned-process: invalid --drain-ms value %q", argv[1])
			}
			opts.drainMs = value
			argv = argv[1:]
		default:
			return opts, fmt.Errorf("owned-process: unknown option %q", argv[0])
		}
		argv = argv[1:]
	}
	return opts, errors.New("owned-process: missing -- command")
}

func resolveCommand(command string) (string, error) {
	path, err := exec.LookPath(command)
	if err != nil {
		return "", fmt.Errorf("owned-process: %s: %w", command, err)
	}
	return filepath.Abs(path)
}

type preparedHandle struct {
	handle windows.Handle
	owned  bool
}

func (p *preparedHandle) close() {
	if p.owned && p.handle != 0 {
		_ = windows.CloseHandle(p.handle)
	}
	p.owned = false
	p.handle = 0
}

func inheritStdHandle(std uint32) (preparedHandle, error) {
	current := windows.CurrentProcess()
	h, err := windows.GetStdHandle(std)
	if err == nil && h != 0 && h != windows.InvalidHandle {
		var duplicate windows.Handle
		if err := windows.DuplicateHandle(current, h, current, &duplicate, 0, true, windows.DUPLICATE_SAME_ACCESS); err == nil {
			return preparedHandle{handle: duplicate, owned: true}, nil
		}
		if err := windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err == nil {
			return preparedHandle{handle: h}, nil
		}
	}
	security := windows.SecurityAttributes{
		Length:        uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		InheritHandle: 1,
	}
	nul, err := windows.CreateFile(
		windows.StringToUTF16Ptr("NUL"),
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		&security,
		windows.OPEN_EXISTING,
		0,
		0,
	)
	if err != nil {
		return preparedHandle{}, err
	}
	return preparedHandle{handle: nul, owned: true}, nil
}

func closeOwnStdio() {
	for _, std := range []uint32{
		windows.STD_INPUT_HANDLE,
		windows.STD_OUTPUT_HANDLE,
		windows.STD_ERROR_HANDLE,
	} {
		handle, err := windows.GetStdHandle(std)
		if err == nil && handle != 0 && handle != windows.InvalidHandle {
			_ = windows.CloseHandle(handle)
		}
		_ = windows.SetStdHandle(std, windows.InvalidHandle)
	}
}

func commandLine(command string, args []string, verbatim bool) string {
	if verbatim {
		if len(args) == 0 {
			return command
		}
		return command + " " + strings.Join(args, " ")
	}
	return windows.ComposeCommandLine(append([]string{command}, args...))
}

func openParentHandle(pid uint32) (windows.Handle, error) {
	if pid == 0 {
		return 0, nil
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, fmt.Errorf("owned-process: open parent %d: %w", pid, err)
	}
	return handle, nil
}

func shouldStop(controlPath string, parent windows.Handle) bool {
	if controlPath != "" {
		if _, err := os.Stat(controlPath); err == nil {
			return true
		}
	}
	if parent != 0 {
		event, err := windows.WaitForSingleObject(parent, 0)
		if err == nil && event == windows.WAIT_OBJECT_0 {
			return true
		}
	}
	return false
}

func writeRootStatus(path string, code uint32) error {
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, []byte(strconv.FormatUint(uint64(code), 10)), 0o600); err != nil {
		return fmt.Errorf("owned-process: write root status: %w", err)
	}
	if err := os.Rename(temporary, path); err != nil {
		_ = os.Remove(temporary)
		return fmt.Errorf("owned-process: publish root status: %w", err)
	}
	return nil
}

func run(opts options) (uint32, bool, error) {
	parent, err := openParentHandle(opts.parentPid)
	if err != nil {
		return 0, false, err
	}
	if parent != 0 {
		defer windows.CloseHandle(parent)
	}
	if shouldStop(opts.controlPath, parent) {
		return 1, false, nil
	}
	command, args := opts.command, opts.args
	executable, err := resolveCommand(command)
	if err != nil {
		return 0, false, err
	}
	application, err := windows.UTF16PtrFromString(executable)
	if err != nil {
		return 0, false, err
	}
	line, err := windows.UTF16PtrFromString(commandLine(command, args, opts.verbatim))
	if err != nil {
		return 0, false, err
	}

	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, false, fmt.Errorf("owned-process: create job: %w", err)
	}
	defer windows.CloseHandle(job)
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)),
		uint32(unsafe.Sizeof(limits)),
	); err != nil {
		return 0, false, fmt.Errorf("owned-process: configure job: %w", err)
	}

	attributes, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return 0, false, fmt.Errorf("owned-process: attribute list: %w", err)
	}
	defer attributes.Delete()
	const procThreadAttributeJobList = 0x0002000d
	if err = attributes.Update(procThreadAttributeJobList, unsafe.Pointer(&job), unsafe.Sizeof(job)); err != nil {
		return 0, false, fmt.Errorf("owned-process: job attribute: %w", err)
	}

	stdio := make([]preparedHandle, 3)
	closeStdio := func() {
		for index := range stdio {
			stdio[index].close()
		}
	}
	defer closeStdio()
	for index, std := range []uint32{
		windows.STD_INPUT_HANDLE,
		windows.STD_OUTPUT_HANDLE,
		windows.STD_ERROR_HANDLE,
	} {
		prepared, err := inheritStdHandle(std)
		if err != nil {
			return 0, false, fmt.Errorf("owned-process: stdio: %w", err)
		}
		stdio[index] = prepared
	}
	handles := []windows.Handle{stdio[0].handle, stdio[1].handle, stdio[2].handle}
	if err = attributes.Update(
		windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
		unsafe.Pointer(&handles[0]),
		uintptr(len(handles))*unsafe.Sizeof(handles[0]),
	); err != nil {
		return 0, false, fmt.Errorf("owned-process: handle list: %w", err)
	}

	startup := windows.StartupInfoEx{ProcThreadAttributeList: attributes.List()}
	startup.Cb = uint32(unsafe.Sizeof(startup))
	startup.Flags = windows.STARTF_USESTDHANDLES
	startup.StdInput, startup.StdOutput, startup.StdErr = handles[0], handles[1], handles[2]
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT)
	if opts.hide {
		flags |= windows.CREATE_NO_WINDOW
	}
	var created windows.ProcessInformation
	if err = windows.CreateProcess(
		application,
		line,
		nil,
		nil,
		true,
		flags,
		nil,
		nil,
		&startup.StartupInfo,
		&created,
	); err != nil {
		return 0, false, fmt.Errorf("owned-process: launch %s: %w", command, err)
	}
	runtime.KeepAlive(job)
	runtime.KeepAlive(handles)
	closeStdio()
	closeOwnStdio()
	_ = windows.CloseHandle(created.Thread)
	defer windows.CloseHandle(created.Process)

	stopped, err := waitForRoot(created.Process, opts, parent)
	if err != nil {
		return 0, true, err
	}
	if stopped {
		if err := stopJob(job); err != nil {
			return 0, true, err
		}
		return 1, true, nil
	}
	var exitCode uint32
	if err = windows.GetExitCodeProcess(created.Process, &exitCode); err != nil {
		return 0, true, fmt.Errorf("owned-process: exit code: %w", err)
	}
	if opts.rootStatusPath != "" {
		if err = writeRootStatus(opts.rootStatusPath, exitCode); err != nil {
			return 0, true, err
		}
	}
	if err = waitJobEmpty(job, opts, parent); err != nil {
		return 0, true, err
	}
	return exitCode, true, nil
}

func waitForRoot(root windows.Handle, opts options, parent windows.Handle) (bool, error) {
	for {
		event, err := windows.WaitForSingleObject(root, 25)
		if err != nil {
			return false, fmt.Errorf("owned-process: wait root: %w", err)
		}
		if event == windows.WAIT_OBJECT_0 {
			return false, nil
		}
		if event != uint32(windows.WAIT_TIMEOUT) {
			return false, fmt.Errorf("owned-process: wait root returned %d", event)
		}
		if shouldStop(opts.controlPath, parent) {
			return true, nil
		}
	}
}

type jobAccounting struct {
	TotalUserTime             int64
	TotalKernelTime           int64
	ThisPeriodTotalUserTime   int64
	ThisPeriodTotalKernelTime int64
	TotalPageFaultCount       uint32
	TotalProcesses            uint32
	ActiveProcesses           uint32
	TotalTerminatedProcesses  uint32
}

func jobActiveProcesses(job windows.Handle) (uint32, error) {
	var accounting jobAccounting
	var returned uint32
	if err := windows.QueryInformationJobObject(
		job,
		windows.JobObjectBasicAccountingInformation,
		uintptr(unsafe.Pointer(&accounting)),
		uint32(unsafe.Sizeof(accounting)),
		&returned,
	); err != nil {
		return 0, fmt.Errorf("owned-process: inspect job: %w", err)
	}
	return accounting.ActiveProcesses, nil
}

func stopJob(job windows.Handle) error {
	if err := windows.TerminateJobObject(job, 1); err != nil {
		return fmt.Errorf("owned-process: terminate lingering descendants: %w", err)
	}
	return awaitJobEmpty(job, 2*time.Second)
}

func awaitJobEmpty(job windows.Handle, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		active, err := jobActiveProcesses(job)
		if err != nil {
			return err
		}
		if active == 0 {
			return nil
		}
		if !time.Now().Before(deadline) {
			return errors.New("owned-process: lingering descendants did not exit after terminate")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitJobEmpty(job windows.Handle, opts options, parent windows.Handle) error {
	var drainDeadline time.Time
	if opts.drainMs >= 0 {
		drainDeadline = time.Now().Add(time.Duration(opts.drainMs) * time.Millisecond)
	}
	for {
		active, err := jobActiveProcesses(job)
		if err != nil {
			return err
		}
		if active == 0 {
			return nil
		}
		now := time.Now()
		if shouldStop(opts.controlPath, parent) || (opts.drainMs >= 0 && !now.Before(drainDeadline)) {
			return stopJob(job)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
