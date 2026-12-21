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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ByteTrue/byspace/internal/execres"
	"github.com/ByteTrue/byspace/internal/home"
)

type frame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int64          `json:"id,omitempty"`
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

type Connection struct {
	cmd          *exec.Cmd
	stdin        io.WriteCloser
	mu           sync.Mutex
	writeMu      sync.Mutex
	pending      map[int64]pending
	listeners    map[int]func(string, any)
	nextListener int
	next         atomic.Int64
	done         chan struct{}
	err          error
	closeOnce    sync.Once
}

func Start(command string, args []string, cwd string, env []string) (*Connection, error) {
	if strings.TrimSpace(command) == "" {
		return nil, errors.New("empty MSP command")
	}
	cmd := exec.Command(command, args...)
	cmd.Env = execres.AppendStandardDirs(home.ProviderProcessEnv(env))
	if cwd != "" {
		cmd.Dir = cwd
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = os.Stderr
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	c := &Connection{cmd: cmd, stdin: stdin, pending: map[int64]pending{}, listeners: map[int]func(string, any){}, done: make(chan struct{})}
	go c.read(stdout)
	return c, nil
}
func (c *Connection) read(stdout io.Reader) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		var f frame
		if json.Unmarshal(scanner.Bytes(), &f) != nil {
			continue
		}
		if f.Method != "" && f.ID == nil {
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
		if f.ID != nil {
			c.mu.Lock()
			p, ok := c.pending[*f.ID]
			if ok {
				delete(c.pending, *f.ID)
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
	c.mu.Unlock()
	close(c.done)
}
func (c *Connection) Request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.next.Add(1)
	ch := make(chan frame, 1)
	c.mu.Lock()
	c.pending[id] = pending{result: ch}
	c.mu.Unlock()
	c.writeMu.Lock()
	err := json.NewEncoder(c.stdin).Encode(frame{JSONRPC: "2.0", ID: &id, Method: method, Params: params})
	c.writeMu.Unlock()
	if err != nil {
		return nil, err
	}
	var f frame
	select {
	case f = <-ch:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.done:
		return nil, errors.New("MSP process exited")
	}
	if f.Error != nil {
		return nil, fmt.Errorf("MSP %s: %s", method, f.Error.Message)
	}
	return f.Result, nil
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
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return json.NewEncoder(c.stdin).Encode(frame{JSONRPC: "2.0", Method: method, Params: params})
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
	return c.Notify("initialized", map[string]any{})
}
func (c *Connection) Close() error {
	c.closeOnce.Do(func() { _ = c.stdin.Close() })
	select {
	case <-c.done:
		return c.err
	case <-time.After(2 * time.Second):
		_ = c.cmd.Process.Kill()
		return errors.New("MSP process did not close")
	}
}
