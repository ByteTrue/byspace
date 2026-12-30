package terminal

import (
	"crypto/rand"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/proc"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == WorkerRole {
		os.Exit(WorkerMain("fixture"))
	}
	os.Exit(m.Run())
}

func electFixture(t *testing.T, dir string) (*Workers, daemon.PIDLockInfo) {
	t.Helper()
	lock, err := daemon.AcquirePIDLock(dir, daemon.PIDLockInfo{PID: os.Getpid(), ServerID: filepath.Base(dir)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { daemon.RemovePID(dir, lock) })
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	workers, err := NewWorkers(dir, exe, "fixture", lock)
	if err != nil {
		t.Fatal(err)
	}
	return workers, lock
}

func startFixture(t *testing.T, o *Workers, id string) *Session {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOCALAPPDATA", t.TempDir())
	s, err := o.Start(StartOptions{ID: id, Cwd: o.dir, WorkspaceID: "workspace", Rows: 12, Cols: 72, Command: node, Args: []string{"-e", "process.stdin.setRawMode(true); process.stdin.on('data',b=>process.stdout.write(b)); console.log('READY')"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	waitOutput(t, s, "READY")
	return s
}

func waitOutput(t *testing.T, s *Session, needle string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); {
		if gap := s.ResumeSince(0); gap != nil && strings.Contains(gap.Data, needle) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("missing %q", needle)
}

func TestWorkerRequiresVerifiedSuccessorBeforeHandoff(t *testing.T) {
	dir := t.TempDir()
	next, lock := electFixture(t, dir)
	path := filepath.Join(dir, "prior")
	if err := os.WriteFile(path, []byte("prior image"), 0600); err != nil {
		t.Fatal(err)
	}
	a, err := NewWorkers(dir, path, "prior", lock)
	if err != nil {
		t.Fatal(err)
	}
	a.exe = next.exe
	if ok, err := a.PrepareSuccessor("", ""); ok || err != nil {
		t.Fatal("unverified replacement", err)
	}
	if ok, err := a.PrepareSuccessor(next.build.Version, a.build.Digest); ok || !errors.Is(err, errFence) {
		t.Fatal("substituted binary", err)
	}
	if ok, err := a.PrepareSuccessor("wrong-version", next.build.Digest); ok || err != nil {
		t.Fatal("mismatched version", err)
	}
	if ok, err := a.PrepareSuccessor(next.build.Version, next.build.Digest); !ok || err != nil {
		t.Fatal("verified successor refused", err)
	}
	if a.SameImage() || a.target != next.build {
		t.Fatal("successor changed the running identity")
	}
	if _, err := a.Start(StartOptions{ID: "unexpected", Cwd: dir}); !errors.Is(err, errFence) {
		t.Fatal("started via replacement path", err)
	}
	a.exe = path
	if err := a.Commit(nil); !errors.Is(err, errFence) {
		t.Fatal("target changed after preflight", err)
	}
}

func TestWorkerSealRejectsStaleInputAndStopCancelsPendingGrant(t *testing.T) {
	dir := t.TempDir()
	a, _ := electFixture(t, dir)
	if _, err := daemon.AcquirePIDLock(dir, daemon.PIDLockInfo{PID: os.Getpid()}); !errors.Is(err, daemon.ErrPIDLockHeld) {
		t.Fatal("duplicate election", err)
	}
	b, _ := electFixture(t, t.TempDir())
	original := startFixture(t, a, "same")
	sibling := startFixture(t, a, "sibling")
	independent := startFixture(t, b, "same")
	birth := proc.CaptureProcessIdentity(original.Pid())
	if birth == "" {
		t.Fatal("no original identity")
	}
	t.Log("original", original.Pid(), birth, "sibling", sibling.Pid(), "independent", independent.Pid())
	if err := a.Seal(original); err != nil {
		t.Fatal(err)
	}
	if original.WriteInput([]byte("late")) == nil || original.Resize(10, 40) == nil {
		t.Fatal("sealed session accepted a mutation")
	}
	if err := a.Commit([]*Session{original}); err != nil {
		t.Fatal(err)
	}
	if original.WriteInput([]byte("stale")) == nil {
		t.Fatal("old epoch accepted input")
	}
	if err := a.Abort(); err != nil {
		t.Fatal(err)
	}
	if proc.ProcessStillMatches(original.Pid(), birth) {
		t.Fatalf("cancel left %d alive, current birth %q", original.Pid(), proc.CaptureProcessIdentity(original.Pid()))
	}
	for _, s := range []*Session{sibling, independent} {
		if err := s.WriteInput([]byte("still-here")); err != nil {
			t.Fatal(err)
		}
		waitOutput(t, s, "still-here")
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWorkerOwnerLossReapsWithoutAdoption(t *testing.T) {
	dir := t.TempDir()
	a, lock := electFixture(t, dir)
	s := startFixture(t, a, "lost")
	birth := proc.CaptureProcessIdentity(s.Pid())
	daemon.RemovePID(dir, lock)
	b, _ := electFixture(t, dir)
	if s.WriteInput([]byte("late")) == nil {
		t.Fatal("former owner retained authority")
	}
	select {
	case <-s.Exited():
	case <-time.After(10 * time.Second):
		t.Fatal("worker failed to fence")
	}
	tabs := []PersistedTerminalSession{{ID: s.ID, Cwd: s.Cwd, WorkspaceID: s.WorkspaceID}}
	if len(b.Recover(tabs, "", nil)) != 0 || birth == "" || proc.ProcessStillMatches(s.Pid(), birth) {
		t.Fatal("crash adopted or left process alive")
	}
}

func TestWorkerHandoffExpiresWithoutRelaunch(t *testing.T) {
	dir := t.TempDir()
	a, lock := electFixture(t, dir)
	s := startFixture(t, a, "no-relaunch")
	birth := proc.CaptureProcessIdentity(s.Pid())
	if err := a.Seal(s); err != nil {
		t.Fatal(err)
	}
	if err := a.Commit([]*Session{s}); err != nil {
		t.Fatal(err)
	}
	daemon.RemovePID(dir, lock)
	if birth == "" || !proc.ProcessStillMatches(s.Pid(), birth) {
		t.Fatal("process did not survive transfer")
	}
	for end := time.Now().Add(40 * time.Second); proc.ProcessStillMatches(s.Pid(), birth); {
		if time.Now().After(end) {
			t.Fatal("unclaimed transfer retained a tree")
		}
		time.Sleep(50 * time.Millisecond)
	}
	b, _ := electFixture(t, dir)
	tabs := []PersistedTerminalSession{{ID: s.ID, Cwd: s.Cwd, WorkspaceID: s.WorkspaceID}}
	if len(b.Recover(tabs, "", nil)) != 0 {
		t.Fatal("expired grant restored a process")
	}
	entries, err := os.ReadDir(filepath.Join(dir, "terminal-workers"))
	if err != nil || len(entries) != 0 {
		t.Fatal("spent record retained", err)
	}
}

func TestWorkerRejectsClaimWhilePredecessorLives(t *testing.T) {
	dir := t.TempDir()
	a, lock := electFixture(t, dir)
	s := startFixture(t, a, "early")
	if err := a.Seal(s); err != nil {
		t.Fatal(err)
	}
	if err := a.Commit([]*Session{s}); err != nil {
		t.Fatal(err)
	}
	daemon.RemovePID(dir, lock)
	b, _ := electFixture(t, dir)
	tabs := []PersistedTerminalSession{{ID: s.ID, Cwd: s.Cwd, WorkspaceID: s.WorkspaceID}}
	if len(b.Recover(tabs, "", nil)) != 0 || b.CleanupPending(s.ID) {
		t.Fatal("accepted early handoff or failed to cancel")
	}
}

// A single worker notification can cover both sides of a client's snapshot.
// Keep the publication boundaries so the client drops exactly the covered prefix.
func TestWorkerBatchKeepsResumeBoundary(t *testing.T) {
	b := NewBacklog(32)
	b.Append(1, "old")
	b.Append(2, "covered")
	b.Append(3, "new")
	got := b.chunksSince(1)
	if len(got) != 2 || string(got[0]) != "covered" || string(got[1]) != "new" {
		t.Fatal(got)
	}
	b.Append(4, strings.Repeat("x", 32))
	if b.chunksSince(1) != nil {
		t.Fatal("lost overflow marker")
	}
}

func TestWorkerOutputEvictionResetsScreenAndKeepsInput(t *testing.T) {
	a, _ := electFixture(t, t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	s, err := a.Start(StartOptions{ID: "overflow", Cwd: a.dir, Rows: 12, Cols: 72, Command: node, Args: []string{"-e",
		"process.stdin.setRawMode(true); process.stdin.on('data',b=>process.stdout.write(b)); process.stdout.write(('0123456789abcdef'.repeat(4)+'\\r\\n').repeat(18000)+'LAST-LINE\\r\\n')"}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for end := time.Now().Add(25 * time.Second); ; {
		if strings.Contains(strings.Join(s.CaptureRows(true), ""), "LAST-LINE") {
			break
		}
		if time.Now().After(end) {
			t.Fatal("missing final line")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if s.ResumeSince(0) != nil {
		t.Fatal("resume crossed eviction")
	}
	frame, rev := s.SnapshotFrame(7, 5)
	if len(frame) == 0 || Opcode(frame[0]) != OpcodeSnapshot || rev == 0 {
		t.Fatal("no reset", rev)
	}
	t.Log("reset revision", rev, "snapshot bytes", len(frame))
	if err := s.WriteInput([]byte("fresh")); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); {
		if delta := s.ResumeSince(rev); delta != nil && strings.Contains(delta.Data, "fresh") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("no fresh input after eviction")
}

// Drop the worker proof before activation. A retry with the original claim
// may finish the handshake. A different claim cannot consume its reservation.
func TestWorkerLostReplyPinsOneClaimAndRejectsStaleGrant(t *testing.T) {
	a, _ := electFixture(t, t.TempDir())
	id := identity{Home: a.dir, Cwd: a.dir, Host: a.host, Principal: a.user, ID: "lost-ack", Nonce: rand.Text(), PID: a.owner.PID, Birth: a.owner.Birth}
	g := grant{Session: id, Previous: a.owner, Origin: a.build, Target: a.build, Epoch: 1, Secret: rand.Text(), Cleanup: rand.Text()}
	ln, err := workerListen(id)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	info, err := os.Stat(a.dir)
	if err != nil {
		t.Fatal(err)
	}
	w := worker{grant: g, home: info, cwd: info, listener: ln}
	accepted := make(chan proof, 1)
	go func() {
		c, p, err := w.accept()
		if err == nil {
			c.Close()
		}
		accepted <- p
	}()
	dial := func() net.Conn {
		t.Helper()
		c, err := workerDial(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		c.SetDeadline(time.Now().Add(5 * time.Second))
		return c
	}
	p := proof{Owner: a.owner, Epoch: 1, Build: a.build, Claim: rand.Text(), Action: "claim", Challenge: rand.Text()}
	c := dial()
	var challenge string
	if err = receive(c, &challenge, maxControl); err != nil {
		t.Fatal(err)
	}
	p.MAC = g.sign(p, challenge, "daemon")
	if err = send(c, p, maxControl); err != nil {
		t.Fatal(err)
	}
	var ignored []byte
	if err = receive(c, &ignored, maxControl); err != nil {
		t.Fatal(err)
	}
	c.Close()
	for _, mutate := range []func(*proof){
		func(p *proof) { p.Claim = rand.Text() },
		func(p *proof) { p.Epoch++ },
		func(p *proof) { p.Build.Protocol = "incompatible" },
		func(p *proof) { p.Build.Digest = "wrong image" },
		func(p *proof) { p.Build.Version = "wrong version" },
		func(p *proof) { p.Owner.Started = "obsolete" },
	} {
		q := p
		mutate(&q)
		c = dial()
		err = g.authenticate(c, q)
		c.Close()
		if err == nil {
			t.Fatal("admitted conflicting proof")
		}
	}
	c = dial()
	defer c.Close()
	if err = g.authenticate(c, p); err != nil {
		t.Fatal(err)
	}
	if q := <-accepted; q.Claim != p.Claim || q.Owner != a.owner {
		t.Fatal("lost the original claim")
	}
}
