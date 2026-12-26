package server

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

func bundledSkillsForTest(t *testing.T) string {
	t.Helper()
	lease := newBundledSkillsStore(bundledSkillsFS, t.TempDir()).acquire()
	t.Cleanup(func() {
		if err := lease.close(); err != nil {
			t.Error(err)
		}
	})
	dir, err := lease.dir()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestBundledSkillsDirectoryStaysReadableUntilLastLeaseCloses(t *testing.T) {
	store := newBundledSkillsStore(bundledSkillsFS, t.TempDir())
	first := store.acquire()
	defer first.close()
	second := store.acquire()
	defer second.close()

	dir, err := first.dir()
	if err != nil {
		t.Fatal(err)
	}
	otherDir, err := second.dir()
	if err != nil {
		t.Fatal(err)
	}
	if dir != otherDir {
		t.Fatalf("leases point at different directories: %q and %q", dir, otherDir)
	}
	if got := listBundledSkills(dir); len(got) == 0 {
		t.Fatal("extracted bundled skills directory has no skills")
	}
	if data, err := os.ReadFile(filepath.Join(dir, "byspace", "SKILL.md")); err != nil || len(data) == 0 {
		t.Fatalf("embedded skill is unreadable while leased: %v", err)
	}

	if err := first.close(); err != nil {
		t.Fatal(err)
	}
	if _, err := first.dir(); err == nil {
		t.Error("closed lease still grants access to another owner's directory")
	}
	if data, err := os.ReadFile(filepath.Join(dir, "byspace", "SKILL.md")); err != nil || len(data) == 0 {
		t.Fatalf("closing one lease affected another: %v", err)
	}
	if err := first.close(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(otherDir, "byspace", "SKILL.md")); err != nil || len(data) == 0 {
		t.Fatalf("repeated close affected another instance: %v", err)
	}

	if err := second.close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("final close left embedded skills directory behind: %v", err)
	}
	if err := second.close(); err != nil {
		t.Fatal(err)
	}
	if recreated, err := second.dir(); err == nil || recreated != "" {
		t.Fatalf("closed lease recreated an unowned skills directory: %q, %v", recreated, err)
	}
}

func TestBundledSkillsExtractionFailureRemovesPartialDirectory(t *testing.T) {
	root := t.TempDir()
	fsys := failingSkillsFS{
		FS: fstest.MapFS{
			"skills/a/SKILL.md": {Data: []byte("first")},
			"skills/b/SKILL.md": {Data: []byte("second")},
		},
		failPath: "skills/b/SKILL.md",
	}
	store := newBundledSkillsStore(fsys, root)
	lease := store.acquire()
	defer lease.close()

	if _, err := lease.dir(); err == nil || !errors.Is(err, errInjectedSkillsRead) {
		t.Fatalf("expected injected extraction failure, got %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("failed extraction left temporary entries behind: %v", entries)
	}
	if err := lease.close(); err != nil {
		t.Fatal(err)
	}
}

type failingSkillsFS struct {
	fs.FS
	failPath string
}

var errInjectedSkillsRead = errors.New("injected skills read failure")

func (f failingSkillsFS) ReadDir(name string) ([]fs.DirEntry, error) {
	return fs.ReadDir(f.FS, name)
}

func (f failingSkillsFS) ReadFile(name string) ([]byte, error) {
	if name == f.failPath {
		return nil, errInjectedSkillsRead
	}
	return fs.ReadFile(f.FS, name)
}

type barrierSkillsFS struct {
	fs.FS
	blockPath string
	once      sync.Once
	started   chan struct{}
	release   <-chan struct{}
}

func (f *barrierSkillsFS) ReadDir(name string) ([]fs.DirEntry, error) {
	return fs.ReadDir(f.FS, name)
}

func (f *barrierSkillsFS) ReadFile(name string) ([]byte, error) {
	if name == f.blockPath {
		f.once.Do(func() { close(f.started) })
		<-f.release
	}
	return fs.ReadFile(f.FS, name)
}

func TestServerCloseDrainsAcceptedSkillsCommandsBeforeReleasingEmbeddedSkills(t *testing.T) {
	sandboxUserHome(t)
	isolateBundledSkillsSource(t)
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseExtraction := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseExtraction()
	store := newBundledSkillsStore(&barrierSkillsFS{
		FS:        bundledSkillsFS,
		blockPath: "skills/byspace/SKILL.md",
		started:   started,
		release:   release,
	}, t.TempDir())
	removed := make(chan string, 1)
	store.removeAll = func(path string) error {
		removed <- path
		return os.RemoveAll(path)
	}
	useDefaultBundledSkillsStore(t, store)

	transport := newBlockingUsageTransport(nil)
	srv, wsURL := newInboundTestServer(t, transport)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	ws := dialOpenSession(t, ctx, wsURL, "skills-close")
	for _, id := range []string{"first", "second"} {
		sendSessionFrame(t, ctx, ws, map[string]any{
			"type": "agent.skills.get_status.request", "requestId": id,
		})
	}
	// The first extraction can start before the reader sees the second frame.
	// Dispatch of a later RPC proves both Skills requests have been admitted.
	sendSessionFrame(t, ctx, ws, slowUsageRequest("ordinary"))
	awaitTransportSignal(t, transport.started, 1, "ordinary RPC after both Skills requests")
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("accepted skills command did not start extraction")
	}

	closed := make(chan error, 1)
	go func() { closed <- srv.Close() }()
	awaitTransportSignal(t, transport.canceled, 1, "shutdown cancels ordinary RPCs")
	select {
	case path := <-removed:
		t.Fatalf("Close removed embedded skills directory %s before draining accepted skills commands", path)
	case err := <-closed:
		t.Fatalf("Close returned before draining accepted skills commands: %v", err)
	default:
	}

	releaseExtraction()
	for _, id := range []string{"first", "second"} {
		kind, resp := readSessionResponseForTestRequest(t, ctx, ws, id)
		if kind != "agent.skills.get_status.response" || resp["error"] != nil {
			t.Fatalf("accepted skills command %q failed while Close waited: %s %+v", id, kind, resp)
		}
		if available, _ := resp["available"].([]any); len(available) == 0 {
			t.Fatalf("accepted skills command %q saw no bundled skills", id)
		}
	}
	if err := <-closed; err != nil {
		t.Fatalf("Close: %v", err)
	}
	path := <-removed
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("embedded skills directory %s still exists after Close: %v", path, err)
	}
	if _, err := srv.resolveSkillsSourceDir(); err == nil || !strings.Contains(err.Error(), "shutting down") {
		t.Fatalf("skills source after Close returned an unexpected result: %v", err)
	}
}
