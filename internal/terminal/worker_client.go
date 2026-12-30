package terminal

import (
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/proc"
)

// The daemon retains device claims, client authorization and subscriptions.
// The only copy of the grid, parser and byte history stays beside the PTY.
type workerClient struct {
	owner             *Workers
	grant             grant
	conn              net.Conn
	pid               int
	command           string
	replies           chan reply
	done              chan struct{}
	mu                sync.Mutex
	seq               uint64
	sealed, committed bool
}

func (o *Workers) attach(g grant, opts StartOptions) (*Session, error) {
	c, err := o.connect(g, "claim")
	if err != nil {
		return nil, err
	}
	if g.Epoch == 1 {
		if err = send(c, opts, maxRequest); err != nil {
			_ = c.Close()
			return nil, err
		}
	}
	var state reply
	if err = receive(c, &state, maxControl); err != nil {
		_ = c.Close()
		return nil, err
	}
	if state.Error != "" {
		_ = c.Close()
		return nil, errors.New(state.Error)
	}
	_ = c.SetDeadline(time.Time{})
	p := &workerClient{
		owner: o, grant: g, conn: c, pid: state.PID, command: state.Command,
		replies: make(chan reply, 1), done: make(chan struct{}),
	}
	s := &Session{
		worker: p, ID: opts.ID, Name: opts.Name, Title: opts.Title, Cwd: opts.Cwd, WorkspaceID: opts.WorkspaceID,
		activityState: state.Activity, attentionReason: state.Reason, onActivityChange: opts.OnActivityChange,
		lastOutputAt: state.Output, revision: state.Revision, remoteRows: state.Rows, remoteCols: state.Cols,
		subscribers: make(map[int]func(OutputEvent)), exited: make(chan struct{}), done: p.done,
	}
	if opts.ActivityURL == state.URL {
		s.ActivityToken = state.Token
	}
	s.colors, _ = opts.DefaultColors.resolve()
	go p.read(s)
	go p.heartbeat()
	return s, nil
}

func (p *workerClient) heartbeat() {
	ticker := time.NewTicker(lease / 3)
	defer ticker.Stop()
	for {
		select {
		case <-p.done:
			return
		case <-ticker.C:
			if _, err := p.call(request{Op: "heartbeat"}); err != nil {
				return
			}
		}
	}
}

func (p *workerClient) read(s *Session) {
	defer close(s.exited)
	defer close(p.done)
	defer p.conn.Close()
	for {
		var r reply
		if receive(p.conn, &r, maxReply) != nil {
			return
		}
		switch r.Event {
		case "":
			select {
			case p.replies <- r:
			default:
				return
			}
		case "exit":
			s.mu.Lock()
			s.exitCode = r.Code
			s.mu.Unlock()
			return
		case "output":
			if !p.owner.current() {
				return
			}
			s.mu.Lock()
			change := s.activityState != r.Activity || s.attentionReason != r.Reason
			s.activityState, s.attentionReason = r.Activity, r.Reason
			s.lastOutputAt = r.Output
			var subs []func(OutputEvent)
			if r.Revision > s.revision {
				s.revision = r.Revision
				for _, fn := range s.subscribers {
					subs = append(subs, fn)
				}
			}
			s.mu.Unlock()
			if change && s.onActivityChange != nil {
				go s.onActivityChange(r.Activity, r.Reason)
			}
			if len(r.Chunks) == 0 {
				r.Chunks = [][]byte{nil} // force snapshot after eviction
			}
			for i, data := range r.Chunks {
				ev := OutputEvent{Data: data, Revision: r.Revision - int64(len(r.Chunks)-1-i)}
				for _, fn := range subs {
					fn(ev)
				}
			}
		default:
			return
		}
	}
}

// At most one unacknowledged operation. A lost response retires the
// connection. In particular input is never retried on a new epoch.
func (p *workerClient) call(r request) (reply, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exchange(r)
}

func (p *workerClient) exchange(r request) (reply, error) {
	if p.committed || p.sealed && r.Op != "commit" && r.Op != "stop" && r.Op != "heartbeat" {
		return reply{}, os.ErrClosed
	}
	if len(r.Bytes) > 2<<20 {
		return reply{}, fmt.Errorf("terminal input too large")
	}
	select {
	case <-p.done:
		return reply{}, os.ErrClosed
	default:
	}
	p.seq++
	r.Seq, r.Epoch = p.seq, p.grant.Epoch
	_ = p.conn.SetWriteDeadline(time.Now().Add(lease))
	if send(p.conn, r, maxRequest) == nil {
		var result reply
		select {
		case result = <-p.replies:
		case <-p.done:
			// A final reply can arrive immediately before EOF.
			select {
			case result = <-p.replies:
			default:
			}
		case <-time.After(lease):
		}
		if result.Seq == r.Seq {
			if result.Error != "" {
				return result, errors.New(result.Error)
			}
			return result, nil
		}
	}
	_ = p.conn.Close()
	return reply{}, errors.New("terminal worker disconnected, delivery unknown")
}

func (p *workerClient) stop() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.committed {
		return os.ErrClosed
	}
	g := p.grant
	g.Secret = ""
	// Revoke any handoff first. The cleanup capability is retired only
	// after the specific worker birth has disappeared.
	saveErr := p.owner.save(g)
	result, err := p.exchange(request{Op: "stop"})
	_ = p.conn.Close()
	if !waitWorker(g.Session) || result.Error != "" {
		return errors.Join(saveErr, err, errFence)
	}
	return errors.Join(saveErr, p.owner.retire(g))
}

func waitWorker(id identity) bool {
	return proc.WaitForProcessTreeExit(id.PID, id.Birth, 10*time.Second)
}

func (s *Session) ManagedByWorker() bool { return s.worker != nil }

func (s *Session) CaptureRows(strip bool) []string {
	if s.worker == nil {
		return s.vt.CaptureRows(strip)
	}
	result, _ := s.worker.call(request{Op: "capture", Strip: strip})
	return result.Lines
}

func (s *Session) ReplayPreamble() string {
	if s.worker == nil {
		if s.vt == nil {
			return ""
		}
		return s.vt.ReplayPreamble()
	}
	result, _ := s.worker.call(request{Op: "modes"})
	return string(result.Bytes)
}

func (s *Session) setColors(colors palette) bool {
	if s.worker != nil {
		if _, err := s.worker.call(request{Op: "colors", Colors: colors}); err != nil {
			return false
		}
	}
	s.colors = colors
	return true
}
