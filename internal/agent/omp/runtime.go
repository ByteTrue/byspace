package omp

import (
	"context"
	"fmt"
	"time"
)

// Start launches OMP with native CLI arguments, completes protocol negotiation, and returns the
// transport only after the ready handshake succeeds.
func Start(ctx context.Context, command string, args []string, cwd string, env []string, session string, noSession bool, model, thinking string, extra []string, readyTimeout time.Duration) (*ProcessTransport, error) {
	return StartWithTimeouts(ctx, command, args, cwd, env, session, noSession, model, thinking, extra, readyTimeout, ProtocolRequestTimeout)
}

func StartWithTimeouts(ctx context.Context, command string, args []string, cwd string, env []string, session string, noSession bool, model, thinking string, extra []string, readyTimeout, requestTimeout time.Duration) (*ProcessTransport, error) {
	if command == "" {
		return nil, fmt.Errorf("empty OMP command")
	}
	argv := BuildLaunchArgs(append([]string{command}, args...), session, noSession, model, thinking, extra)
	transport, err := StartTransportWithTimeout(argv[0], argv[1:], cwd, env, requestTimeout)
	if err != nil {
		return nil, err
	}
	if err := EstablishProtocolWithTimeouts(ctx, transport, readyTimeout, requestTimeout); err != nil {
		_ = transport.Close()
		return nil, err
	}
	return transport, nil
}
