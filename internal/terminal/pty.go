package terminal

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/aymanbagabas/go-pty"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/proc"
)

type OutputEvent struct {
	Data     []byte
	Revision int64
}

// Session manages a live PTY process, its output backlog, and active subscribers.
type Session struct {
	worker                 *workerClient
	remoteRows, remoteCols uint16
	deviceMu               sync.Mutex
	sizeOwner              string
	sizeResume             <-chan struct{}
	paletteOwner           string
	colors                 palette
	colorQuery             colorQuery
	ID                     string
	Name                   string
	// Title is the user's rename. It is separate from Name because Name is what the rename
	// replaces and Title is what the client shows in the tab label.
	Title         string
	Cwd           string
	WorkspaceID   string
	ActivityToken string

	mu              sync.Mutex
	cmd             *pty.Cmd
	releaseJob      func() error
	processIdentity string
	// ptmx is the master side of the pseudo-terminal. On Unix it is the pty master; on Windows it
	// is the ConPTY pseudo console. Read, Write, Resize and Close all go through the library so one
	// code path serves both — a bare *os.File only exists on Unix, which is why Windows had no
	// terminal at all.
	ptmx     pty.Pty
	revision int64

	lastOutputAt  time.Time
	activityState string // "idle" | "working"
	// attentionReason marks why a terminal wants attention. "finished" is set when a working
	// agent goes idle, which is what the sidebar's rollup shows; without it a long task that
	// just completed looks the same as one that never ran.
	attentionReason string
	// onActivityChange reports state and, when the state is idle because work just finished, the
	// attention reason. Without the reason a completed long task looks like one that never ran.
	onActivityChange func(state, attentionReason string)
	vt               *VTGrid
	backlog          *Backlog
	subscribers      map[int]func(OutputEvent)
	nextSubID        int
	closed           bool
	closeOnce        sync.Once
	closeErr         error
	done             chan struct{}
	// exited closes when the child process itself has exited, which is earlier than done when
	// the process leaves children behind on the pty. Callers that start work in a terminal (the
	// workspace scripts) need the exit code, and only Wait can produce it.
	exited   chan struct{}
	exitCode *int
}

type StartOptions struct {
	DefaultColors *DefaultColors
	ID            string
	Name          string
	Cwd           string
	WorkspaceID   string
	ActivityToken string
	// Title is the name the user gave the terminal. It stays separate from Name, which is the
	// generated "Terminal 1" label: renaming one does not change what the tab is, and the client
	// reads the two fields independently.
	Title string
	// ActivityURL is where a shell hook posts activity. Without it the hook has no destination and
	// every terminal reports idle forever.
	ActivityURL      string
	OnActivityChange func(state, attentionReason string) `json:"-"`
	private          bool
	Command          string
	Args             []string
	Env              []string
	Rows             uint16
	Cols             uint16
}

func StartSession(opts StartOptions) (*Session, error) {
	shell := opts.Command
	args := opts.Args
	if shell == "" {
		// Same resolution the picker reports, so "Auto" and what actually spawns cannot drift.
		shell = ResolveDefaultShell("")
	}
	rows := opts.Rows
	if rows == 0 {
		rows = 24
	}
	cols := opts.Cols
	if cols == 0 {
		cols = 80
	}

	if !ValidSize(int(rows), int(cols)) {
		return nil, fmt.Errorf("invalid terminal dimensions")
	}

	// Windows: point the PTY backend at the bundled ConPTY before the first pseudo console exists.
	// The inbox implementation loses the mouse-mode DECSETs a full-screen TUI writes; the bundled
	// OpenConsole forwards them. No-op on Unix.
	ensureConptyRuntime()
	term, err := pty.New()
	if err != nil {
		return nil, fmt.Errorf("terminal: create pseudo-terminal: %w", err)
	}
	cmd := term.Command(shell, args...)
	cmd.SysProcAttr = proc.OwnProcessGroup(cmd.SysProcAttr)
	if opts.Cwd != "" {
		cmd.Dir = opts.Cwd
	}
	if len(opts.Env) > 0 {
		cmd.Env = home.ExternalProcessEnv(opts.Env)
	} else {
		// Strip runtime-control keys: a terminal that inherits the supervisor's identity makes
		// the Pi activity extension believe it is an inherited child and register no handlers,
		// so the terminal never reports running/idle.
		cmd.Env = home.ExternalProcessEnv(os.Environ())
	}
	actToken := opts.ActivityToken
	if actToken == "" {
		var b [12]byte
		_, _ = rand.Read(b[:])
		actToken = hex.EncodeToString(b[:])
	}
	if opts.ID != "" {
		cmd.Env = append(cmd.Env, "BYSPACE_TERMINAL_ID="+opts.ID)
	}
	cmd.Env = append(cmd.Env, "BYSPACE_ACTIVITY_TOKEN="+actToken)
	if activityURL := strings.TrimSpace(opts.ActivityURL); activityURL != "" {
		cmd.Env = append(cmd.Env, "BYSPACE_TERMINAL_ACTIVITY_URL="+activityURL)
	}
	// Agent hooks call "$BYSPACE_HOOK_CLI hooks ...". Point it at the daemon's own binary and put
	// that directory on PATH: the hook runs inside the user's shell, where a repo checkout's CLI is
	// not installed, so the default `byspace` lookup finds nothing and the hook dies quietly.
	if cli := byspaceCLIPath(); cli != "" {
		cmd.Env = append(cmd.Env, "BYSPACE_HOOK_CLI="+cli)
		cmd.Env = prependDirToPath(cmd.Env, filepath.Dir(cli))
	}

	// Size before start so the first render has the right dimensions; resizing after a process
	// has already drawn leaves the shell believing the old geometry.
	if err := term.Resize(int(cols), int(rows)); err != nil {
		_ = term.Close()
		return nil, fmt.Errorf("terminal: size pseudo-terminal: %w", err)
	}
	var releaseJob func() error
	if opts.private {
		releaseJob, err = contain(cmd)
		if err != nil {
			_ = term.Close()
			return nil, err
		}
	}
	if err := cmd.Start(); err != nil {
		if releaseJob != nil {
			_ = releaseJob()
		}
		_ = term.Close()
		return nil, err
	}

	s := &Session{
		ID:               opts.ID,
		Name:             opts.Name,
		Cwd:              opts.Cwd,
		WorkspaceID:      opts.WorkspaceID,
		ActivityToken:    actToken,
		Title:            strings.TrimSpace(opts.Title),
		cmd:              cmd,
		releaseJob:       releaseJob,
		processIdentity:  proc.CaptureProcessIdentity(cmd.Process.Pid),
		ptmx:             term,
		activityState:    "idle",
		onActivityChange: opts.OnActivityChange,
		vt:               NewVTGrid(int(rows), int(cols)),
		backlog:          NewBacklog(MaxBacklogChars),
		subscribers:      make(map[int]func(OutputEvent)),
		done:             make(chan struct{}),
		exited:           make(chan struct{}),
	}

	s.colors, _ = opts.DefaultColors.resolve()
	go s.readLoop()
	// Reap the child in its own goroutine: without Wait the exit code is lost and a finished
	// process stays a zombie until the session is closed.
	go s.waitForExit()
	return s, nil
}

func (s *Session) waitForExit() {
	code := 0
	if err := s.cmd.Wait(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		} else {
			code = -1
		}
	}
	s.mu.Lock()
	s.exitCode = &code
	s.mu.Unlock()
	close(s.exited)
}

// Exited closes when the child process has exited; ExitCode reports why. Both matter to
// callers that render a terminal-backed task's result.
func (s *Session) Exited() <-chan struct{} { return s.exited }

func (s *Session) ExitCode() *int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exitCode
}

// Pid reports the child's process id, or 0 once it is gone.
func (s *Session) Pid() int {
	if s.worker != nil {
		return s.worker.pid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cmd == nil || s.cmd.Process == nil {
		return 0
	}
	return s.cmd.Process.Pid
}

// Command reports the executable path used to start the session.
func (s *Session) Command() string {
	if s.worker != nil {
		return s.worker.command
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cmd == nil {
		return ""
	}
	return s.cmd.Path
}

// outputCoalesceWindow bounds how long a burst of PTY reads waits before being sent.
//
// Ported from terminal-output-coalescer.ts. Every read used to produce one websocket frame, so
// a command that prints in many small writes (a build log, `yes`) produced a frame per read —
// the client spent its time on frame overhead instead of rendering. The window is short enough
// that interactive echo still feels immediate.
const outputCoalesceWindow = 5 * time.Millisecond

func (s *Session) readLoop() {
	defer close(s.done)
	buf := make([]byte, 32*1024)

	var pending []byte
	var pendingTimer *time.Timer
	var flushMu sync.Mutex

	flush := func() {
		flushMu.Lock()
		// EOF must join any timer still delivering the preceding batch.
		defer flushMu.Unlock()
		chunk := pending
		pending = nil
		pendingTimer = nil
		if len(chunk) == 0 {
			return
		}
		s.publishOutput(chunk)
	}

	for {
		n, err := s.ptmx.Read(buf)
		if n > 0 {
			chunk := append([]byte(nil), buf[:n]...)
			// Activity detection runs on arrival, not on flush: the indicator should react to a
			// command boundary without waiting for the coalescing window.
			if bytes.Contains(chunk, []byte("\x1b]633;D")) {
				s.SetActivity("idle")
			} else if bytes.Contains(chunk, []byte("\x1b]633;C")) {
				s.SetActivity("working")
			}
			s.answerOSCColorQueries(chunk)
			// Serialize leading and timer flushes through fan-out. A later read
			// must never publish before an already detached timer batch.
			flushMu.Lock()
			if pendingTimer == nil {
				s.publishOutput(chunk)
				pendingTimer = time.AfterFunc(outputCoalesceWindow, flush)
			} else {
				pending = append(pending, chunk...)
				if len(pending) >= 128*1024 {
					s.publishOutput(pending)
					pending = nil
				}
			}
			flushMu.Unlock()
		}
		if err != nil {
			flush()
			return
		}
	}
}

// publishOutput records a chunk in the backlog and hands it to subscribers.
func (s *Session) publishOutput(chunk []byte) {
	s.mu.Lock()
	s.vt.Write(chunk)
	s.revision++
	rev := s.revision
	s.lastOutputAt = time.Now()
	s.backlog.Append(rev, string(chunk))
	subs := make([]func(OutputEvent), 0, len(s.subscribers))
	for _, fn := range s.subscribers {
		subs = append(subs, fn)
	}
	s.mu.Unlock()

	ev := OutputEvent{Data: chunk, Revision: rev}
	for _, fn := range subs {
		fn(ev)
	}
}

func (s *Session) WriteInput(data []byte) error {
	if s.worker != nil {
		_, err := s.worker.call(request{Op: "input", Bytes: data})
		return err
	}
	s.mu.Lock()
	ptmx := s.ptmx
	closed := s.closed
	s.mu.Unlock()
	if closed || ptmx == nil {
		return os.ErrClosed
	}
	_, err := ptmx.Write(data)
	return err
}

func (s *Session) Resize(rows, cols uint16) error {
	if s.worker != nil {
		if _, err := s.worker.call(request{Op: "resize", Rows: rows, Cols: cols}); err != nil {
			return err
		}
		s.mu.Lock()
		s.remoteRows, s.remoteCols = rows, cols
		s.mu.Unlock()
		return nil
	}
	s.mu.Lock()
	ptmx := s.ptmx
	closed := s.closed
	s.mu.Unlock()
	if closed || ptmx == nil {
		return os.ErrClosed
	}
	s.vt.Resize(int(rows), int(cols))
	// Resize takes (width, height); the grid above is (rows, cols).
	return ptmx.Resize(int(cols), int(rows))
}

func (s *Session) VT() *VTGrid { return s.vt }

// Size reports the current grid dimensions.
func (s *Session) Size() (rows, cols uint16) {
	if s.worker != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.remoteRows, s.remoteCols
	}
	r, c := s.vt.Size()
	return uint16(r), uint16(c)
}

func (s *Session) Subscribe(fn func(OutputEvent)) (unsubscribe func(), currentRevision int64) {
	s.mu.Lock()
	id := s.nextSubID
	s.nextSubID++
	s.subscribers[id] = fn
	rev := s.revision
	s.mu.Unlock()

	return func() {
		s.mu.Lock()
		delete(s.subscribers, id)
		s.mu.Unlock()
	}, rev
}

// OutputListenerCount reports active output callbacks, including clients restoring a pane.
func (s *Session) OutputListenerCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.subscribers)
}

func (s *Session) ResumeSince(revision int64) *Resumption {
	if s.worker != nil {
		r, err := s.worker.call(request{Op: "resume", Revision: revision})
		if err != nil || r.Revision < 0 {
			return nil
		}
		return &Resumption{Data: string(r.Bytes), Revision: r.Revision}
	}
	return s.backlog.Since(revision)
}

func (s *Session) Activity() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activityState == "" {
		return "idle"
	}
	return s.activityState
}

// LastOutputAt reports when the terminal last produced output, or the zero time when it never did.
func (s *Session) LastOutputAt() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastOutputAt
}

// SetActivity records what the agent inside the terminal is doing.
//
// The three inputs are not three states: "attention" means the agent is waiting for the user, which
// is idle plus a reason. "idle" right after "working" likewise means the work finished, and a
// repeated "idle" must not wipe that marker — the tab still has something to show.
func (s *Session) SetActivity(state string) bool {
	if state != "idle" && state != "working" && state != "attention" {
		return false
	}
	if s.worker != nil {
		result, err := s.worker.call(request{Op: "activity", Bytes: []byte(state)})
		return err == nil && result.Changed
	}
	s.mu.Lock()
	// attention maps to idle plus a reason, so the state machine below sees two states and one
	// reason rather than three states.
	nextState, nextReason := state, ""
	if state == "attention" {
		nextState, nextReason = "idle", "needs_input"
	} else if state == "idle" {
		switch {
		case s.activityState == "working":
			nextReason = "finished"
		case s.attentionReason == "finished":
			// Already recorded; a second idle report is the same fact.
			s.mu.Unlock()
			return false
		}
	}
	// An unchanged pair is not a change: broadcasting it would re-render every client's tab for
	// nothing, and the tests count those.
	if s.activityState == nextState && s.attentionReason == nextReason {
		s.mu.Unlock()
		return false
	}
	s.activityState = nextState
	s.attentionReason = nextReason
	reason := s.attentionReason
	cb := s.onActivityChange
	s.mu.Unlock()
	if cb != nil {
		cb(nextState, reason)
	}
	return true
}

// Terminate stops the process tree and waits through bounded graceful and forceful phases.
func (s *Session) Terminate() error {
	s.mu.Lock()
	cmd := s.cmd
	s.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	if s.releaseJob != nil {
		// Allow console clients to exit on EOF. A blocked pipe or a child
		// detached from the console cannot prevent Job termination.
		if in, ok := s.ptmx.(interface{ CloseInput() error }); ok {
			go func() { _ = in.CloseInput() }()
			select {
			case <-s.exited:
			case <-time.After(500 * time.Millisecond):
			}
		}
		return s.releaseJob()
	}
	return proc.ShutdownProcessTree(cmd.Process.Pid, s.exited, s.processIdentity)
}

func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		if s.worker != nil {
			s.closeErr = s.worker.stop()
			return
		}
		s.mu.Lock()
		s.closed = true
		ptmx := s.ptmx
		s.mu.Unlock()
		s.closeErr = s.Terminate()
		if ptmx != nil {
			// Unix keeps a parent copy of the slave. Drop it to signal EOF,
			// leaving the master readable until the last batch is delivered.
			if unix, ok := ptmx.(interface{ Slave() *os.File }); ok && s.closeErr == nil {
				_ = unix.Slave().Close()
				defer ptmx.Close()
			} else {
				_ = ptmx.Close()
			}
		}
		if s.closeErr == nil {
			select {
			case <-s.done:
			case <-time.After(5 * time.Second):
				s.closeErr = fmt.Errorf("timed out draining terminal %s", s.ID)
			}
		}
	})
	return s.closeErr
}

// AttentionReason reports why this terminal wants attention, or "" when it does not.
func (s *Session) AttentionReason() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.attentionReason
}

// SetTitle records the user's rename. The name stays as it was: the two fields answer different
// questions and the client renders both.
func (s *Session) SetTitle(title string) bool {
	trimmed := strings.TrimSpace(title)
	if s == nil || trimmed == "" {
		return false
	}
	s.mu.Lock()
	s.Title = trimmed
	s.mu.Unlock()
	return true
}

// TitleValue is the user's rename, or "" when nobody renamed the terminal.
func (s *Session) TitleValue() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Title
}

// ClearAttention drops the attention marker once the user has seen it.
func (s *Session) ClearAttention() {
	if s.worker != nil {
		_, _ = s.worker.call(request{Op: "clear"})
	}
	s.mu.Lock()
	s.attentionReason = ""
	s.mu.Unlock()
}

// Only the PTY read loop advances this matcher. It never buffers the body
// of a malformed OSC, and leaves every byte available to the renderer.
type colorQuery struct {
	step int
	code byte
}

func (q *colorQuery) feed(c byte) byte {
	const prefix = "\x1b]10;?"
	switch {
	case q.step == len(prefix) && c == '\a', q.step == len(prefix)+1 && c == '\\':
		q.step = 0
		return q.code
	case q.step == len(prefix) && c == '\x1b':
		q.step++
	case c == '\x1b':
		q.step = 1
	case q.step == 3 && c >= '0' && c <= '2':
		q.code = c
		q.step++
	case q.step < len(prefix) && c == prefix[q.step]:
		q.step++
	default:
		q.step = 0
	}
	return 0
}

func (s *Session) answerOSCColorQueries(chunk []byte) {
	if s.ptmx == nil || (s.colorQuery.step == 0 && bytes.IndexByte(chunk, 0x1b) < 0) {
		return
	}
	var replies strings.Builder
	for _, c := range chunk {
		if digit := s.colorQuery.feed(c); digit != 0 {
			code := "1" + string(digit)
			replies.WriteString("\x1b]" + code + ";" + s.colorReply(digit) + "\x1b\\")
		}
	}
	if replies.Len() != 0 {
		_, _ = s.ptmx.Write([]byte(replies.String()))
	}
}

// byspaceCLIPath returns the path to the CLI a terminal should hand to agent hooks.
//
// Hooks run `"${BYSPACE_HOOK_CLI:-byspace}" hooks ...`, so without this the terminal falls back to
// whatever `byspace` happens to be on PATH — which in a repo checkout is nothing at all, and the
// hook then fails silently inside a shell the user cannot see. BYSPACE_CLI overrides it, matching
// the node daemon, for the case where the CLI lives somewhere the daemon cannot guess.
func byspaceCLIPath() string {
	if override := strings.TrimSpace(os.Getenv("BYSPACE_CLI")); override != "" {
		return override
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, resolveErr := filepath.EvalSymlinks(exe); resolveErr == nil {
		exe = resolved
	}
	return exe
}

// prependDirToPath puts dir in front of PATH.
//
// Prepending rather than appending matters: a stale globally installed byspace would otherwise win,
// and a hook that talks to the wrong daemon reports nothing.
func prependDirToPath(env []string, dir string) []string {
	if dir == "" {
		return env
	}
	key := "PATH"
	for _, entry := range env {
		if name, _, ok := strings.Cut(entry, "="); ok && strings.EqualFold(name, "PATH") {
			key = name
			break
		}
	}
	var current string
	for _, entry := range env {
		if name, value, ok := strings.Cut(entry, "="); ok && strings.EqualFold(name, "PATH") {
			current = value
			break
		}
	}
	separator := ":"
	if runtime.GOOS == "windows" {
		separator = ";"
	}
	joined := dir
	if current != "" {
		joined += separator + current
	}
	return home.ExternalProcessEnv(env, map[string]string{key: joined})
}
