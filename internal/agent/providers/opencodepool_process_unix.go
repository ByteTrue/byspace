//go:build !windows

package providers

import "context"

func startOpenCodeProcess(ctx context.Context, command string, args []string, dir string, env []string) (*openCodeProcess, error) {
	cmd, err := defaultStartProcess(ctx, command, args, dir, env)
	if err != nil {
		return nil, err
	}
	return &openCodeProcess{root: cmd.Process, wait: cmd.Wait}, nil
}
