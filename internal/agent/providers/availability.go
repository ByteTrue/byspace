package providers

import (
	"context"
	"fmt"
	"strings"

	"github.com/ByteTrue/byspace/internal/execres"
	"github.com/ByteTrue/byspace/internal/proc"
	"github.com/ByteTrue/byspace/internal/providercommand"
)

// Only established native CLI contracts may remove session arguments. An
// explicit ACP override of a native ID is not evidence of that CLI contract.
func providerVersionPrefix(spec ProviderSpec, argv []string, config map[string]any) []string {
	args := append([]string(nil), argv[min(1, len(argv)):]...)
	family, protocol := spec.ID, spec.Protocol
	if base := configStringField(config, "extends"); base == "acp" {
		protocol = "acp"
	} else if base != "" {
		family = base
	}
	if protocol == "omp-rpc" {
		n := len(args)
		if n >= 2 && args[n-2] == "--mode" && (args[n-1] == "rpc" || args[n-1] == "rpc-ui") {
			return args[:n-2]
		}
		if n > 0 && (args[n-1] == "--mode=rpc" || args[n-1] == "--mode=rpc-ui") {
			return args[:n-1]
		}
	}
	if protocol == "acp" {
		switch family {
		case "copilot":
			if n := len(args); n > 0 && args[n-1] == "--acp" {
				return args[:n-1]
			}
		case "agy", "antigravity", "hoplite":
			return providercommand.BeforeSubcommand(args, "acp", "--profile")
		}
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
	if cfg.ProviderConfig["enabled"] == false {
		return fmt.Errorf("provider %s is disabled", cfg.Provider)
	}
	switch spec.Protocol {
	case "pi-rpc", "codex-rpc", "claude-stream", "acp", "omp-rpc", "msp", "opencode-http":
	default:
		return fmt.Errorf("availability is unsupported for protocol %q", spec.Protocol)
	}
	if spec.Protocol == "opencode-http" && configStringField(cfg.ProviderConfig, "extends") != "acp" {
		command = strings.TrimSuffix(command, " acp")
		if strings.HasPrefix(command, "http://") || strings.HasPrefix(command, "https://") {
			return fmt.Errorf("availability of a remote OpenCode server requires a connection check")
		}
	}
	env := cfg.Env
	if env == nil {
		env = acpConformanceEnvironment(cfg.ProviderConfig)
	}
	resolved := execres.LookupEnv(command, env)
	if resolved == "" {
		return fmt.Errorf("provider command not found: %s", command)
	}
	args := append(providerVersionPrefix(spec, argv, cfg.ProviderConfig), "--version")
	cmd := proc.CommandContext(ctx, resolved, args...)
	cmd.Dir = cfg.Cwd
	cmd.Env = execres.AppendStandardDirs(env)
	// Do not retain version output, which may contain account or environment details.
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("provider version probe failed: %w", err)
	}
	return nil
}
