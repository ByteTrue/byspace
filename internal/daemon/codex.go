package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ByteTrue/byspace/internal/local"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

type codexMessage struct {
	sessionTool             bool
	permissionInstance      string
	childPermissionInstance string
	hostIdentity            string
	ID                      json.RawMessage
	Method                  string
	Params, Result          result
	Error                   *struct{ Message string }
}
type codexProcess struct {
	openCode     *openCodeConnection
	claudeTools  []result
	home, handle string
	adapter      string
	tools        map[string]result
	buffered     []codexMessage
	protocol     string
	promptID     string
	caps         result
	catalog      result
	version      string
	cancel       context.CancelFunc
	send         chan result
	messages     chan codexMessage
	done         chan struct{}
	next         int

	piConfirmReady bool
}

func object(v any) result { x, _ := v.(result); return x }
func str(v any) string    { x, _ := v.(string); return x }

func startCodex(parent context.Context, spec codexSpec, cwd string, history bool) (*codexProcess, error) {
	ctx, cancel := context.WithCancel(parent)
	cmd, err := spec.command(ctx, cwd, "app-server")
	if err != nil {
		cancel()
		return nil, err
	}
	c, err := startStdio(ctx, cancel, cmd, "")
	if err != nil {
		return nil, err
	}
	hello, err := c.request("initialize", result{"capabilities": result{"experimentalApi": history}, "clientInfo": result{"name": "byspace", "version": "1.0.0"}}, nil)
	if err != nil {
		c.close()
		return nil, err
	}
	c.version = str(hello["userAgent"])
	c.home = spec.dir
	c.send <- result{"method": "initialized", "params": result{}}
	return c, nil
}
func (c *codexProcess) close() {
	c.cancel()
	<-c.done
	if oc := c.openCode; oc != nil {
		oc.unbindTools()
		oc.client.CloseIdleConnections()
		if oc.release != nil {
			oc.release()
		}
	}
}
func (c *codexProcess) request(method string, params result, event func(codexMessage)) (result, error) {
	name := "Codex"
	if c.protocol != "" {
		name = c.protocol
	}
	c.next++
	timer := time.NewTimer(25 * time.Second)
	defer timer.Stop()
	select {
	case c.send <- result{"id": c.next, "method": method, "params": params}:
	case <-c.done:
		return nil, errors.New(name + " exited")
	case <-timer.C:
		c.cancel()
		return nil, errors.New(name + " write timeout")
	}
	for {
		select {
		case <-timer.C:
			c.cancel()
			return nil, errors.New(name + " " + method + " timed out")
		case msg, ok := <-c.messages:
			if !ok {
				return nil, errors.New(name + " app-server closed during " + method)
			}
			if msg.Method != "" {
				if c.protocol == "" && msg.Method == "account/rateLimits/updated" && msg.ID == nil && method == "turn/start" && len(c.buffered) < 16 {
					c.buffered = append(c.buffered, msg)
					continue
				}
				if event != nil {
					event(msg)
				} else if msg.ID != nil {
					select {
					case c.send <- result{"id": msg.ID, "error": result{"code": -32601, "message": "Unsupported request"}}:
					default:
						c.cancel()
					}
				}
				continue
			}
			if string(msg.ID) != fmt.Sprint(c.next) {
				continue
			}
			if msg.Error != nil {
				return nil, errors.New(msg.Error.Message)
			}
			return msg.Result, nil
		}
	}
}
func (c *codexProcess) thread(agent, options result) (string, error) {
	reply, err := c.openThread(agent, options)
	if err != nil {
		return "", err
	}
	return str(object(reply["thread"])["id"]), nil
}

func (c *codexProcess) openThread(agent, options result) (result, error) {
	mode := "workspace-write"
	if agent["currentModeId"] == "read-only" {
		mode = "read-only"
	}
	params := result{"cwd": agent["cwd"], "approvalPolicy": "on-request", "sandbox": mode, "approvalsReviewer": "user"}
	for k, v := range options {
		params[k] = v
	}
	// Codex replaces developer_instructions when a thread override is sent.
	// Resolve the active profile for this cwd and retain only its instructions.
	if extra := strings.TrimSpace(str(params["developerInstructions"])); extra != "" {
		resolved, _ := c.request("config/read", result{"cwd": agent["cwd"]}, nil)
		if configured := strings.TrimSpace(str(object(resolved["config"])["developer_instructions"])); configured != "" {
			params["developerInstructions"] = configured + "\n\n" + extra
		}
	} else {
		delete(params, "developerInstructions")
	}
	if agent["model"] != nil {
		params["model"] = agent["model"]
	}
	method := "thread/start"
	if id := str(object(agent["persistence"])["sessionId"]); id != "" {
		method = "thread/resume"
		params["threadId"] = id
	}
	reply, err := c.request(method, params, nil)
	if err != nil {
		return nil, err
	}
	id := str(object(reply["thread"])["id"])
	if id == "" {
		return nil, errors.New("Missing Codex thread ID")
	}
	if method == "thread/resume" && id != params["threadId"] {
		return nil, errors.New("Codex resumed a different thread")
	}
	return reply, nil
}

func codexCommand(ctx context.Context, dir, cwd, action string) (*exec.Cmd, error) {
	return (codexSpec{dir: dir}).command(ctx, cwd, action)
}
func (spec codexSpec) command(ctx context.Context, cwd, action string) (*exec.Cmd, error) {
	dir := spec.dir
	path := spec.path
	if path == "" {
		path = "codex"
	}
	cmd := exec.CommandContext(ctx, path, append(spec.args, action)...)
	if errors.Is(cmd.Err, exec.ErrNotFound) {
		return nil, missingProviderCLI("Codex")
	}
	if cmd.Err != nil {
		return nil, errors.New("Codex CLI not found")
	}
	cmd.Dir = cwd

	if dir != "" {
		if err := local.Prepare(dir); err != nil {
			return nil, err
		}
		cmd.Env = append(baseToolEnv(), "CODEX_HOME="+dir)
	} else {
		cmd.Env = hostToolEnv("codex")
	}
	cmd.Env = append(cmd.Env, spec.env...)
	return cmd, nil
}

// Only the installed CLI handles interactive sign-in.
func (a *access) loginCodex(ctx context.Context, id string, out, stderr io.Writer) error {
	if err := local.Prepare(a.home); err != nil {
		return err
	}
	dir, err := a.codexDir(id)
	if err != nil {
		return err
	}
	cmd, err := codexCommand(ctx, dir, a.home, "login")
	if err != nil {
		return err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, out, stderr
	return cmd.Run()
}

func startStdio(ctx context.Context, cancel context.CancelFunc, cmd *exec.Cmd, protocol string) (*codexProcess, error) {
	c := &codexProcess{protocol: protocol, cancel: cancel, send: make(chan result, 8), messages: make(chan codexMessage, 32), done: make(chan struct{})}
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		in.Close()
		return nil, err
	}
	wait, err := startProviderProcess(ctx, cmd)
	if err != nil {
		cancel()
		in.Close()
		out.Close()
		return nil, err
	}
	go func() {
		defer in.Close()
		e := json.NewEncoder(in)
		for {
			select {
			case <-ctx.Done():
				return
			case msg := <-c.send:
				if protocol == "ACP" || protocol == "MSP" {
					msg["jsonrpc"] = "2.0"
				}
				if e.Encode(msg) != nil {
					cancel()
					return
				}
			}
		}
	}()
	go func() {
		defer close(c.done)
		defer close(c.messages)
		defer wait()
		defer cancel()
		scan := bufio.NewScanner(out)
		scan.Buffer(make([]byte, 65536), 16<<20)
		for scan.Scan() {
			var m codexMessage
			if _, _, native := nativeModes(protocol); native {
				if json.Unmarshal(scan.Bytes(), &m.Params) != nil || m.Params == nil {
					return
				}
				m.Method = str(m.Params["type"])
			} else if json.Unmarshal(scan.Bytes(), &m) != nil {
				return
			}
			select {
			case c.messages <- m:
			case <-ctx.Done():
				return
			}
		}
	}()
	return c, nil
}
