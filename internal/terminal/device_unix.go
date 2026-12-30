//go:build !windows

package terminal

import (
	"os"
	"os/exec"

	"github.com/creack/pty"
)

type unixTerminal struct {
	*os.File
	cmd *exec.Cmd
}

func winsize(s Size) *pty.Winsize { return &pty.Winsize{Rows: uint16(s.Rows), Cols: uint16(s.Cols)} }

func open(l Launch) (device, error) {
	cmd := exec.Command(l.Command, l.Args...)
	cmd.Dir = l.Info.Cwd
	cmd.Env = append(cmd.Environ(), "TERM=xterm-256color", "BYSPACE_TERMINAL_ID="+l.Info.ID)
	f, err := pty.StartWithSize(cmd, winsize(l.Size))
	if err != nil {
		return nil, err
	}
	return &unixTerminal{f, cmd}, nil
}

func (d *unixTerminal) resize(s Size) error { return pty.Setsize(d.File, winsize(s)) }

func (d *unixTerminal) wait() error { return d.cmd.Wait() }

func (d *unixTerminal) kill() error { return d.cmd.Process.Kill() }
