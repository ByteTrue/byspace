package providers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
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
	password string
	process  *openCodeProcess
	exited   chan error
	done     chan struct{}
	identity string
	leases   int // guarded by the owning pool's mutex
	stopErr  error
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
	stopOnce       sync.Once
}

func (s *OpenCodeServer) Format(w fmt.State, _ rune) {
	// Even diagnostic formatting must not disclose the per-process credential.
	fmt.Fprintf(w, "OpenCodeServer{URL:%q, Version:%d}", s.URL, s.Version)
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
			s.retireProcess()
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
	root   *os.Process
	wait   func() error
	stop   func()
	stdout io.ReadCloser
}

type openCodeStart struct {
	done   chan struct{}
	cancel context.CancelFunc
	server *OpenCodeServer
	err    error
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
	// Each waiter retains its own startup result, even when a failed start is immediately retried.
	starting *openCodeStart
	// shuttingDown prevents a start from publishing a server after Shutdown has drained ownership.
	shuttingDown bool
	// generation counts restarts.
	generation int

	// command is the opencode binary; args are prepended to `serve`.
	command string
	args    []string
	// homeDir is where the server runs and keeps its state.
	homeDir string
	// env is the resolved server environment; nil inherits the daemon environment.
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
	return pool
}

// SetEnv replaces the resolved server environment. Nil inherits the daemon environment.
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
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	if p.shuttingDown {
		p.mu.Unlock()
		return nil, errors.New("opencode pool is shutting down")
	}
	if p.current != nil && !p.current.retired && !p.current.exitedAlready() && p.serverAlive(p.current) {
		server := p.current
		server.leases++
		p.mu.Unlock()
		return server, nil
	}
	if p.current != nil {
		// A failed HTTP probe is not proof of process exit. Leave other
		// sessions' leases intact and let the new caller retry.
		if p.current.leases > 0 && !p.current.exitedAlready() {
			p.mu.Unlock()
			return nil, errors.New("leased OpenCode server did not respond")
		}
		stale := p.current
		p.current = nil
		stale.retired = true
		p.mu.Unlock()
		if err := p.stopServer(stale); err != nil {
			return nil, err
		}
		return p.Acquire(ctx)
	}
	if p.starting != nil {
		// Someone is already starting one; wait for it rather than spawning a second.
		wait := p.starting
		p.mu.Unlock()
		select {
		case <-wait.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		p.mu.Lock()
		server, err := wait.server, wait.err
		if p.shuttingDown {
			p.mu.Unlock()
			return nil, errors.New("opencode pool is shutting down")
		}
		p.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err != nil {
			return nil, err
		}
		if server == nil {
			return nil, errors.New("opencode server did not start")
		}
		return p.Acquire(ctx)
	}

	startCtx, cancel := context.WithCancel(ctx)
	wait := &openCodeStart{done: make(chan struct{}), cancel: cancel}
	p.starting = wait
	p.mu.Unlock()

	server, err := p.startServer(startCtx)
	if err == nil && ctx.Err() != nil {
		_ = p.stopServer(server)
		server, err = nil, ctx.Err()
	}
	cancel()

	p.mu.Lock()
	wait.server, wait.err = server, err
	if err == nil && server != nil {
		if p.servers == nil {
			p.servers = make(map[*OpenCodeServer]struct{})
		}
		p.servers[server] = struct{}{}
		if !p.shuttingDown {
			p.generation++
			server.generation = p.generation
			server.pool = p
			server.leases++
			p.current = server
		} else {
			wait.err = errors.New("opencode pool is shutting down")
		}
	}
	shuttingDown := p.shuttingDown
	p.starting = nil
	p.mu.Unlock()
	close(wait.done)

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

// Release drops one acquisition. Only the last user of an owned server closes its tree.
func (p *OpenCodePool) Release(server *OpenCodeServer) error {
	if server == nil {
		return nil
	}
	p.mu.Lock()
	if server.leases == 0 {
		p.mu.Unlock()
		return nil
	}
	server.leases--
	if server.leases != 0 {
		p.mu.Unlock()
		return nil
	}
	server.retired = true
	if p.current == server {
		p.current = nil
	}
	if p.servers != nil {
		delete(p.servers, server)
	}
	p.mu.Unlock()
	return p.stopServer(server)
}

// Shutdown stops the shared server.
func (p *OpenCodePool) Shutdown() {
	var servers []*OpenCodeServer
	for {
		p.mu.Lock()
		p.shuttingDown = true
		if p.starting != nil {
			wait := p.starting
			wait.cancel()
			p.mu.Unlock()
			<-wait.done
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
		_ = p.stopServer(server)
	}
}

// startServer keeps the legacy v1 wrapper argv; v2 publishes its kernel-selected loopback port.
func (p *OpenCodePool) startServer(ctx context.Context) (*OpenCodeServer, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	version, err := p.probeVersion(ctx)
	if err != nil {
		return nil, err
	}
	port := 0
	args := append([]string{}, p.args...)
	if version == 2 {
		args = append(args, "serve", "--hostname", "127.0.0.1", "--port", "0")
	} else {
		port, err = p.allocPort()
		if err != nil {
			return nil, err
		}
		args = append(args, "serve", "--port", fmt.Sprint(port))
	}
	if err := os.MkdirAll(p.homeDir, 0o700); err != nil {
		return nil, err
	}

	env := openCodeProcessEnvironment(p.env)
	password := ""
	if version == 2 {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			return nil, errors.New("opencode server authorization could not be created")
		}
		password = hex.EncodeToString(buf)
		// Never reuse host authorization. v2 uses OPENCODE_PASSWORD, not the v1 setting.
		filtered := env[:0]
		for _, entry := range env {
			key, _, _ := strings.Cut(entry, "=")
			if !strings.EqualFold(key, "OPENCODE_PASSWORD") && !strings.EqualFold(key, "OPENCODE_SERVER_PASSWORD") {
				filtered = append(filtered, entry)
			}
		}
		env = append(filtered, "OPENCODE_PASSWORD="+password)
	}
	env = execres.AppendStandardDirs(env)

	startCtx, cancel := context.WithTimeout(ctx, p.startupTimeout)
	defer cancel()

	// Do not pass startCtx to startProcess: startCtx is cancelled by defer as soon as startServer
	// returns, which would immediately SIGKILL the newly started long-lived opencode serve process.
	if err := startCtx.Err(); err != nil {
		return nil, err
	}
	command := execres.LookupEnv(p.command, env)
	if command == "" {
		return nil, errors.New("opencode executable unavailable in resolved environment")
	}
	process, err := p.startProcess(context.Background(), command, args, p.homeDir, env)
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
			if process.stdout != nil {
				_ = process.stdout.Close()
			}
			close(done)
			exited <- err
			close(exited)
		}()
	}
	server := &OpenCodeServer{
		URL:      fmt.Sprintf("http://127.0.0.1:%d", port),
		Port:     port,
		Version:  version,
		password: password,
		process:  process,
		exited:   exited,
		done:     done,
		identity: identity,
	}

	if process != nil && process.stdout != nil {
		if version == 2 {
			endpoint := readOpenCodeEndpoint(process.stdout)
			select {
			case port = <-endpoint:
				if port == 0 {
					_ = p.stopServer(server)
					return nil, errors.New("opencode v2 exited without a valid loopback ready signal")
				}
				server.Port = port
				server.URL = fmt.Sprintf("http://127.0.0.1:%d", port)
			case <-startCtx.Done():
				_ = p.stopServer(server)
				return nil, startCtx.Err()
			case <-done:
				_ = p.stopServer(server)
				return nil, errors.New("opencode v2 exited before becoming ready")
			}
		} else {
			go func() { defer process.stdout.Close(); _, _ = io.Copy(io.Discard, process.stdout) }()
		}
	} else if version == 2 {
		_ = p.stopServer(server)
		return nil, errors.New("opencode v2 has no startup output")
	}

	// Wait for it to answer rather than assuming it is up: a server that failed to bind returns
	// immediately, and handing out its URL produces "connection refused" from a code path that looks
	// like the session is fine.
	if err := p.waitReady(startCtx, server); err != nil {
		return nil, errors.Join(err, p.stopServer(server))
	}
	server.ensureExitWatcher()
	return server, nil
}

var openCodeReadyPattern = regexp.MustCompile(`(?:^|\n)server listening on http://127\.0\.0\.1:([0-9]+)\r?\n`)

// Retain at most one small output window, and keep draining after readiness. Provider
// output may contain secrets; none of it belongs in an error, log or persisted record.
func readOpenCodeEndpoint(stdout io.ReadCloser) <-chan int {
	ready := make(chan int, 1)
	go func() {
		defer stdout.Close()
		defer close(ready)
		buffer := make([]byte, 4096)
		window := ""
		announced := false
		for {
			n, err := stdout.Read(buffer)
			if !announced {
				window += string(buffer[:n])
				if match := openCodeReadyPattern.FindStringSubmatch(window); match != nil {
					port, parseErr := strconv.Atoi(match[1])
					if parseErr == nil && port > 0 && port <= 65535 {
						ready <- port
						announced = true
					}
				}
				if len(window) > 8192 {
					window = window[len(window)-8192:]
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return ready
}

// waitReady polls the server until it answers or the budget expires.
func (p *OpenCodePool) waitReady(ctx context.Context, server *OpenCodeServer) error {
	deadline := time.Now().Add(p.startupTimeout)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		select {
		case <-server.done:
			return errors.New("opencode serve exited before becoming ready")
		default:
		}
		if p.serverAlive(server) {
			if err := ctx.Err(); err != nil {
				return err
			}
			select {
			case <-server.done:
				return errors.New("opencode serve exited before becoming ready")
			default:
			}
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("opencode serve did not answer on %s within %s", server.URL, p.startupTimeout)
		}
		select {
		case <-server.done:
			return errors.New("opencode serve exited before becoming ready")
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
// V1 wrappers need only a successful session endpoint. V2 must answer its native info API;
// a listening socket, 401, redirect or unrelated HTTP handler is not readiness.
func probeOpenCodeServer(server *OpenCodeServer) bool {
	client := newOpenCodeHTTPClientWithTimeout(server.password, 2*time.Second)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	defer client.CloseIdleConnections()
	endpoint := "/session"
	if server.Version == 2 {
		endpoint = "/api/info"
	}
	req, err := http.NewRequest(http.MethodGet, server.URL+endpoint, nil)
	if err != nil {
		return false
	}
	response, err := client.Do(req)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return false
	}
	if server.Version != 2 {
		return true
	}
	var info struct {
		Version string `json:"version"`
		PID     int    `json:"pid"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 64*1024)).Decode(&info) != nil {
		return false
	}
	version, err := openCodeMajorVersion(info.Version)
	return err == nil && version == 2 && info.PID > 0
}

// stopServer terminates the server and every process it spawned.
func (p *OpenCodePool) stopServer(server *OpenCodeServer) error {
	if server == nil {
		return nil
	}
	server.markIntentionalStop()
	return server.retireProcess()
}

func (server *OpenCodeServer) retireProcess() error {
	if server.process == nil || server.process.root == nil {
		return nil
	}
	server.stopOnce.Do(func() {
		if server.process.stop != nil {
			// The job remains ours after root exit, independent of PID reuse or identity capture.
			server.process.stop()
			return
		}
		if server.process.root.Pid > 0 {
			server.stopErr = proc.ShutdownProcessTree(server.process.root.Pid, server.done, server.identity)
		}
	})
	return server.stopErr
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

// The resolved environment is authoritative. Re-inheriting os.Environ here would
// undo configured removals; filtering still keeps Agent authority out of helpers.
func openCodeProcessEnvironment(resolved map[string]string) []string {
	values := openCodePoolEnv(openCodeLaunchEnvironment(resolved))
	env := make([]string, 0, len(values))
	for key, value := range values {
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
	if env == nil {
		builder.WriteString("\x00inherit-env")
	} else {
		builder.WriteString("\x00resolved-env")
	}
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
