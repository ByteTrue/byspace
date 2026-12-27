//go:build windows

package proc

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// StartOwnedProcess starts a background process with null stdio in a private kill-on-close job.
// closeJob retires the whole tree; the caller owns Process.Wait. The job handle is neither named
// nor inherited, so only this owner keeps the tree alive. Requires Windows 10 or later.
//
// Assignment via PROC_THREAD_ATTRIBUTE_JOB_LIST happens inside CreateProcess, before any child
// code runs. Assigning after Start (even with CREATE_SUSPENDED) can orphan a process if the owner
// dies between creation and assignment. Fail closed if atomic job assignment is unavailable.
func StartOwnedProcess(command string, args []string, dir string, env []string) (*os.Process, func(), error) {
	return startOwnedProcess(command, args, dir, env, nil)
}

// StartOwnedProcessWithOutput preserves atomic job assignment while exposing stdout to the owner.
// The supplied file is not inherited directly; only a private duplicate is passed to the child.
func StartOwnedProcessWithOutput(command string, args []string, dir string, env []string, stdout *os.File) (*os.Process, func(), error) {
	return startOwnedProcess(command, args, dir, env, stdout)
}

// OwnedJobStdio names the handles the child receives. The caller creates them inheritable;
// LaunchOwnedJob lists only these handles for inheritance.
type OwnedJobStdio struct {
	Stdin  windows.Handle
	Stdout windows.Handle
	Stderr windows.Handle
}

// OwnedJobLaunch describes a child created atomically inside a new kill-on-close job.
// Application is the executable path, CommandLine is the quoted command line, a non-empty
// Directory sets the working directory, and EnvironmentBlock is a UTF-16 block (nil inherits).
type OwnedJobLaunch struct {
	Application      string
	CommandLine      string
	Directory        string
	EnvironmentBlock []uint16
	Stdio            OwnedJobStdio
	CreationFlags    uint32
}

// OwnedJob is the child and job created by LaunchOwnedJob. The caller owns both handles.
type OwnedJob struct {
	JobHandle     windows.Handle
	ProcessHandle windows.Handle
	ProcessID     uint32
}

// LaunchOwnedJob creates a child atomically inside a private kill-on-close job through
// PROC_THREAD_ATTRIBUTE_JOB_LIST and an explicit handle list. Only the three stdio handles are
// inheritable; the job handle is not inherited. On error every handle created here is closed.
func LaunchOwnedJob(launch OwnedJobLaunch) (OwnedJob, error) {
	application, err := windows.UTF16PtrFromString(launch.Application)
	if err != nil {
		return OwnedJob{}, err
	}
	commandLine, err := windows.UTF16PtrFromString(launch.CommandLine)
	if err != nil {
		return OwnedJob{}, err
	}
	var directory *uint16
	if launch.Directory != "" {
		directory, err = windows.UTF16PtrFromString(launch.Directory)
		if err != nil {
			return OwnedJob{}, err
		}
	}
	var environment *uint16
	if launch.EnvironmentBlock != nil {
		if len(launch.EnvironmentBlock) == 0 {
			return OwnedJob{}, fmt.Errorf("empty process environment")
		}
		environment = &launch.EnvironmentBlock[0]
	}
	handles, err := stdioHandleList(launch.Stdio)
	if err != nil {
		return OwnedJob{}, err
	}

	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return OwnedJob{}, fmt.Errorf("create process job: %w", err)
	}
	created := false
	defer func() {
		if !created {
			_ = windows.CloseHandle(job)
		}
	}()
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return OwnedJob{}, fmt.Errorf("configure process job: %w", err)
	}

	attributes, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return OwnedJob{}, err
	}
	defer attributes.Delete()
	const procThreadAttributeJobList = 0x0002000d
	if err = attributes.Update(procThreadAttributeJobList, unsafe.Pointer(&job), unsafe.Sizeof(job)); err != nil {
		return OwnedJob{}, fmt.Errorf("set atomic process job: %w", err)
	}
	if err = attributes.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles[0]), uintptr(len(handles))*unsafe.Sizeof(handles[0])); err != nil {
		return OwnedJob{}, fmt.Errorf("set process handle list: %w", err)
	}
	startup := windows.StartupInfoEx{ProcThreadAttributeList: attributes.List()}
	startup.Cb = uint32(unsafe.Sizeof(startup))
	startup.Flags = windows.STARTF_USESTDHANDLES
	startup.StdInput, startup.StdOutput, startup.StdErr = launch.Stdio.Stdin, launch.Stdio.Stdout, launch.Stdio.Stderr
	flags := launch.CreationFlags | windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT
	var processInfo windows.ProcessInformation
	if err = windows.CreateProcess(application, commandLine, nil, nil, true, flags, environment, directory, &startup.StartupInfo, &processInfo); err != nil {
		return OwnedJob{}, fmt.Errorf("create owned process: %w", err)
	}
	runtime.KeepAlive(job)
	runtime.KeepAlive(launch.EnvironmentBlock)
	runtime.KeepAlive(handles)
	runtime.KeepAlive(application)
	runtime.KeepAlive(commandLine)
	runtime.KeepAlive(directory)
	_ = windows.CloseHandle(processInfo.Thread)
	created = true
	return OwnedJob{JobHandle: job, ProcessHandle: processInfo.Process, ProcessID: processInfo.ProcessId}, nil
}

func stdioHandleList(stdio OwnedJobStdio) ([]windows.Handle, error) {
	if stdio.Stdin == 0 || stdio.Stdin == windows.InvalidHandle ||
		stdio.Stdout == 0 || stdio.Stdout == windows.InvalidHandle ||
		stdio.Stderr == 0 || stdio.Stderr == windows.InvalidHandle {
		return nil, fmt.Errorf("invalid process stdio handle")
	}
	handles := make([]windows.Handle, 0, 3)
	for _, handle := range [...]windows.Handle{stdio.Stdin, stdio.Stdout, stdio.Stderr} {
		found := false
		for _, existing := range handles {
			if existing == handle {
				found = true
				break
			}
		}
		if !found {
			handles = append(handles, handle)
		}
	}
	return handles, nil
}

func startOwnedProcess(command string, args []string, dir string, env []string, stdout *os.File) (process *os.Process, closeJob func(), err error) {
	cmd := Command(command, args...)
	cmd.Dir, cmd.Env = dir, env
	if cmd.Err != nil {
		return nil, nil, cmd.Err
	}
	path, err := filepath.Abs(cmd.Path)
	if err != nil {
		return nil, nil, err
	}
	line := windows.ComposeCommandLine(cmd.Args)
	flags := uint32(windows.CREATE_NEW_PROCESS_GROUP)
	if cmd.SysProcAttr != nil {
		flags |= cmd.SysProcAttr.CreationFlags
		if cmd.SysProcAttr.CmdLine != "" {
			line = cmd.SysProcAttr.CmdLine
		}
	}
	// Cmd.Environ deduplicates case-insensitive Windows keys and supplies SystemRoot.
	environment := cmd.Environ()
	sort.Slice(environment, func(i, j int) bool {
		return strings.ToUpper(environment[i]) < strings.ToUpper(environment[j])
	})
	var block []uint16
	for _, entry := range environment {
		encoded, encodeErr := windows.UTF16FromString(entry)
		if encodeErr != nil {
			return nil, nil, encodeErr
		}
		block = append(block, encoded...)
	}
	block = append(block, 0)
	if len(block) < 2 {
		block = []uint16{0, 0}
	}

	security := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), InheritHandle: 1}
	null, err := windows.CreateFile(windows.StringToUTF16Ptr("NUL"), windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, &security, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, nil, err
	}
	defer windows.CloseHandle(null)
	output := null
	if stdout != nil {
		current := windows.CurrentProcess()
		if err = windows.DuplicateHandle(current, windows.Handle(stdout.Fd()), current, &output, 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
			return nil, nil, err
		}
		defer windows.CloseHandle(output)
	}
	created, err := LaunchOwnedJob(OwnedJobLaunch{
		Application:      path,
		CommandLine:      line,
		Directory:        dir,
		EnvironmentBlock: block,
		Stdio:            OwnedJobStdio{Stdin: null, Stdout: output, Stderr: null},
		CreationFlags:    flags,
	})
	if err != nil {
		return nil, nil, err
	}
	job := created.JobHandle
	var once sync.Once
	closeJob = func() {
		once.Do(func() {
			// Wait briefly for process resources during ordinary shutdown. Owner death
			// still uses kill-on-close in the kernel, without needing this code to run.
			processes := jobProcessHandles(job)
			_ = windows.TerminateJobObject(job, 1)
			deadline := time.Now().Add(2 * time.Second)
			for _, process := range processes {
				remaining := time.Until(deadline)
				if remaining > 0 {
					_, _ = windows.WaitForSingleObject(process, uint32(remaining.Milliseconds()))
				}
				_ = windows.CloseHandle(process)
			}
			_ = windows.CloseHandle(job)
		})
	}
	// Retain CreateProcess's handle until FindProcess has opened its own: even a root that
	// exits immediately must not have its PID recycled before Wait acquires the handle.
	process, err = os.FindProcess(int(created.ProcessID))
	_ = windows.CloseHandle(created.ProcessHandle)
	if err != nil {
		closeJob()
		return nil, closeJob, err
	}
	return process, closeJob, nil
}

// Keep synchronization handles before termination: ActiveProcesses can reach zero before
// Windows has released file locks. These IDs come from our job and are used only for waiting;
// termination always targets the job handle, never a PID that could have been recycled.
func jobProcessHandles(job windows.Handle) []windows.Handle {
	type processList struct {
		assigned uint32
		count    uint32
		ids      [1]uintptr
	}
	const headerSize = unsafe.Offsetof(processList{}.ids)
	capacity := uint32(16)
	for attempt := 0; attempt < 3; attempt++ {
		buffer := make([]uintptr, int(headerSize)/int(unsafe.Sizeof(uintptr(0)))+int(capacity))
		err := windows.QueryInformationJobObject(job, windows.JobObjectBasicProcessIdList, uintptr(unsafe.Pointer(&buffer[0])), uint32(len(buffer))*uint32(unsafe.Sizeof(uintptr(0))), nil)
		list := (*processList)(unsafe.Pointer(&buffer[0]))
		if err == windows.ERROR_MORE_DATA {
			capacity = list.assigned + 16
			continue
		}
		if err != nil {
			return nil
		}
		ids := unsafe.Slice(&list.ids[0], list.count)
		handles := make([]windows.Handle, 0, len(ids))
		for _, id := range ids {
			handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(id))
			if err == nil {
				handles = append(handles, handle)
			}
		}
		return handles
	}
	// A continuously growing job must not postpone its own termination indefinitely.
	return nil
}
