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
	verbatim   bool
	hide       bool
	statusPath string
	drainMs    int64
	command    string
	args       []string
}

// Node's child_process cannot create a Job Object atomically at process creation. This
// helper owns a private kill-on-close job and creates the requested command directly inside
// it through PROC_THREAD_ATTRIBUTE_JOB_LIST, matching internal/proc/owned_windows.go.
// The helper stays alive until every process in the job exits. Killing the helper closes the
// last job handle and the kernel terminates the whole tree, including descendants whose
// intermediate parents already exited or that still hold the node runner's stdio pipes.
func main() {
	opts, err := parseArgs(os.Args[1:])
	if err != nil {
		reportFailure(opts.statusPath, err)
		os.Exit(2)
	}
	code, err := run(opts)
	if err != nil {
		reportFailure(opts.statusPath, err)
		os.Exit(1)
	}
	os.Exit(int(code))
}

func reportFailure(statusPath string, err error) {
	if statusPath != "" {
		writeErr := os.WriteFile(statusPath, []byte(err.Error()), 0o600)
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

func commandLine(command string, args []string, verbatim bool) string {
	if verbatim {
		if len(args) == 0 {
			return command
		}
		return command + " " + strings.Join(args, " ")
	}
	return windows.ComposeCommandLine(append([]string{command}, args...))
}

func run(opts options) (uint32, error) {
	command, args := opts.command, opts.args
	executable, err := resolveCommand(command)
	if err != nil {
		return 1, err
	}
	application, err := windows.UTF16PtrFromString(executable)
	if err != nil {
		return 1, err
	}
	line, err := windows.UTF16PtrFromString(commandLine(command, args, opts.verbatim))
	if err != nil {
		return 1, err
	}

	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 1, fmt.Errorf("owned-process: create job: %w", err)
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
		return 1, fmt.Errorf("owned-process: configure job: %w", err)
	}

	attributes, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return 1, fmt.Errorf("owned-process: attribute list: %w", err)
	}
	defer attributes.Delete()
	const procThreadAttributeJobList = 0x0002000d
	if err = attributes.Update(procThreadAttributeJobList, unsafe.Pointer(&job), unsafe.Sizeof(job)); err != nil {
		return 1, fmt.Errorf("owned-process: job attribute: %w", err)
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
			return 1, fmt.Errorf("owned-process: stdio: %w", err)
		}
		stdio[index] = prepared
	}
	handles := []windows.Handle{stdio[0].handle, stdio[1].handle, stdio[2].handle}
	if err = attributes.Update(
		windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
		unsafe.Pointer(&handles[0]),
		uintptr(len(handles))*unsafe.Sizeof(handles[0]),
	); err != nil {
		return 1, fmt.Errorf("owned-process: handle list: %w", err)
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
		return 1, fmt.Errorf("owned-process: launch %s: %w", command, err)
	}
	runtime.KeepAlive(job)
	runtime.KeepAlive(handles)
	closeStdio()
	_ = windows.CloseHandle(created.Thread)
	defer windows.CloseHandle(created.Process)

	if _, err = windows.WaitForSingleObject(created.Process, windows.INFINITE); err != nil {
		return 1, fmt.Errorf("owned-process: wait root: %w", err)
	}
	var exitCode uint32
	if err = windows.GetExitCodeProcess(created.Process, &exitCode); err != nil {
		return 1, fmt.Errorf("owned-process: exit code: %w", err)
	}
	if err = waitJobEmpty(job, opts.drainMs); err != nil {
		return 1, err
	}
	return exitCode, nil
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

func waitJobEmpty(job windows.Handle, drainMs int64) error {
	var drainDeadline time.Time
	if drainMs >= 0 {
		drainDeadline = time.Now().Add(time.Duration(drainMs) * time.Millisecond)
	}
	terminating := false
	var terminateDeadline time.Time
	for {
		var accounting jobAccounting
		var returned uint32
		if err := windows.QueryInformationJobObject(
			job,
			windows.JobObjectBasicAccountingInformation,
			uintptr(unsafe.Pointer(&accounting)),
			uint32(unsafe.Sizeof(accounting)),
			&returned,
		); err != nil {
			return fmt.Errorf("owned-process: inspect job: %w", err)
		}
		if accounting.ActiveProcesses == 0 {
			return nil
		}
		now := time.Now()
		if !terminating && drainMs >= 0 && !now.Before(drainDeadline) {
			if err := windows.TerminateJobObject(job, 1); err != nil {
				return fmt.Errorf("owned-process: terminate lingering descendants: %w", err)
			}
			terminating = true
			terminateDeadline = now.Add(2 * time.Second)
			continue
		}
		if terminating && !now.Before(terminateDeadline) {
			return errors.New("owned-process: lingering descendants did not exit after terminate")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
