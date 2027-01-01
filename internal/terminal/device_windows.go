package terminal

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"unsafe"

	"golang.org/x/sys/windows"
)

type console struct {
	input, output     *os.File
	hpc, job, process windows.Handle
	redraw            consoleRedraw
}

func coord(s Size) windows.Coord { return windows.Coord{X: int16(s.Cols), Y: int16(s.Rows)} }

func open(l Launch) (device, error) {
	if l.Command == "cmd.exe" {
		dir, err := windows.GetSystemDirectory()
		if err != nil {
			return nil, err
		}
		l.Command = filepath.Join(dir, "cmd.exe")
		if len(l.Args) == 0 {
			l.Args = []string{"/d"}
		}
	}
	executable, err := exec.LookPath(l.Command)
	if err != nil {
		return nil, err
	}
	path, err := windows.UTF16PtrFromString(executable)
	if err != nil {
		return nil, err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{executable}, l.Args...)))
	if err != nil {
		return nil, err
	}
	cwd, err := windows.UTF16PtrFromString(l.Info.Cwd)
	if err != nil {
		return nil, err
	}
	d := &console{}
	ok := false
	defer func() {
		if !ok {
			d.Close()
		}
	}()
	in, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer in.Close()
	d.input = writer
	reader, out, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer out.Close()
	d.output = reader
	if err = windows.CreatePseudoConsole(coord(l.Size), windows.Handle(in.Fd()), windows.Handle(out.Fd()), 0, &d.hpc); err != nil {
		return nil, err
	}
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return nil, err
	}
	defer attrs.Delete()
	// Win32 requires the HPCON value itself as lpValue, not its address.
	if err = attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, unsafe.Pointer(d.hpc), unsafe.Sizeof(d.hpc)); err != nil {
		return nil, err
	}
	var si windows.StartupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))
	si.ProcThreadAttributeList = attrs.List()
	// Leave all three standard handles null so the console initializes them.
	// Otherwise cmd.exe can pick up the worker's short-lived startup pipes
	// and exit on EOF before the first ConPTY input arrives.
	si.Flags = windows.STARTF_USESTDHANDLES
	d.job, err = windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(d.job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return nil, err
	}
	// Suspend until job assignment so even an immediately spawned child is owned.
	var pi windows.ProcessInformation
	if err = windows.CreateProcess(path, line, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT|windows.CREATE_SUSPENDED, nil, cwd, &si.StartupInfo, &pi); err != nil {
		return nil, err
	}
	defer windows.CloseHandle(pi.Thread)
	d.process = pi.Process
	if err = windows.AssignProcessToJobObject(d.job, d.process); err != nil {
		windows.TerminateProcess(d.process, 1)
		return nil, err
	}
	if _, err = windows.ResumeThread(pi.Thread); err != nil {
		return nil, err
	}
	ok = true
	return d, nil
}

func (d *console) Read(b []byte) (int, error) { return d.output.Read(b) }

func (d *console) Write(b []byte) (int, error) { return d.input.Write(b) }

func (d *console) resize(s Size) error {
	if err := windows.ResizePseudoConsole(d.hpc, coord(s)); err != nil {
		return err
	}
	d.redraw.begin(s.Rows)
	return nil
}

// Both resize and observerOutput run under screen.mu. ConPTY homes the
// cursor and repaints even the blank rows up to the new bottom margin.
// A line feed at a smaller viewer's bottom margin scrolls away the prompt.
// Cursor-down instead stops at the margin, without affecting live output.
type consoleRedraw struct {
	remaining int
	header    []byte
	tail      [6]byte
}

var redrawHeader = regexp.MustCompile("^\x1b\\[\\?25l(?:\x1b\\[8;[0-9]+;[0-9]+t)?\x1b\\[H$")

func (r *consoleRedraw) begin(rows int) {
	*r = consoleRedraw{remaining: rows - 1, header: make([]byte, 0, 48)}
}

func (d *console) observerOutput(b []byte) []byte {
	r := &d.redraw
	if r.remaining == 0 {
		return b
	}
	var out []byte
	start := 0
	for i, ch := range b {
		// A resize may produce no redraw at all. Only accept ConPTY's
		// hide-cursor, optional window-size report, then home sequence.
		if r.header != nil {
			r.header = append(r.header, ch)
			if bytes.HasSuffix(r.header, []byte("\x1b[H")) {
				if !redrawHeader.Match(r.header) {
					r.remaining = 0
					break
				}
				r.header = nil
			} else if len(r.header) == cap(r.header) {
				r.remaining = 0
				break
			}
			continue
		}
		// Keep the match across pipe reads without holding up any bytes.
		copy(r.tail[:], r.tail[1:])
		r.tail[5] = ch
		switch {
		case string(r.tail[:]) == "\x1b[?25h":
			r.remaining = 0
		case string(r.tail[1:]) == "\x1b[K\r\n":
			out = append(out, b[start:i]...)
			out = append(out, "\x1b[B"...)
			start = i + 1
			r.remaining--
		}
		if r.remaining == 0 {
			break
		}
	}
	if start == 0 {
		return b
	}
	return append(out, b[start:]...)
}

func (d *console) wait() int {
	_, err := windows.WaitForSingleObject(d.process, windows.INFINITE)
	var code uint32
	if err != nil || windows.GetExitCodeProcess(d.process, &code) != nil {
		return -1
	}
	return int(code)
}

func (d *console) kill() error { return windows.TerminateJobObject(d.job, 1) }

func (d *console) Close() error {
	if d.job != 0 {
		windows.CloseHandle(d.job)
	}
	if d.process != 0 {
		windows.CloseHandle(d.process)
	}
	if d.input != nil {
		d.input.Close()
	}
	if d.hpc != 0 {
		windows.ClosePseudoConsole(d.hpc)
	}
	if d.output != nil {
		d.output.Close()
	}
	return nil
}
