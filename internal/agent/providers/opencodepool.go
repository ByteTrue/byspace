package providers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/execres"
	"github.com/ByteTrue/byspace/internal/proc"
)

// OpenCode startup budget, ported from server-manager.ts.
const (
	// OpenCodeServerStartupTimeout bounds how long `opencode serve` may take to answer.
	OpenCodeServerStartupTimeout = 30 * time.Second
)

// openCodeHomeDirName is the subdirectory of the BySpace home that holds OpenCode's own state.
//
// Isolated on purpose: OpenCode writes sessions and credentials under its home, and sharing the user's
// real one would let a BySpace run rewrite configuration the user set up by hand.
const openCodeHomeDirName = "opencode-home"

// OpenCodeServer is one running `opencode serve` process.
type OpenCodeServer struct {
	pool     *OpenCodePool
	URL      string
	Port     int
	Version  int
	Password string
	process  *openCodeProcess
	exited   chan error
	done     chan struct{}
	identity string
	// generation increments on every restart; a client holding an old URL must not keep using it.
	generation int
	// retired marks a server that has been replaced and must not be handed out again.
	retired bool

	mu             sync.Mutex
	intentional    bool
	hasExited      bool
	exitErr        error
	exitListeners  map[int]func(error)
	nextListenerID int
	watchOnce      sync.Once
}

// OnExit registers a callback invoked once if the backing server process exits unexpectedly.
func (s *OpenCodeServer) OnExit(fn func(error)) func() {
	if s == nil || fn == nil {
		return func() {}
	}
	s.ensureExitWatcher()
	s.mu.Lock()
	if s.hasExited {
		intentional := s.intentional
		exitErr := s.exitErr
		s.mu.Unlock()
		if !intentional {
			fn(exitErr)
		}
		return func() {}
	}
	if s.exitListeners == nil {
		s.exitListeners = make(map[int]func(error))
	}
	id := s.nextListenerID
	s.nextListenerID++
	s.exitListeners[id] = fn
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		delete(s.exitListeners, id)
		s.mu.Unlock()
	}
}

func (s *OpenCodeServer) ensureExitWatcher() {
	if s == nil || s.exited == nil {
		return
	}
	s.watchOnce.Do(func() {
		ch := s.exited
		go func() {
			err := <-ch
			s.notifyExit(err)
		}()
	})
}

func (s *OpenCodeServer) markIntentionalStop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.intentional = true
	s.exitListeners = nil
	s.mu.Unlock()
}

func (s *OpenCodeServer) exitedAlready() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hasExited
}

func (s *OpenCodeServer) notifyExit(err error) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.hasExited {
		s.mu.Unlock()
		return
	}
	s.hasExited = true
	s.exitErr = err
	intentional := s.intentional
	var listeners []func(error)
	if !intentional {
		listeners = make([]func(error), 0, len(s.exitListeners))
		for _, fn := range s.exitListeners {
			listeners = append(listeners, fn)
		}
	}
	s.exitListeners = nil
	s.mu.Unlock()
	for _, fn := range listeners {
		fn(err)
	}
}

// openCodeProcess owns one launch and its tree retirement boundary. On Windows retirement is
// a job-handle close; on Unix the existing process-group shutdown is used.
type openCodeProcess struct {
	root *os.Process
	wait func() error
	stop func()
}

// OpenCodePool starts and reuses `opencode serve` processes.
//
// Ported from server-manager.ts. Go had no pool at all: StartOpenCodeSession either connected to an
// OPENCODE_SERVER_URL the user had exported or fell back to ACP, so an OpenCode agent on a machine with no
// manually started server simply did not work — while the UI showed it as running.
type OpenCodePool struct {
	mu sync.Mutex
	// current is the shared server, reused by every agent that has no special environment.
	current *OpenCodeServer
	// servers retains every generation until it is stopped. A replaced server can have spawned
	// descendants even after its root exits, so losing current must not lose shutdown ownership.
	servers map[*OpenCodeServer]struct{}
	// starting deduplicates concurrent starts: two agents created at once must not spawn two servers.
	starting chan struct{}
	// started is the result of the in-flight start, read after starting closes.
	started *OpenCodeServer
	// lastErr is the failure the in-flight start ended with.
	lastErr error
	// shuttingDown prevents a start from publishing a server after Shutdown has drained ownership.
	shuttingDown bool
	// generation counts restarts.
	generation int

	// command is the opencode binary; args are prepended to `serve`.
	command string
	args    []string
	// homeDir is where the server runs and keeps its state.
	homeDir string
	// env is extra environment for the server process.
	env map[string]string
	// allocPort picks a free port. Overridable for tests.
	allocPort func() (int, error)
	// startProcess launches the server. Overridable for tests.
	startProcess func(ctx context.Context, command string, args []string, dir string, env []string) (*openCodeProcess, error)
	// probe reports whether a server answers. Overridable for tests, which cannot start a real
	// opencode binary.
	probe func(server *OpenCodeServer) bool
	// probeVersion reads the installed binary's protocol version. Overridable for tests, which have
	// no opencode binary to ask.
	probeVersion func(ctx context.Context) (int, error)
	// startupTimeout bounds the wait for a server to answer. Overridable for tests.
	startupTimeout time.Duration
}

// NewOpenCodePool builds a pool.
func NewOpenCodePool(homeDir, command string, args []string) *OpenCodePool {
	pool := &OpenCodePool{
		command: command,
		args:    args,
		homeDir: filepath.Join(homeDir, openCodeHomeDirName),
	}
	if strings.TrimSpace(pool.command) == "" {
		pool.command = "opencode"
	}
	pool.allocPort = freePort
	pool.startProcess = startOpenCodeProcess
	pool.probe = probeOpenCodeServer
	pool.probeVersion = func(ctx context.Context) (int, error) {
		return probeOpenCodeBinaryVersion(ctx, pool.command, pool.args, pool.env)
	}
	pool.startupTimeout = OpenCodeServerStartupTimeout
	if resolved := execres.Find(context.Background(), pool.command); resolved != "" {
		pool.command = resolved
	}
	return pool
}

// SetEnv replaces the extra environment for the server process.
func (p *OpenCodePool) SetEnv(env map[string]string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.env = env
}

// ProbeVersion checks which catalog API the installed OpenCode binary supports.
func (p *OpenCodePool) ProbeVersion(ctx context.Context) (int, error) {
	return p.probeVersion(ctx)
}

// Acquire returns a live server, starting one if needed. Every agent shares one server: an OpenCode
// server hosts many sessions, and one process per agent would multiply ports and memory.
func (p *OpenCodePool) Acquire(ctx context.Context) (*OpenCodeServer, error) {
	var exitedServer *OpenCodeServer
	p.mu.Lock()
	if p.shuttingDown {
		p.mu.Unlock()
		return nil, errors.New("opencode pool is shutting down")
	}
	if p.current != nil && !p.current.retired && !p.current.exitedAlready() && p.serverAlive(p.current) {
		server := p.current
		p.mu.Unlock()
		return server, nil
	}
	if p.current != nil && p.current.exitedAlready() {
		exitedServer = p.current
		p.current = nil
	}
	if p.starting != nil {
		// Someone is already starting one; wait for it rather than spawning a second.
		wait := p.starting
		p.mu.Unlock()
		if exitedServer != nil {
			p.stopServer(exitedServer)
		}
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		p.mu.Lock()
		server, err := p.started, p.lastErr
		if p.shuttingDown {
			p.mu.Unlock()
			return nil, errors.New("opencode pool is shutting down")
		}
		p.mu.Unlock()
		if err != nil {
			return nil, err
		}
		if server == nil {
			return nil, errors.New("opencode server did not start")
		}
		return server, nil
	}

	p.starting = make(chan struct{})
	wait := p.starting
	p.mu.Unlock()
	if exitedServer != nil {
		p.stopServer(exitedServer)
	}

	server, err := p.startServer(ctx)

	p.mu.Lock()
	p.started, p.lastErr = server, err
	if err == nil && server != nil {
		if p.servers == nil {
			p.servers = make(map[*OpenCodeServer]struct{})
		}
		p.servers[server] = struct{}{}
		if !p.shuttingDown {
			p.generation++
			server.generation = p.generation
			server.pool = p
			p.current = server
		} else {
			p.lastErr = errors.New("opencode pool is shutting down")
		}
	}
	shuttingDown := p.shuttingDown
	p.starting = nil
	p.mu.Unlock()
	close(wait)

	if shuttingDown {
		return nil, errors.New("opencode pool is shutting down")
	}
	return server, err
}

// AcquireExisting adopts a server the user already runs.
//
// Used when OPENCODE_SERVER_URL is set: the user started their own and expects BySpace to use it rather
// than spawn a second one.
func (p *OpenCodePool) AcquireExisting(rawURL string) *OpenCodeServer {
	trimmed := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if trimmed == "" {
		return nil
	}
	server := &OpenCodeServer{URL: trimmed}
	if !p.serverAlive(server) {
		return nil
	}
	return server
}

// Shutdown stops the shared server.
func (p *OpenCodePool) Shutdown() {
	var servers []*OpenCodeServer
	for {
		p.mu.Lock()
		p.shuttingDown = true
		if p.starting != nil {
			wait := p.starting
			p.mu.Unlock()
			<-wait
			continue
		}
		servers = make([]*OpenCodeServer, 0, len(p.servers)+1)
		seen := make(map[*OpenCodeServer]struct{}, len(p.servers)+1)
		if p.current != nil {
			servers = append(servers, p.current)
			seen[p.current] = struct{}{}
		}
		for server := range p.servers {
			if _, exists := seen[server]; exists {
				continue
			}
			servers = append(servers, server)
		}
		p.current = nil
		p.servers = nil
		for _, server := range servers {
			server.retired = true
			server.markIntentionalStop()
		}
		p.mu.Unlock()
		break
	}
	for _, server := range servers {
		p.stopServer(server)
	}
}

// startServer launches `opencode serve --port <free>` and waits for it to answer.
func (p *OpenCodePool) startServer(ctx context.Context) (*OpenCodeServer, error) {
	port, err := p.allocPort()
	if err != nil {
		return nil, err
	}
	// The server keeps its own state under the BySpace home: a shared one would rewrite config the user
	// set up by hand.
	if mkErr := os.MkdirAll(p.homeDir, 0o700); mkErr != nil {
		return nil, mkErr
	}

	args := make([]string, 0, len(p.args)+3)
	args = append(args, p.args...)
	version, versionErr := p.probeVersion(ctx)
	if versionErr != nil {
		return nil, versionErr
	}

	args = append(args, "serve", "--port", fmt.Sprint(port))

	env := openCodeProcessEnvironment(p.env)
	password := ""
	if version == 2 {
		password = os.Getenv("OPENCODE_SERVER_PASSWORD")
		for key, value := range p.env {
			if key == "OPENCODE_SERVER_PASSWORD" && value != "" {
				password = value
			}
		}
		if password == "" {
			buf := make([]byte, 16)
			if _, err := rand.Read(buf); err != nil {
				return nil, fmt.Errorf("opencode server password: %w", err)
			}
			password = hex.EncodeToString(buf)
		}
		env = append(env, "OPENCODE_SERVER_PASSWORD="+password)
	}
	env = execres.AppendStandardDirs(env)

	startCtx, cancel := context.WithTimeout(ctx, p.startupTimeout)
	defer cancel()

	// Do not pass startCtx to startProcess: startCtx is cancelled by defer as soon as startServer
	// returns, which would immediately SIGKILL the newly started long-lived opencode serve process.
	process, err := p.startProcess(context.Background(), p.command, args, p.homeDir, env)
	if err != nil {
		return nil, fmt.Errorf("opencode serve: %w", err)
	}

	var identity string
	if process != nil && process.root != nil {
		identity = proc.CaptureProcessIdentity(process.root.Pid)
	}

	var exited chan error
	var done chan struct{}
	if process != nil && process.root != nil {
		exited = make(chan error, 1)
		done = make(chan struct{})
		go func() {
			err := process.wait()
			close(done)
			exited <- err
			close(exited)
		}()
	}
	server := &OpenCodeServer{
		URL:      fmt.Sprintf("http://127.0.0.1:%d", port),
		Port:     port,
		Version:  version,
		Password: password,
		process:  process,
		exited:   exited,
		done:     done,
		identity: identity,
	}

	// Wait for it to answer rather than assuming it is up: a server that failed to bind returns
	// immediately, and handing out its URL produces "connection refused" from a code path that looks
	// like the session is fine.
	if err := p.waitReady(startCtx, server); err != nil {
		p.stopServer(server)
		return nil, err
	}
	server.ensureExitWatcher()
	return server, nil
}

// waitReady polls the server until it answers or the budget expires.
func (p *OpenCodePool) waitReady(ctx context.Context, server *OpenCodeServer) error {
	deadline := time.Now().Add(p.startupTimeout)
	for {
		if p.serverAlive(server) {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("opencode serve did not answer on %s within %s", server.URL, p.startupTimeout)
		}
		select {
		case err, ok := <-server.exited:
			if p.serverAlive(server) {
				return nil
			}
			if ok && err != nil {
				return fmt.Errorf("opencode serve exited before becoming ready: %w", err)
			}
			return fmt.Errorf("opencode serve exited before answering on %s", server.URL)
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// serverAlive reports whether the server answers.
func (p *OpenCodePool) serverAlive(server *OpenCodeServer) bool {
	if server == nil || server.URL == "" {
		return false
	}
	return p.probe(server)
}

// probeOpenCodeServer checks a server's HTTP endpoint.
//
// Any HTTP answer means the process is up: a 4xx from a stricter route is still a live server, and
// treating it as dead would restart a working one on every acquire.
func probeOpenCodeServer(server *OpenCodeServer) bool {
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}}
	req, err := http.NewRequest(http.MethodGet, server.URL+"/session", nil)
	if err != nil {
		return false
	}
	if server.Password != "" {
		req.SetBasicAuth("opencode", server.Password)
	}
	response, err := client.Do(req)
	if err != nil {
		return false
	}
	_ = response.Body.Close()
	return true
}

// stopServer terminates the server and every process it spawned.
func (p *OpenCodePool) stopServer(server *OpenCodeServer) {
	if server == nil || server.process == nil || server.process.root == nil {
		return
	}
	server.markIntentionalStop()
	if server.process.stop != nil {
		// The job remains ours after root exit, independent of PID reuse or identity capture.
		server.process.stop()
		return
	}
	// A process that never started has pid 0; signalling the tree would be unsafe.
	if server.process.root.Pid <= 0 {
		return
	}
	proc.ShutdownProcessTree(server.process.root.Pid, server.done, server.identity)
}

// freePort asks the OS for an unused port.
func freePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer listener.Close()
	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		return 0, errors.New("could not determine a free port")
	}
	return address.Port, nil
}

// one pool per (home, command, args, environment).
//
// A server's environment is fixed when the process starts, so two agents whose per-agent env
// differs cannot share one; before this every agent silently got the daemon's environment whatever
// the user configured. Agents with the same environment still share a single server, which is the
// case that matters: most agents set nothing.
var (
	sharedPoolsMu sync.Mutex
	sharedPools   = map[string]*OpenCodePool{}
)

// sharedOpenCodePool returns the pool for one environment.
func sharedOpenCodePool(homeDir, command string, args []string, env map[string]string) *OpenCodePool {
	// Agent credentials authenticate CLI sessions, not the shared server process.
	if _, ok := env["BYSPACE_AGENT_CREDENTIAL"]; ok {
		filtered := make(map[string]string, len(env)-1)
		for key, value := range env {
			if key != "BYSPACE_AGENT_CREDENTIAL" {
				filtered[key] = value
			}
		}
		env = filtered
	}
	key := openCodePoolKey(homeDir, command, args, env)
	sharedPoolsMu.Lock()
	defer sharedPoolsMu.Unlock()
	if pool, ok := sharedPools[key]; ok {
		return pool
	}
	pool := NewOpenCodePool(homeDir, command, args)
	pool.SetEnv(env)
	sharedPools[key] = pool
	return pool
}

// openCodeProcessEnvironment also filters the daemon's inherited identity. A
// helper must not acquire its launching Agent's authority by ambient inheritance.
func openCodeProcessEnvironment(extra map[string]string) []string {
	values := openCodePoolEnv(os.Environ())
	for key, value := range extra {
		values[key] = value
	}
	env := make([]string, 0, len(values))
	for key, value := range values {
		env = append(env, key+"="+value)
	}
	filtered := openCodePoolEnv(env)
	env = env[:0]
	for key, value := range filtered {
		env = append(env, key+"="+value)
	}
	return env
}

// openCodePoolKey identifies a pool by everything that changes the server process.
func openCodePoolKey(homeDir, command string, args []string, env map[string]string) string {
	var builder strings.Builder
	builder.WriteString(homeDir)
	builder.WriteString("\x00")
	builder.WriteString(command)
	builder.WriteString("\x00")
	builder.WriteString(strings.Join(args, "\x00"))
	keys := make([]string, 0, len(env))
	for key := range env {
		if key == "BYSPACE_AGENT_CREDENTIAL" {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		builder.WriteString("\x00")
		builder.WriteString(key)
		builder.WriteString("=")
		builder.WriteString(env[key])
	}
	return builder.String()
}

// ShutdownOpenCodePool stops every pooled server.
func ShutdownOpenCodePool() {
	sharedPoolsMu.Lock()
	pools := make([]*OpenCodePool, 0, len(sharedPools))
	for _, pool := range sharedPools {
		pools = append(pools, pool)
	}
	sharedPools = map[string]*OpenCodePool{}
	sharedPoolsMu.Unlock()
	for _, pool := range pools {
		pool.Shutdown()
	}
}
