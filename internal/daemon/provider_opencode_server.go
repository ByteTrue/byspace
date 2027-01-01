package daemon

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// A server belongs to one daemon and one managed instance. Only the last
// user of a process we started may stop it. External servers never enter here.
type openCodeServers struct {
	mu      sync.Mutex
	running map[string]*openCodeServer
}
type openCodeServer struct {
	endpoint, password string
	cancel             context.CancelFunc
	done               chan struct{}
	users              int
}

func (pool *openCodeServers) acquire(ctx, parent context.Context, path, home, cwd string, prefix []string, env result, tools []result) (*codexProcess, error) {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	if pool.running == nil {
		pool.running = map[string]*openCodeServer{}
	}
	// Reconfigured instances may still have a previous server finishing a turn.
	b, err := json.Marshal([]any{path, home, prefix, env, len(tools) > 0})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(b)
	key := string(sum[:])
	server := pool.running[key]
	if server != nil {
		select {
		case <-server.done:
			server = nil
		default:
		}
	}
	if server == nil {
		var e error
		server, e = startOpenCode(ctx, parent, path, home, prefix, env, len(tools) > 0)
		if e != nil {
			return nil, e
		}
		pool.running[key] = server
	}
	server.users++
	client := openCodeClient(ctx, server.endpoint, cwd, server.password, func() {
		pool.mu.Lock()
		server.users--
		if server.users > 0 {
			pool.mu.Unlock()
			return
		}
		if pool.running[key] == server {
			delete(pool.running, key)
		}
		pool.mu.Unlock()
		server.cancel()
		<-server.done
	})
	client.openCode.sessionTools = tools
	return client, nil
}

func startOpenCode(ctx, parent context.Context, path, home string, prefix []string, env result, bridge bool) (*openCodeServer, error) {
	content, err := openCodeConfig(env)
	if err != nil {
		return nil, err
	}
	if e := prepareToolHome(home); e != nil {
		return nil, e
	}
	var cleanup func()
	if bridge {
		content, cleanup, err = installOpenCodeTools(home, content)
		if err != nil {
			return nil, err
		}
		defer func() {
			if cleanup != nil {
				cleanup()
			}
		}()
	}
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		return nil, e
	}
	addr := listener.Addr().String()
	_, port, _ := net.SplitHostPort(addr)
	listener.Close()
	run, cancel := context.WithCancel(parent)
	s := &openCodeServer{endpoint: "http://" + addr, password: newAgentID(), cancel: cancel, done: make(chan struct{})}
	args := append(append([]string{}, prefix...), "serve", "--hostname", "127.0.0.1", "--port", port)
	cmd := exec.CommandContext(run, path, args...)
	cmd.Dir = home
	cmd.Env = hostToolEnv("opencode")
	for k, v := range env {
		if !strings.EqualFold(k, openCodeInline) {
			cmd.Env = append(cmd.Env, k+"="+str(v))
		}
	}
	cmd.Env = append(cmd.Env, "OPENCODE_SERVER_PASSWORD="+s.password, "OPENCODE_PASSWORD="+s.password, "OPENCODE_DISABLE_AUTOUPDATE=true", "OPENCODE_DISABLE_DEFAULT_PLUGINS=true", "OPENCODE_DISABLE_PROJECT_CONFIG=true", openCodeInline+"="+content)
	stdout, e := cmd.StdoutPipe()
	if e != nil {
		cancel()
		return nil, e
	}
	wait, e := startProviderProcess(run, cmd)
	if e != nil {
		cancel()
		stdout.Close()
		return nil, e
	}
	remove := cleanup
	cleanup = nil
	ready := make(chan struct{})
	go func() {
		defer close(s.done)
		if remove != nil {
			defer remove()
		}
		defer wait()
		defer cancel()
		scan := bufio.NewScanner(stdout)
		for scan.Scan() {
			if strings.Contains(scan.Text(), "listening on "+s.endpoint) {
				close(ready)
				io.Copy(io.Discard, stdout)
				return
			}
		}
	}()
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	select {
	case <-ready:
		return s, nil
	case <-ctx.Done():
	case <-timer.C:
	case <-s.done:
	}
	cancel()
	<-s.done
	return nil, errors.New("OpenCode server did not start")
}
