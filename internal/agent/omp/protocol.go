package omp

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/jsonl"
)

const ReadyTimeout = 20 * time.Second
const ProtocolRequestTimeout = 30 * time.Second
const DefaultRPCRequestTimeout = 60 * time.Second

// Transport is the subset of the shared JSONL process used during OMP protocol negotiation.
type Transport interface {
	OnEvent(func(map[string]any)) func()
	Request(context.Context, map[string]any) (map[string]any, error)
	Done() <-chan struct{}
	Err() error
}

type readyTransport interface{ Ready() <-chan map[string]any }

// EstablishProtocol waits for OMP's native ready event and negotiates framed RPC v2 when offered.
func EstablishProtocol(ctx context.Context, transport Transport, readyTimeout time.Duration) error {
	return EstablishProtocolWithTimeouts(ctx, transport, readyTimeout, ProtocolRequestTimeout)
}

// EstablishProtocolWithTimeouts applies the configured request deadline to negotiation as well
// as the ready wait. A configured OMP rpcTimeoutMs drives both; omission uses 20s ready / 60s RPC.
func EstablishProtocolWithTimeouts(ctx context.Context, transport Transport, readyTimeout, requestTimeout time.Duration) error {
	if readyTimeout <= 0 {
		readyTimeout = ReadyTimeout
	}
	if requestTimeout <= 0 {
		requestTimeout = DefaultRPCRequestTimeout
	}
	var ready <-chan map[string]any
	if source, ok := transport.(readyTransport); ok {
		ready = source.Ready()
	} else {
		readyEvents := make(chan map[string]any, 1)
		ready = readyEvents
		unsubscribe := transport.OnEvent(func(message map[string]any) {
			if message["type"] == "ready" {
				select {
				case readyEvents <- message:
				default:
				}
			}
		})
		defer unsubscribe()
	}

	timer := time.NewTimer(readyTimeout)
	defer timer.Stop()
	var message map[string]any
	select {
	case message = <-ready:
	case <-transport.Done():
		if err := transport.Err(); err != nil {
			return fmt.Errorf("OMP exited before ready: %w", err)
		}
		return errors.New("OMP exited before ready")
	case <-timer.C:
		return errors.New("timed out waiting for OMP to become ready")
	case <-ctx.Done():
		return ctx.Err()
	}
	if !supportsProtocolV2(message) {
		return nil
	}
	requestCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	response, err := transport.Request(requestCtx, map[string]any{"type": "negotiate_protocol", "protocolVersion": 2})
	if err != nil {
		return fmt.Errorf("OMP protocol v2 negotiation: %w", err)
	}
	version, _ := response["protocolVersion"].(float64)
	if version != 2 {
		return fmt.Errorf("OMP did not accept RPC protocol v2")
	}
	return nil
}

func supportsProtocolV2(ready map[string]any) bool {
	if ready["type"] != "ready" || intValue(ready["maxFrameBytes"]) != jsonl.V2FrameBytes || intValue(ready["maxReassembledFrameBytes"]) != jsonl.V2ReassembledBytes {
		return false
	}
	versions, ok := ready["supportedProtocolVersions"].([]any)
	if !ok {
		return false
	}
	for _, version := range versions {
		if intValue(version) == 2 {
			return true
		}
	}
	return false
}

func intValue(value any) int {
	switch value := value.(type) {
	case int:
		return value
	case float64:
		return int(value)
	default:
		return 0
	}
}

// BuildLaunchArgs composes OMP's native CLI arguments without injecting ACP flags.
func BuildLaunchArgs(argv []string, session string, noSession bool, model, thinking string, extra []string) []string {
	out := append([]string(nil), argv...)
	if !hasModeFlag(out) {
		out = append(out, "--mode", "rpc-ui")
	}
	out = append(out, extra...)
	if model != "" {
		out = append(out, "--model", model)
	}
	if thinking != "" {
		out = append(out, "--thinking", thinking)
	}
	if noSession {
		out = append(out, "--no-session")
	} else if session != "" {
		out = append(out, "--session", session)
	}
	return out
}

func hasModeFlag(argv []string) bool {
	for _, arg := range argv {
		if arg == "--mode" || len(arg) > len("--mode=") && arg[:len("--mode=")] == "--mode=" {
			return true
		}
	}
	return false
}
