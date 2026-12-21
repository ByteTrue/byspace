package providers

import (
	"context"
	"fmt"
	"strings"

	"github.com/ByteTrue/byspace/internal/execres"
	"github.com/ByteTrue/byspace/internal/proc"
)

// Version is a top-level OMP CLI operation, not an RPC-session command. Only a
// trailing mode selector belongs to the preset; earlier arguments may belong to a wrapper.
func providerVersionPrefix(spec ProviderSpec, argv []string) []string {
	args := append([]string(nil), argv[min(1, len(argv)):]...)
	if spec.Protocol != "omp-rpc" {
		return args
	}
	n := len(args)
	if n >= 2 && args[n-2] == "--mode" && (args[n-1] == "rpc" || args[n-1] == "rpc-ui") {
		return args[:n-2]
	}
	if n > 0 && (args[n-1] == "--mode=rpc" || args[n-1] == "--mode=rpc-ui") {
		return args[:n-1]
	}
	return args
}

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
	env := launchEnvironment(cfg)
	candidates := []string{command}
	if !strings.ContainsAny(command, `/\`) {
		candidates = execres.EnumerateEnv(command, env)
	}
	if len(candidates) == 0 {
		return fmt.Errorf("provider command not found: %s", command)
	}
	args := append(providerVersionPrefix(spec, argv), "--version")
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
