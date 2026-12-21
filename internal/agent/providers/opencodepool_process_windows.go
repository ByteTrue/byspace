//go:build windows

package providers

import (
	"context"
	"os/exec"

	"github.com/ByteTrue/byspace/internal/proc"
)

func startOpenCodeProcess(_ context.Context, command string, args []string, dir string, env []string) (*openCodeProcess, error) {
	process, stop, err := proc.StartOwnedProcess(command, args, dir, env)
	if err != nil {
		return nil, err
	}
	return &openCodeProcess{
		root: process,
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
