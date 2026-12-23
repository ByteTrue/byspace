package providers

import (
	"context"
	"io"
	"os/exec"

	"github.com/ByteTrue/byspace/internal/proc"
)

// Drain both provider pipes independently of Wait. done belongs to the
// session, so CloseAndWait can wait for the last parsed stdout frame too.
func readProviderOutput(process *proc.OwnedProcess, read func(io.Reader), done chan struct{}) {
	readProviderOutputTo(process, read, done, io.Discard)
}

func readProviderOutputTo(process *proc.OwnedProcess, read func(io.Reader), done chan struct{}, stderr io.Writer) {
	if stderr == nil {
		stderr = io.Discard
	}
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		defer process.Stderr.Close()
		_, _ = io.Copy(stderr, process.Stderr)
	}()
	go func() {
		defer close(done)
		defer process.Stdout.Close()
		read(process.Stdout)
		<-stderrDone
	}()
}

func defaultStartProcess(ctx context.Context, command string, args []string, dir string, env []string) (*exec.Cmd, error) {
	cmd := proc.CommandContext(ctx, command, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.SysProcAttr = proc.OwnProcessGroup(cmd.SysProcAttr)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}
