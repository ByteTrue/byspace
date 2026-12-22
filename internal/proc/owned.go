package proc

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"
)

// OwnedProcess keeps Wait independent of stream readers. exec.Cmd.StdoutPipe cannot be used
// here: Wait closes that reader even when the provider's last frames have not been consumed.
// The caller drains and closes Stdout and Stderr, then reports completion to Drain.
type OwnedProcess struct {
	Stdin     *os.File
	Stdout    *os.File
	Stderr    *os.File
	Done      chan struct{}
	cmd       *exec.Cmd
	identity  string
	waitErr   error
	closeOnce sync.Once
	closeErr  error
}

func StartOwned(cmd *exec.Cmd) (*OwnedProcess, error) {
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		stdinR.Close()
		stdinW.Close()
		return nil, err
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		stdinR.Close()
		stdinW.Close()
		stdoutR.Close()
		stdoutW.Close()
		return nil, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdinR, stdoutW, stderrW
	cmd.SysProcAttr = OwnProcessGroup(cmd.SysProcAttr)
	err = cmd.Start()
	_ = stdinR.Close()
	_ = stdoutW.Close()
	_ = stderrW.Close()
	if err != nil {
		stdinW.Close()
		stdoutR.Close()
		stderrR.Close()
		return nil, err
	}
	p := &OwnedProcess{Stdin: stdinW, Stdout: stdoutR, Stderr: stderrR, Done: make(chan struct{}), cmd: cmd, identity: CaptureProcessIdentity(cmd.Process.Pid)}
	go func() { p.waitErr = cmd.Wait(); close(p.Done) }()
	return p, nil
}

func (p *OwnedProcess) Wait() error {
	<-p.Done
	return p.waitErr
}

// Close allows stdin EOF to flush provider state before signalling the owned tree. Even a
// completed launcher can leave descendants behind, so root completion never skips tree cleanup.
func (p *OwnedProcess) Close() error {
	p.closeOnce.Do(func() {
		_ = p.Stdin.Close()
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case <-p.Done:
		case <-timer.C:
		}
		p.closeErr = ShutdownProcessTree(p.cmd.Process.Pid, p.Done, p.identity)
		select {
		case <-p.Done:
		case <-time.After(2 * time.Second):
			p.closeErr = errors.Join(p.closeErr, fmt.Errorf("provider Wait did not complete after shutdown (pid %d)", p.cmd.Process.Pid))
		}
	})
	return p.closeErr
}

// Drain bounds readers left open by a descendant which escaped the owned group. It runs only
// after Close, and does not truncate the normal buffered tail merely because Wait completed.
func (p *OwnedProcess) Drain(done <-chan struct{}) error {
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
		_ = p.Stdout.Close()
		_ = p.Stderr.Close()
		return errors.Join(p.closeErr, fmt.Errorf("provider output did not close after tree shutdown (pid %d)", p.cmd.Process.Pid))
	}
}
