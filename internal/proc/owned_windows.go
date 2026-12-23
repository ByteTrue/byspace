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
	application, err := windows.UTF16PtrFromString(path)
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
	commandLine, err := windows.UTF16PtrFromString(line)
	if err != nil {
		return nil, nil, err
	}
	var directory *uint16
	if dir != "" {
		directory, err = windows.UTF16PtrFromString(dir)
		if err != nil {
			return nil, nil, err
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

	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("create process job: %w", err)
	}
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
	defer func() {
		if err != nil {
			closeJob()
		}
	}()
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return nil, closeJob, fmt.Errorf("configure process job: %w", err)
	}

	attributes, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return nil, closeJob, err
	}
	defer attributes.Delete()
	const procThreadAttributeJobList = 0x0002000d
	if err = attributes.Update(procThreadAttributeJobList, unsafe.Pointer(&job), unsafe.Sizeof(job)); err != nil {
		return nil, closeJob, fmt.Errorf("set atomic process job: %w", err)
	}
	security := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), InheritHandle: 1}
	null, err := windows.CreateFile(windows.StringToUTF16Ptr("NUL"), windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, &security, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, closeJob, err
	}
	defer windows.CloseHandle(null)
	handles := []windows.Handle{null}
	output := null
	if stdout != nil {
		current := windows.CurrentProcess()
		if err = windows.DuplicateHandle(current, windows.Handle(stdout.Fd()), current, &output, 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
			return nil, closeJob, err
		}
		defer windows.CloseHandle(output)
		handles = append(handles, output)
	}
	if err = attributes.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles[0]), uintptr(len(handles))*unsafe.Sizeof(handles[0])); err != nil {
		return nil, closeJob, err
	}
	startup := windows.StartupInfoEx{ProcThreadAttributeList: attributes.List()}
	startup.Cb = uint32(unsafe.Sizeof(startup))
	startup.Flags = windows.STARTF_USESTDHANDLES
	startup.StdInput, startup.StdOutput, startup.StdErr = null, output, null
	var created windows.ProcessInformation
	flags |= windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT
	if err = windows.CreateProcess(application, commandLine, nil, nil, true, flags, &block[0], directory, &startup.StartupInfo, &created); err != nil {
		return nil, closeJob, fmt.Errorf("create owned process: %w", err)
	}
	runtime.KeepAlive(block)
	runtime.KeepAlive(handles)
	defer windows.CloseHandle(created.Thread)
	defer windows.CloseHandle(created.Process)
	// Retain CreateProcess's handle until FindProcess has opened its own: even a root that
	// exits immediately must not have its PID recycled before Wait acquires the handle.
	process, err = os.FindProcess(int(created.ProcessId))
	if err != nil {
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
