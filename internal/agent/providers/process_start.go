package providers

import (
	"context"
	"os/exec"

	"github.com/ByteTrue/byspace/internal/proc"
)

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
