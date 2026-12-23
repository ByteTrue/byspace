package msp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ByteTrue/byspace/internal/execres"
	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/proc"
)

type frame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  any             `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}
type rpcError struct {
	Code    int            `json:"code"`
	Message string         `json:"message"`
	Data    map[string]any `json:"data,omitempty"`
}
type pending struct{ result chan frame }

type inputWriter interface {
	io.WriteCloser
	SetWriteDeadline(time.Time) error
}

func idKey(raw json.RawMessage) string {
	value := strings.TrimSpace(string(raw))
	if len(value) > 1 && value[0] == '"' {
		var text string
		if json.Unmarshal(raw, &text) == nil {
			if number, err := strconv.ParseInt(text, 10, 64); err == nil {
				return strconv.FormatInt(number, 10)
			}
		}
	}
	return value
}

type ResponseError struct {
	Method  string
	Code    int
	Message string
	Data    map[string]any
}

func (e *ResponseError) Error() string {
	return fmt.Sprintf("MSP %s (%d): %s", e.Method, e.Code, e.Message)
}

type Connection struct {
	cmd              *exec.Cmd
	stdin            inputWriter
	mu               sync.Mutex
	writeGate        chan struct{}
	writeStopped     chan struct{}
	writeStopOnce    sync.Once
	writeErr         error
	closeErr         error
	pending          map[string]pending
	listeners        map[int]func(string, any)
	requestListeners map[int]func(string, any) (any, error)
	nextListener     int
	next             atomic.Int64
	done             chan struct{}
	err              error
	closeOnce        sync.Once
	exitListeners    []func(error)
}

type LaunchOptions struct {
	Command string
	Args    []string
	Cwd     string
	Env     []string
}

func Start(options LaunchOptions) (*Connection, error) {
	if strings.TrimSpace(options.Command) == "" {
		return nil, errors.New("empty MSP command")
	}
	cmd := proc.Command(options.Command, options.Args...)
	cmd.Env = execres.AppendStandardDirs(home.ProviderProcessEnv(options.Env))
	if options.Cwd != "" {
		cmd.Dir = options.Cwd
	}
	input, stdin, err := inputPipe()
	if err != nil {
		return nil, err
	}
	defer input.Close()
	if err := stdin.SetWriteDeadline(time.Time{}); err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("MSP input pipe must support deadlines: %w", err)
	}
	cmd.Stdin = input
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	cmd.Stderr = os.Stderr
	if err = cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, err
	}
	c := &Connection{cmd: cmd, stdin: stdin, writeGate: make(chan struct{}, 1), writeStopped: make(chan struct{}), pending: map[string]pending{}, listeners: map[int]func(string, any){}, requestListeners: map[int]func(string, any) (any, error){}, done: make(chan struct{})}
	go c.read(stdout)
	return c, nil
}
func (c *Connection) read(stdout io.Reader) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		var f frame
		if json.Unmarshal(scanner.Bytes(), &f) != nil || f.JSONRPC != "2.0" {
			continue
		}
		if f.Method != "" && len(f.ID) > 0 {
			c.mu.Lock()
			listeners := make([]func(string, any) (any, error), 0, len(c.requestListeners))
			for _, fn := range c.requestListeners {
				listeners = append(listeners, fn)
			}
			c.mu.Unlock()
			if len(listeners) == 0 {
				_ = c.write(context.Background(), map[string]any{"jsonrpc": "2.0", "id": f.ID, "error": map[string]any{"code": -32601, "message": "method not found"}})
				continue
			}
			result, err := listeners[0](f.Method, f.Params)
			response := map[string]any{"jsonrpc": "2.0", "id": f.ID}
			if err != nil {
				response["error"] = map[string]any{"code": -32603, "message": err.Error()}
			} else {
				response["result"] = result
			}
			_ = c.write(context.Background(), response)
			continue
		}
		if f.Method != "" {
			c.mu.Lock()
			listeners := make([]func(string, any), 0, len(c.listeners))
			for _, fn := range c.listeners {
				listeners = append(listeners, fn)
			}
			c.mu.Unlock()
			for _, fn := range listeners {
				fn(f.Method, f.Params)
			}
			continue
		}
		if len(f.ID) > 0 {
			c.mu.Lock()
			p, ok := c.pending[idKey(f.ID)]
			if ok {
				delete(c.pending, idKey(f.ID))
			}
			c.mu.Unlock()
			if ok {
				p.result <- f
			}
		}
	}
	err := c.cmd.Wait()
	c.mu.Lock()
	c.err = err
	for id, p := range c.pending {
		delete(c.pending, id)
		p.result <- frame{Error: &rpcError{Code: -1, Message: "MSP process exited"}}
	}
	listeners := append([]func(error){}, c.exitListeners...)
	c.mu.Unlock()
	c.stopWriting(errors.New("MSP process exited"))
	close(c.done)
	for _, fn := range listeners {
		fn(err)
	}
}
func (c *Connection) Request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	id := c.next.Add(1)
	wireID, _ := json.Marshal(id)
	key := idKey(wireID)
	ch := make(chan frame, 1)
	c.mu.Lock()
	select {
	case <-c.done:
		c.mu.Unlock()
		return nil, errors.New("MSP process exited")
	default:
	}
	c.pending[key] = pending{result: ch}
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.pending, key); c.mu.Unlock() }()
	if err := c.write(ctx, frame{JSONRPC: "2.0", ID: wireID, Method: method, Params: params}); err != nil {
		return nil, err
	}
	var f frame
	select {
	case f = <-ch:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.writeStopped:
		return nil, c.inputError()
	case <-c.done:
		return nil, errors.New("MSP process exited")
	}
	if f.Error != nil {
		return nil, &ResponseError{Method: method, Code: f.Error.Code, Message: f.Error.Message, Data: f.Error.Data}
	}
	if len(f.Result) == 0 {
		return nil, fmt.Errorf("MSP %s returned a response without result or error", method)
	}
	return f.Result, nil
}

func (c *Connection) inputError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.writeErr
}

func (c *Connection) stopWriting(err error) {
	c.writeStopOnce.Do(func() {
		c.mu.Lock()
		c.writeErr = err
		c.mu.Unlock()
		close(c.writeStopped)
		_ = c.stdin.Close()
	})
}

// One ordered writer owns the pipe and its deadline. Cancellation never leaves a
// detached Write behind, and a partial frame poisons the stream instead of
// allowing a later request or server response to overtake its unfinished bytes.
func (c *Connection) write(ctx context.Context, value any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	select {
	case c.writeGate <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	case <-c.writeStopped:
		return c.inputError()
	case <-c.done:
		return errors.New("MSP process exited")
	}
	defer func() { <-c.writeGate }()
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-c.writeStopped:
		return c.inputError()
	default:
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := ctx.Err(); err != nil {
		return err
	}
	deadline, _ := ctx.Deadline()
	if err := c.stdin.SetWriteDeadline(deadline); err != nil {
		c.stopWriting(fmt.Errorf("set MSP input deadline: %w", err))
		return err
	}
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = c.stdin.SetWriteDeadline(time.Now())
		close(interrupted)
	})
	n, err := c.stdin.Write(data)
	// Join a cancellation callback before another writer may change the deadline.
	if !stop() {
		<-interrupted
	}
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	if err != nil {
		if errors.Is(err, os.ErrDeadlineExceeded) {
			err = context.DeadlineExceeded
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		c.stopWriting(fmt.Errorf("MSP input write failed: %w", err))
	}
	return err
}

func (c *Connection) OnExit(fn func(error)) {
	c.mu.Lock()
	select {
	case <-c.done:
		err := c.err
		c.mu.Unlock()
		fn(err)
	default:
		c.exitListeners = append(c.exitListeners, fn)
		c.mu.Unlock()
	}
}

func (c *Connection) OnRequest(fn func(string, any) (any, error)) func() {
	c.mu.Lock()
	id := c.nextListener
	c.nextListener++
	c.requestListeners[id] = fn
	c.mu.Unlock()
	return func() { c.mu.Lock(); delete(c.requestListeners, id); c.mu.Unlock() }
}

func (c *Connection) OnNotification(fn func(string, any)) func() {
	c.mu.Lock()
	id := c.nextListener
	c.nextListener++
	c.listeners[id] = fn
	c.mu.Unlock()
	return func() { c.mu.Lock(); delete(c.listeners, id); c.mu.Unlock() }
}
func (c *Connection) Notify(method string, params any) error {
	return c.write(context.Background(), frame{JSONRPC: "2.0", Method: method, Params: params})
}
func (c *Connection) Initialize(ctx context.Context) error {
	result, err := c.Request(ctx, "initialize", map[string]any{"clientInfo": map[string]any{"name": "byspace", "version": "1"}, "capabilities": map[string]any{"experimentalApi": true, "requestedCapabilities": []string{"sessionMcp", "sessionListStream"}}})
	if err != nil {
		return err
	}
	var init struct {
		Schema struct {
			Fingerprint string `json:"fingerprint"`
		} `json:"schema"`
	}
	if err = json.Unmarshal(result, &init); err != nil {
		return err
	}
	return c.write(ctx, frame{JSONRPC: "2.0", Method: "initialized", Params: map[string]any{}})
}
func (c *Connection) Close() error {
	c.closeOnce.Do(func() {
		c.stopWriting(errors.New("MSP connection closed"))
		select {
		case <-c.done:
			c.closeErr = c.err
			return
		case <-time.After(2 * time.Second):
		}
		if err := c.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			c.closeErr = err
			return
		}
		select {
		case <-c.done:
		case <-time.After(2 * time.Second):
			c.closeErr = errors.New("MSP process did not exit after termination")
		}
	})
	return c.closeErr
}
