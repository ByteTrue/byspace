//go:build !windows

package providers

import (
	"context"
	"os"

	"github.com/ByteTrue/byspace/internal/proc"
)

func startOpenCodeProcess(ctx context.Context, command string, args []string, dir string, env []string) (*openCodeProcess, error) {
	stdout, output, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer output.Close()
	cmd := proc.CommandContext(ctx, command, args...)
	cmd.Dir, cmd.Env, cmd.Stdout = dir, env, output
	cmd.SysProcAttr = proc.OwnProcessGroup(cmd.SysProcAttr)
	if err := cmd.Start(); err != nil {
		_ = stdout.Close()
		return nil, err
	}
	return &openCodeProcess{root: cmd.Process, wait: cmd.Wait, stdout: stdout}, nil
}
