//go:build !windows

package daemon

import (
	"context"
	"os/exec"
)

func startProviderProcess(_ context.Context, cmd *exec.Cmd) (func() error, error) {
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd.Wait, nil
}
