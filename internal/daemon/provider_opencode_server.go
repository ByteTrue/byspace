package daemon

import (
	"bufio"
	"context"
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

func (pool *openCodeServers) acquire(ctx, parent context.Context, path, home, cwd, instance string) (*codexProcess, error) {
	pool.mu.Lock()
	defer pool.mu.Unlock()
	if pool.running == nil {
		pool.running = map[string]*openCodeServer{}
	}
	key := home + "\x00" + path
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
		server, e = startOpenCode(ctx, parent, path, home, instance)
		if e != nil {
			return nil, e
		}
		pool.running[key] = server
	}
	server.users++
	return openCodeClient(ctx, server.endpoint, cwd, server.password, func() {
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
	}), nil
}

func startOpenCode(ctx, parent context.Context, path, home, instance string) (*openCodeServer, error) {
	if e := prepareToolHome(home); e != nil {
		return nil, e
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
	cmd := exec.CommandContext(run, path, "serve", "--hostname", "127.0.0.1", "--port", port)
	cmd.Dir = home
	cmd.Env = append(providerEnv("opencode", instance, home), "OPENCODE_SERVER_PASSWORD="+s.password, "OPENCODE_DISABLE_AUTOUPDATE=true", "OPENCODE_DISABLE_DEFAULT_PLUGINS=true", "OPENCODE_DISABLE_PROJECT_CONFIG=true", `OPENCODE_CONFIG_CONTENT={"permission":"ask","plugin":[]}`)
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
	ready := make(chan struct{})
	go func() {
		defer close(s.done)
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
