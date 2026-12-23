package omp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/jsonl"
)

// ProcessTransport adapts BySpace's managed JSONL subprocess to OMP's command/response frames.
type ProcessTransport struct {
	process        *jsonl.Process
	mu             sync.Mutex
	subs           map[int]func(map[string]any)
	next           int
	ready          chan map[string]any
	requestTimeout time.Duration
}

type noRequestTimeoutKey struct{}

// WithNoRequestTimeout opts a long-running blocking request (for example manual compaction)
// out of the runtime's default control-plane request deadline.
func WithNoRequestTimeout(ctx context.Context) context.Context {
	return context.WithValue(ctx, noRequestTimeoutKey{}, true)
}

func StartTransport(command string, args []string, cwd string, env []string) (*ProcessTransport, error) {
	return StartTransportWithTimeout(command, args, cwd, env, 0)
}

func StartTransportWithTimeout(command string, args []string, cwd string, env []string, requestTimeout time.Duration) (*ProcessTransport, error) {
	transport := &ProcessTransport{subs: make(map[int]func(map[string]any)), ready: make(chan map[string]any, 1), requestTimeout: requestTimeout}
	process, err := jsonl.Start(jsonl.LaunchConfig{Command: command, Args: args, Cwd: cwd, Env: env, OnEvent: transport.publish})
	if err != nil {
		return nil, err
	}
	transport.process = process
	return transport, nil
}

func (t *ProcessTransport) publish(message map[string]any) {
	if message["type"] == "ready" {
		select {
		case t.ready <- message:
		default:
		}
	}
	t.mu.Lock()
	callbacks := make([]func(map[string]any), 0, len(t.subs))
	for _, callback := range t.subs {
		callbacks = append(callbacks, callback)
	}
	t.mu.Unlock()
	for _, callback := range callbacks {
		callback(message)
	}
}

func (t *ProcessTransport) Ready() <-chan map[string]any { return t.ready }

func (t *ProcessTransport) OnEvent(callback func(map[string]any)) func() {
	t.mu.Lock()
	id := t.next
	t.next++
	t.subs[id] = callback
	t.mu.Unlock()
	return func() { t.mu.Lock(); delete(t.subs, id); t.mu.Unlock() }
}

func (t *ProcessTransport) Done() <-chan struct{} { return t.process.Done() }
func (t *ProcessTransport) Err() error            { return t.process.Err() }
func (t *ProcessTransport) Close() error          { return t.process.Close() }
func (t *ProcessTransport) Send(command map[string]any) error {
	return t.process.SendRaw(command)
}

func (t *ProcessTransport) Request(ctx context.Context, command map[string]any) (map[string]any, error) {
	if t.requestTimeout > 0 && ctx.Value(noRequestTimeoutKey{}) == nil {
		started := time.Now()
		rctx, cancel := context.WithTimeout(ctx, t.requestTimeout)
		defer cancel()
		raw, err := t.process.Request(rctx, command)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) && rctx.Err() == context.DeadlineExceeded && ctx.Err() == nil {
				phase, _ := command["type"].(string)
				return nil, fmt.Errorf("OMP RPC request timed out phase=%s elapsedMs=%d timeoutMs=%d", phase, time.Since(started).Milliseconds(), t.requestTimeout.Milliseconds())
			}
			return nil, err
		}
		return decodeOMPResponse(raw)
	}
	raw, err := t.process.Request(ctx, command)
	if err != nil {
		return nil, err
	}
	return decodeOMPResponse(raw)
}

func decodeOMPResponse(raw json.RawMessage) (map[string]any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return map[string]any{}, nil
	}
	var response map[string]any
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, fmt.Errorf("decode OMP response: %w", err)
	}
	if response == nil {
		return nil, errors.New("OMP response was not an object")
	}
	return response, nil
}

var _ Transport = (*ProcessTransport)(nil)

// EventFanout allows a session to keep its own event subscriber list without holding a lock while
// calling user callbacks.
type EventFanout struct {
	mu   sync.Mutex
	next int
	subs map[int]func(map[string]any)
}

func (f *EventFanout) Subscribe(callback func(map[string]any)) func() {
	f.mu.Lock()
	if f.subs == nil {
		f.subs = make(map[int]func(map[string]any))
	}
	id := f.next
	f.next++
	f.subs[id] = callback
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		delete(f.subs, id)
		f.mu.Unlock()
	}
}

func (f *EventFanout) Publish(message map[string]any) {
	f.mu.Lock()
	callbacks := make([]func(map[string]any), 0, len(f.subs))
	for _, callback := range f.subs {
		callbacks = append(callbacks, callback)
	}
	f.mu.Unlock()
	for _, callback := range callbacks {
		callback(message)
	}
}
