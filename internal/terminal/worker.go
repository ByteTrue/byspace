package terminal

import (
	"crypto/hmac"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/proc"
)

// WorkerMain is entered before settlement or CLI dispatch. The inherited
// channel bootstraps identity only. No shell exists until the live elected
// parent also proves itself over the private transport.
func WorkerMain(version string) int {
	timer := time.AfterFunc(lease, func() { os.Exit(1) })
	var boot bootstrap
	info, err := os.Stdin.Stat()
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 || receive(os.Stdin, &boot, maxControl) != nil {
		return 1
	}
	_ = os.Stdin.Close()
	g := boot.grant
	id := g.Session
	if !validNonce(id.Nonce) || g.Previous.PID != os.Getppid() || !g.Previous.current(id.Home, id.Host) {
		return 1
	}
	exe, err := os.Executable()
	if err != nil {
		return 1
	}
	own, err := image(exe, version)
	if err != nil || own != g.Target {
		return 1
	}
	// A preflight has no credentials, listener, session or authority to launch.
	if boot.Probe {
		if _, err := os.Stdout.WriteString(id.Nonce); err != nil {
			return 1
		}
		return 0
	}
	user, err := principal()
	if err != nil || user != id.Principal || own != g.Origin ||
		id.PID != os.Getpid() || id.Birth == "" || id.Birth != proc.CaptureProcessIdentity(id.PID) ||
		g.Epoch != 1 || g.Secret == "" || g.Cleanup == "" {
		return 1
	}
	dir, err := os.Stat(id.Home)
	if err != nil {
		return 1
	}
	cwd, err := os.Stat(id.Cwd)
	if err != nil {
		return 1
	}
	ln, err := workerListen(id)
	if err != nil {
		return 1
	}
	defer ln.Close()
	timer.Stop()
	w := worker{grant: g, home: dir, cwd: cwd, listener: ln}
	if err = w.run(); err != nil {
		return 1
	}
	return 0
}

type worker struct {
	grant       grant
	home, cwd   os.FileInfo
	listener    net.Listener
	session     *Session
	activityURL string
	claim       string
	owner       election
}

func validNonce(n string) bool { return len(n) == 26 && !strings.ContainsAny(n, "/\\:.\x00") }
func sameDir(name string, original os.FileInfo) bool {
	info, err := os.Stat(name)
	return err == nil && info.IsDir() && os.SameFile(original, info)
}

func (w *worker) valid(owner election) bool {
	id := w.grant.Session
	return sameDir(id.Home, w.home) && owner.current(id.Home, id.Host)
}

// Accept is serial. A failed challenge never displaces an active connection
// or extends the original monotonic deadline. The same claim can retrieve a
// lost handshake reply up to the activation frame, never repeat an operation.
func (w *worker) accept() (net.Conn, proof, error) {
	deadline := time.Now().Add(claimWindow)
	timer := time.AfterFunc(time.Until(deadline), func() { _ = w.listener.Close() })
	defer timer.Stop()
	for time.Now().Before(deadline) {
		c, err := w.listener.Accept()
		if err != nil {
			return nil, proof{}, err
		}
		end := time.Now().Add(3 * time.Second)
		if deadline.Before(end) {
			end = deadline
		}
		_ = c.SetDeadline(end)
		p, ok := w.challenge(c)
		if ok && p.Action != "status" && time.Now().Before(deadline) {
			return c, p, nil
		}
		_ = c.Close()
	}
	return nil, proof{}, errFence
}

func (w *worker) challenge(c net.Conn) (proof, bool) {
	g := w.grant
	var p proof
	challenge := rand.Text()
	if send(c, challenge, maxControl) != nil || receive(c, &p, maxControl) != nil ||
		!workerPeer(c, p.Owner.PID, true) || !w.valid(p.Owner) ||
		!hmac.Equal(p.MAC, g.sign(p, challenge, "daemon")) {
		return p, false
	}
	switch p.Action {
	case "claim":
		if p.Epoch != g.Epoch || p.Build != g.Target || p.Claim == "" || !sameDir(g.Session.Cwd, w.cwd) {
			return p, false
		}
		path, err := proc.Executable(p.Owner.PID)
		if err != nil {
			return p, false
		}
		actual, err := image(path, p.Build.Version)
		if err != nil || actual != g.Target {
			return p, false
		}
		if w.session != nil && w.session.ExitCode() != nil {
			return p, false
		}
		if w.session == nil {
			if p.Owner != g.Previous {
				return p, false
			}
		} else if p.Owner == g.Previous || proc.ProcessStillMatches(g.Previous.PID, g.Previous.Birth) {
			return p, false
		}
		if w.claim != "" && (w.claim != p.Claim || w.owner != p.Owner) {
			return p, false
		}
		w.claim, w.owner = p.Claim, p.Owner
	case "stop", "status":
	default:
		return p, false
	}
	if send(c, g.sign(p, challenge, "worker"), maxControl) != nil {
		return p, false
	}
	var activate string
	return p, receive(c, &activate, maxControl) == nil && activate == p.Challenge && w.valid(p.Owner)
}

func (w *worker) run() (err error) {
	defer func() {
		if w.session != nil {
			err = errors.Join(err, w.session.Close())
		}
	}()
	for {
		c, p, e := w.accept()
		if e != nil {
			return e
		}
		if p.Action == "stop" {
			var result reply
			if w.session != nil {
				if err := w.session.Close(); err != nil {
					result.Error = err.Error()
				}
			}
			_ = c.SetWriteDeadline(time.Now().Add(lease))
			_ = send(c, result, maxControl)
			_ = c.Close()
			return nil
		}

		if w.session == nil {
			var opts StartOptions
			id := w.grant.Session
			if receive(c, &opts, maxRequest) != nil || opts.ID != id.ID ||
				opts.WorkspaceID != id.Workspace || filepath.Clean(opts.Cwd) != id.Cwd || !w.valid(p.Owner) {
				_ = c.Close()
				return errFence
			}
			opts.private = true
			w.activityURL = opts.ActivityURL
			w.session, e = StartSession(opts)
			if e != nil {
				_ = send(c, reply{Error: e.Error()}, maxControl)
				_ = c.Close()
				return e
			}
		}
		next, err := w.serve(c)
		_ = c.Close()
		if err != nil || next == "" {
			return err
		}
		w.grant.Secret = next
		w.grant.Previous = p.Owner
		w.grant.Epoch++
		w.claim = ""
	}
}

// There is one ordered reader and one writer per epoch. Only a wakeup is
// queued for output. Even a stalled pipe cannot block the PTY publisher.
func (w *worker) serve(c net.Conn) (string, error) {
	s := w.session
	wake := make(chan struct{}, 1)
	notify := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	unsub, cursor := s.Subscribe(func(OutputEvent) { notify() })
	defer unsub()
	s.mu.Lock()
	s.onActivityChange = func(string, string) { notify() }
	s.mu.Unlock()
	rows, cols := s.Size()
	state := reply{
		PID: s.Pid(), Command: s.Command(), Rows: rows, Cols: cols, Revision: cursor,
		Activity: s.Activity(), Reason: s.AttentionReason(), Output: s.LastOutputAt(),
		Token: s.ActivityToken, URL: w.activityURL,
	}
	if err := send(c, state, maxControl); err != nil {
		return "", err
	}
	_ = c.SetDeadline(time.Time{})
	incoming := make(chan request)
	done := make(chan struct{})
	defer close(done)
	go func() {
		defer close(incoming)
		for {
			var r request
			_ = c.SetReadDeadline(time.Now().Add(lease))
			if receive(c, &r, maxRequest) != nil {
				return
			}
			select {
			case incoming <- r:
			case <-done:
				return
			}
		}
	}()
	write := func(r reply) error {
		_ = c.SetWriteDeadline(time.Now().Add(lease))
		return send(c, r, maxReply)
	}
	flush := func() error {
		s.mu.Lock()
		chunks := s.backlog.chunksSince(cursor)
		ev := reply{Event: "output", Revision: s.revision, Activity: s.activityState, Reason: s.attentionReason, Output: s.lastOutputAt}
		s.mu.Unlock()
		ev.Chunks = chunks
		cursor = ev.Revision
		return write(ev)
	}
	var seq uint64
	var sealed string
	var target build
	for {
		select {
		case <-s.Exited():
			err := s.Close()
			if flush() != nil {
				return "", errFence
			}
			return "", errors.Join(err, write(reply{Event: "exit", Code: s.ExitCode()}))
		case <-wake:
			if !w.valid(w.owner) || flush() != nil {
				return "", errFence
			}
		case r, ok := <-incoming:
			seq++
			if !ok || r.Epoch != w.grant.Epoch || r.Seq != seq || !w.valid(w.owner) {
				return "", errFence
			}
			response := reply{Seq: seq}
			switch r.Op {
			case "stop":
				err := s.Close()
				if err != nil {
					response.Error = err.Error()
				}
				_ = flush()
				return "", errors.Join(err, write(response))
			case "seal":
				if sealed != "" || r.Secret == "" || r.Target == nil ||
					r.Target.Protocol != dataProtocol || len(r.Target.Digest) != 64 || r.Target.Version == "" {
					return "", errFence
				}
				sealed, target = r.Secret, *r.Target
				ReleaseDeviceClaims(s)
			case "commit":
				if sealed == "" {
					return "", errFence
				}
				w.grant.Target = target
				return sealed, write(response)
			case "heartbeat":
			default:
				if sealed != "" {
					return "", errFence
				}
				// A blocked PTY write must not prevent owner-loss cleanup.
				timer := time.AfterFunc(lease, func() { _ = s.Close() })
				err := w.apply(r, &response)
				timer.Stop()
				if err != nil {
					response.Error = err.Error()
				}
			}
			if r.Op == "activity" && response.Changed {
				if err := flush(); err != nil {
					return "", err
				}
			}
			if err := write(response); err != nil {
				return "", err
			}
		}
	}
}

func (w *worker) apply(r request, out *reply) error {
	s := w.session
	switch r.Op {
	case "input":
		return s.WriteInput(r.Bytes)
	case "resize":
		if !ValidSize(int(r.Rows), int(r.Cols)) {
			return errFence
		}
		return s.Resize(r.Rows, r.Cols)
	case "colors":
		s.deviceMu.Lock()
		s.colors = r.Colors
		s.deviceMu.Unlock()
	case "resume":
		gap := s.ResumeSince(r.Revision)
		if gap == nil {
			out.Revision = -1
		} else {
			out.Revision = gap.Revision
			out.Bytes = []byte(gap.Data)
		}
	case "snapshot":
		out.Bytes, out.Revision = s.SnapshotFrame(r.Slot, r.Lines)
	case "capture":
		out.Lines = s.VT().CaptureRows(r.Strip)
	case "modes":
		out.Bytes = []byte(s.VT().ReplayPreamble())
	case "activity":
		out.Changed = s.SetActivity(string(r.Bytes))
	case "clear":
		s.ClearAttention()
	default:
		return errFence
	}
	return nil
}
