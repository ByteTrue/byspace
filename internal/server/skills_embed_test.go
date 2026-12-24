package server

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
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

func TestServerCloseDrainsAcceptedSkillsCommandsBeforeReleasingEmbeddedSkills(t *testing.T) {
	store := newBundledSkillsStore(bundledSkillsFS, t.TempDir())
	removed := make(chan string, 1)
	store.removeAll = func(path string) error {
		removed <- path
		return os.RemoveAll(path)
	}
	srv, err := New(isolatedServerOptions(t, Options{
		HomeDir:                   filepath.Join(t.TempDir(), "home"),
		Version:                   "test",
		SkipProviderCatalogWarmup: true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	waitForProviderCatalogIdle(srv)
	srv.embeddedSkillsMu.Lock()
	srv.embeddedSkills = store.acquire()
	srv.embeddedSkillsMu.Unlock()
	dir, err := srv.embeddedSkills.dir()
	if err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseJob := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseJob()
	jobErr := make(chan error, 1)
	if !srv.skillsQueue.enqueue(func() {
		close(started)
		<-release
		_, err := os.ReadFile(filepath.Join(dir, "byspace", "SKILL.md"))
		jobErr <- err
	}) {
		t.Fatal("skills queue rejected the test command before Close")
	}

	closed := make(chan error, 1)
	go func() { closed <- srv.Close() }()
	<-started
	select {
	case path := <-removed:
		t.Fatalf("Close removed embedded skills directory %s before draining the accepted skills command", path)
	case err := <-closed:
		t.Fatalf("Close returned before draining the accepted skills command: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	releaseJob()
	if err := <-jobErr; err != nil {
		t.Fatalf("accepted skills command could not read embedded skills while Close waited: %v", err)
	}
	if err := <-closed; err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("embedded skills directory %s still exists after Close: %v", dir, err)
	}
}
