//go:build windows

package providers

import (
	"context"
	"os"
	"os/exec"

	"github.com/ByteTrue/byspace/internal/proc"
)

func startOpenCodeProcess(_ context.Context, command string, args []string, dir string, env []string) (*openCodeProcess, error) {
	stdout, output, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer output.Close()
	process, stop, err := proc.StartOwnedProcessWithOutput(command, args, dir, env, output)
	if err != nil {
		_ = stdout.Close()
		return nil, err
	}
	return &openCodeProcess{
		stdout: stdout,
		root:   process,
		wait: func() error {
			state, err := process.Wait()
			if err == nil && !state.Success() {
				return &exec.ExitError{ProcessState: state}
			}
			return err
		},
		stop: stop,
	}, nil
}
