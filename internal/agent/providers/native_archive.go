package providers

import (
	"context"
	"fmt"
	"strings"
)

// ArchiveNativeSession archives a provider-owned thread without requiring a loaded session.
func ArchiveNativeSession(ctx context.Context, cfg LaunchConfig) (bool, error) {
	return setNativeArchiveState(ctx, cfg, true)
}

// UnarchiveNativeSession restores a provider-owned archived thread before the daemon
// makes its local record runnable. Codex cannot resume an archived thread, so this
// operation uses a short-lived app-server instead of StartCodexSession.
func UnarchiveNativeSession(ctx context.Context, cfg LaunchConfig) (bool, error) {
	return setNativeArchiveState(ctx, cfg, false)
}

func setNativeArchiveState(ctx context.Context, cfg LaunchConfig, archived bool) (bool, error) {
	if strings.TrimSpace(cfg.SessionHandle) == "" {
		return false, nil
	}
	spec, command, argv, err := resolveProviderLaunch(cfg)
	if err != nil {
		return false, err
	}
	adapter, ok := DriverForProtocol(spec.Protocol)
	if !ok {
		return false, nil
	}
	return adapter.ArchiveNative(ctx, DriverArchive{
		Launch: cfg, Spec: spec, Command: command,
		Args: argv[min(1, len(argv)):], Archived: archived,
	})
}

func archiveOpenCodeNativeSession(ctx context.Context, session ManagedSession, archived bool) error {
	native, ok := session.(interface {
		ArchiveNative(context.Context, bool) error
	})
	if !ok {
		return fmt.Errorf("OpenCode native archive requires the HTTP transport; got %T", session)
	}
	return native.ArchiveNative(ctx, archived)
}
