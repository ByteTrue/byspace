package terminal

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/proc"
)

// Workers belongs to one acquisition of the daemon lock. In-process servers
// and managed tasks have no authority to acquire a worker.
type Workers struct {
	dir, host, user, exe string
	build, target        build
	inherited            []identity
	owner                election

	unverified bool
	pending    []grant
	retiring   []grant
}

func NewWorkers(dir, exe, version string, lock daemon.PIDLockInfo) (*Workers, error) {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	user, err := principal()
	if err != nil {
		return nil, err
	}
	b, err := image(exe, version)
	if err != nil {
		return nil, err
	}
	o := &Workers{dir: dir, host: lock.ServerID, owner: elected(lock), build: b, target: b, user: user, exe: exe}
	if !o.current() {
		return nil, errFence
	}
	return o, nil
}

// StopPending runs only when Stop has no serving daemon, or a replacement
// failed to launch. Claiming the same election excludes a successor. Supplying
// no tabs makes recovery cleanup-only even if the record was committed.
func StopPending(dir string) error {
	entries, err := os.ReadDir(filepath.Join(dir, "terminal-workers"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || len(entries) == 0 {
		return err
	}
	host, err := home.GetOrCreateServerID(dir)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return daemon.WithCleanupOwner(dir, host, func(lock daemon.PIDLockInfo) error {
		o, err := NewWorkers(dir, exe, "", lock)
		if err != nil {
			return err
		}
		o.Recover(nil, "", nil)
		return o.RetryCleanup()
	})
}

func (o *Workers) SameImage() bool {
	b, err := image(o.exe, o.build.Version)
	return err == nil && b == o.build
}

// PrepareSuccessor runs after installs and terminal requests drain. A replaced
// path alone is never authority to issue a grant. Require the install receipt,
// then ask that exact binary to check its own version and private protocol.
func (o *Workers) PrepareSuccessor(version, digest string) (bool, error) {
	if !o.current() {
		return false, errFence
	}
	if version == "" || digest == "" {
		return o.SameImage(), nil
	}
	target, err := image(o.exe, version)
	if err != nil || target.Digest != digest {
		return false, fmt.Errorf("installed executable no longer matches verified update: %w", errFence)
	}
	id := identity{Home: o.dir, Host: o.host, Nonce: rand.Text()}
	var in bytes.Buffer
	check := bootstrap{grant: grant{Session: id, Previous: o.owner, Target: target}, Probe: true}
	if err := send(&in, check, maxControl); err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := proc.CommandContext(ctx, o.exe, WorkerRole)
	detachWorker(cmd)
	cmd.Stdin = &in
	out, err := cmd.Output()
	if err != nil || string(out) != id.Nonce {
		return false, nil
	}
	o.target = target
	return true, nil
}

// PreviousImageInUse includes unclaimed workers until their exit is confirmed.
func (o *Workers) PreviousImageInUse() bool {
	for _, id := range o.inherited {
		if proc.ProcessStillMatches(id.PID, id.Birth) {
			return true
		}
	}
	return o.unverified
}

func (o *Workers) current() bool     { return o.owner.PID == os.Getpid() && o.owner.current(o.dir, o.host) }
func (o *Workers) directory() string { return filepath.Join(o.dir, "terminal-workers") }
func (o *Workers) save(g grant) error {
	if !o.current() {
		return errFence
	}
	data, err := json.Marshal(g)
	if err != nil {
		return err
	}
	sealed, err := protect(data, true)
	if err != nil {
		return err
	}
	return home.WriteAtomic(filepath.Join(o.directory(), g.Session.Nonce), sealed, 0600)
}

func (o *Workers) retire(g grant) error {
	if !o.current() {
		return errFence
	}
	err := os.Remove(filepath.Join(o.directory(), g.Session.Nonce))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (o *Workers) load(name string) (grant, error) {
	var g grant
	if !validNonce(name) {
		return g, errFence
	}
	f, err := os.Open(filepath.Join(o.directory(), name))
	if err != nil {
		return g, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxControl))
	if err != nil {
		return g, err
	}
	data, err = protect(data, false)
	if err != nil {
		return g, err
	}
	if json.Unmarshal(data, &g) != nil || g.Session.Nonce != name ||
		g.Session.Home != o.dir || g.Session.Principal != o.user || g.Session.Host != o.host ||
		g.Session.Birth == "" || g.Cleanup == "" {
		return grant{}, errFence
	}
	return g, nil
}

func (o *Workers) connect(g grant, action string) (net.Conn, error) {
	if !o.current() {
		return nil, errFence
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p := proof{Owner: o.owner, Epoch: g.Epoch, Build: o.build, Action: action, Claim: rand.Text()}
	for {
		if !proc.ProcessStillMatches(g.Session.PID, g.Session.Birth) {
			return nil, errFence
		}
		c, err := workerDial(ctx, g.Session)
		if err == nil {
			if err = g.authenticate(c, p); err == nil {
				return c, nil
			}
			_ = c.Close()
			if errors.Is(err, errFence) {
				return nil, err
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(15 * time.Millisecond):
		}
	}
}

func (o *Workers) Start(opts StartOptions) (*Session, error) {
	if !o.current() || !o.SameImage() {
		return nil, errFence
	}
	cmd := proc.Command(o.exe, WorkerRole)
	detachWorker(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	defer stdin.Close()
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	go func() { _ = cmd.Wait() }()
	pid := cmd.Process.Pid
	id := identity{
		Home: o.dir, Principal: o.user, Host: o.host, ID: opts.ID,
		Workspace: opts.WorkspaceID, Cwd: filepath.Clean(opts.Cwd),
		Nonce: rand.Text(), PID: pid, Birth: proc.CaptureProcessIdentity(pid),
	}
	if id.Birth == "" {
		return nil, errFence
	}
	g := grant{Session: id, Origin: o.build, Target: o.build, Previous: o.owner, Epoch: 1, Cleanup: rand.Text()}
	if err = o.save(g); err != nil {
		return nil, err
	}
	g.Secret = rand.Text()
	if err = send(stdin, bootstrap{grant: g}, maxControl); err == nil {
		_ = stdin.Close()
		var s *Session
		s, err = o.attach(g, opts)
		if err == nil {
			return s, nil
		}
	}
	_ = stdin.Close()
	// The command might already have started. Close the connection and
	// reap through the cleanup credential, never repeat the launch.
	return nil, errors.Join(fmt.Errorf("start terminal worker: %w", err), o.cancel(g))
}

// Recover consumes only committed grants, and never takes a command from
// storage. A rejected or orphaned record can authorize cleanup only.
func (o *Workers) Recover(tabs []PersistedTerminalSession, activityURL string, changed func(PersistedTerminalSession, string)) map[string]*Session {
	sessions := make(map[string]*Session)
	counts := make(map[string]int)
	for _, tab := range tabs {
		counts[tab.ID]++
	}
	entries, err := os.ReadDir(o.directory())
	o.unverified = err != nil && !errors.Is(err, os.ErrNotExist)
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !validNonce(entry.Name()) {
			continue
		}
		g, err := o.load(entry.Name())
		if err != nil {
			o.unverified = true
			continue
		}
		id := g.Session
		if g.Origin != o.build {
			o.inherited = append(o.inherited, id)
		}
		committed := g.Epoch > 1 && g.Secret != "" && g.Target == o.build && g.Origin.Protocol == o.build.Protocol
		if committed && counts[id.ID] == 1 && sessions[id.ID] == nil && len(sessions) < 256 {
			for _, tab := range tabs {
				if id.ID != tab.ID || id.Workspace != tab.WorkspaceID || id.Cwd != filepath.Clean(tab.Cwd) {
					continue
				}
				opts := StartOptions{
					ID: id.ID, Cwd: tab.Cwd, WorkspaceID: tab.WorkspaceID, Name: tab.Name, Title: tab.Title, ActivityURL: activityURL,
				}
				if changed != nil {
					opts.OnActivityChange = func(_, reason string) { changed(tab, reason) }
				}
				s, err := o.attach(g, opts)
				if err == nil {
					g.Secret = ""
					if o.save(g) == nil {
						sessions[id.ID] = s
					} else {
						_ = s.Close()
					}
				}
				break
			}
		}
		if s := sessions[id.ID]; s == nil || s.worker.grant.Session != id {
			if err := o.cancel(g); err != nil {
				o.retiring = append(o.retiring, g)
			}
		}
	}
	return sessions
}

func (o *Workers) cancel(g grant) error {
	g.Secret = ""
	if err := o.save(g); err != nil {
		return err
	}
	if proc.ProcessStillMatches(g.Session.PID, g.Session.Birth) {
		if c, err := o.connect(g, "stop"); err == nil {
			_ = c.SetReadDeadline(time.Now().Add(lease))
			var result reply
			readErr := receive(c, &result, maxControl)
			_ = c.Close()
			if readErr == nil && result.Error != "" {
				return errors.New(result.Error)
			}
		}
	}
	if !waitWorker(g.Session) {
		return errors.New("terminal cleanup unconfirmed")
	}
	return o.retire(g)
}

// Seal excludes subsequent input and device changes. Only after every
// unrelated close has succeeded may the daemon publish and commit grants.
func (o *Workers) Seal(s *Session) error {
	p := s.worker
	p.mu.Lock()
	defer p.mu.Unlock()
	g := p.grant
	g.Epoch++
	g.Target = o.target
	g.Previous = o.owner
	g.Secret = rand.Text()
	if _, err := p.exchange(request{Op: "seal", Secret: g.Secret, Target: &g.Target}); err != nil {
		return err
	}
	p.sealed = true
	o.pending = append(o.pending, g)
	return nil
}

func (o *Workers) Commit(sessions []*Session) error {
	target, err := image(o.exe, o.target.Version)
	if err != nil || target != o.target {
		return errFence
	}
	for _, g := range o.pending {
		if err := o.save(g); err != nil {
			return err
		}
	}
	for _, s := range sessions {
		p := s.worker
		p.mu.Lock()
		_, err := p.exchange(request{Op: "commit"})
		p.committed = err == nil
		p.mu.Unlock()
		if err != nil {
			return err
		}
	}
	return nil
}

func (o *Workers) CleanupPending(id string) bool {
	if o.unverified {
		return true
	}
	for _, g := range o.retiring {
		if g.Session.ID == id {
			return true
		}
	}
	return false
}

func (o *Workers) RetryCleanup() error {
	var errs []error
	if o.unverified {
		errs = append(errs, errors.New("cannot verify terminal cleanup records"))
	}
	for _, g := range o.retiring {
		errs = append(errs, o.cancel(g))
	}
	return errors.Join(errs...)
}

func (o *Workers) Abort() error {
	var errs []error
	for _, g := range o.pending {
		errs = append(errs, o.cancel(g))
	}
	return errors.Join(errs...)
}
