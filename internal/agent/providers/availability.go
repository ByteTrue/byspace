package providers

import (
	"context"
	"fmt"

	"github.com/ByteTrue/byspace/internal/execres"
	"github.com/ByteTrue/byspace/internal/proc"
)

// Only established native CLI contracts may remove session arguments. An
// explicit ACP override of a native ID is not evidence of that CLI contract.
func providerVersionPrefix(spec ProviderSpec, argv []string) []string {
	args := append([]string(nil), argv[min(1, len(argv)):]...)
	adapter, ok := DriverForProtocol(spec.Protocol)
	if !ok {
		return args
	}
	return adapter.VersionPrefix(DriverVersion{Spec: spec, Args: args})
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
	adapter, ok := DriverForProtocol(spec.Protocol)
	if !ok || !adapter.SupportsAvailability() {
		return fmt.Errorf("availability is unsupported for protocol %q", spec.Protocol)
	}
	command, err = adapter.PrepareAvailability(command)
	if err != nil {
		return err
	}
	env := cfg.Env
	if env == nil {
		env = acpConformanceEnvironment(cfg.ProviderConfig)
	}
	resolved := execres.LookupEnv(command, env)
	if resolved == "" {
		return fmt.Errorf("provider command not found: %s", command)
	}
	args := append(providerVersionPrefix(spec, argv), "--version")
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
