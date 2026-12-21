package providers

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/ByteTrue/byspace/internal/execres"
	"github.com/ByteTrue/byspace/internal/proc"
)

// CheckLaunchAvailability runs only the selected launcher's version command. It does
// not start a session, discover models, or fall back from an explicit command.
func CheckLaunchAvailability(ctx context.Context, cfg LaunchConfig) error {
	spec, command, argv, err := ProviderCommandForLaunch(cfg)
	if err != nil {
		return err
	}
	switch spec.Protocol {
	case "pi-rpc", "codex-rpc", "claude-stream", "acp", "omp-rpc", "msp", "opencode-http":
	default:
		return fmt.Errorf("availability is unsupported for protocol %q", spec.Protocol)
	}
	if spec.Protocol == "opencode-http" {
		command = strings.TrimSuffix(command, " acp")
		if strings.HasPrefix(command, "http://") || strings.HasPrefix(command, "https://") {
			return fmt.Errorf("availability of a remote OpenCode server requires a connection check")
		}
	}
	candidates := []string{command}
	if !strings.ContainsAny(command, `/\`) {
		candidates = execres.Enumerate(command)
	}
	if len(candidates) == 0 {
		return fmt.Errorf("provider command not found: %s", command)
	}
	args := append([]string(nil), argv[min(1, len(argv)):]...)
	args = append(args, "--version")
	env := cfg.Env
	if len(env) == 0 {
		env = os.Environ()
	}
	var lastErr error
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return err
		}
		cmd := proc.CommandContext(ctx, candidate, args...)
		cmd.Dir = cfg.Cwd
		cmd.Env = execres.AppendStandardDirs(env)
		// Version output is not needed for availability; discard it rather than retaining
		// arbitrary CLI output (which may contain account or environment details).
		if err := cmd.Run(); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return fmt.Errorf("provider version probe failed: %w", lastErr)
}
