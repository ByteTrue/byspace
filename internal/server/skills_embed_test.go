package server

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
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

	transport := newBlockingUsageTransport(nil)
	srv, wsURL := newSkillsInboundServer(t, store, transport)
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

func newSkillsInboundServer(t *testing.T, store *bundledSkillsStore, transport http.RoundTripper) (*Server, string) {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, err := New(isolatedServerOptions(t, Options{
		HomeDir:                   t.TempDir(),
		Version:                   "test",
		SkipProviderCatalogWarmup: true,
		UsageTransport:            transport,
		BundledSkillsStore:        store,
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	config := map[string]any{"usageIntegrations": map[string]any{"work-key": externalUsageEntry(t, "key")}}
	if _, err := srv.store.SaveDaemonConfigChecked(config); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return srv, "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
}

func TestSkillsServersIsolateBundledExtractionFailureRecoveryAndRelease(t *testing.T) {
	sandboxUserHome(t)
	isolateBundledSkillsSource(t)

	failingStore, failingFS, failingTemp := newSwitchableBundledSkillsStore(t, "skills/byspace/SKILL.md")
	failingSrv, failingCtx, failingWS := newSkillsRPCServer(t, failingStore)

	healthyFS := &switchableSkillsFS{FS: bundledSkillsFS, failPath: "skills/byspace/SKILL.md"}
	healthyTemp := t.TempDir()
	healthyStore := newBundledSkillsStore(healthyFS, healthyTemp)
	healthySrv, healthyCtx, healthyWS := newSkillsRPCServer(t, healthyStore)

	expectStatusSuccess := func(ctx context.Context, ws *websocket.Conn, requestID string) {
		t.Helper()
		sendSessionFrame(t, ctx, ws, map[string]any{
			"type": "agent.skills.get_status.request", "requestId": requestID,
		})
		kind, resp := readSessionResponseForTestRequest(t, ctx, ws, requestID)
		if kind != "agent.skills.get_status.response" || resp["error"] != nil {
			t.Fatalf("get_status %q = %s %+v", requestID, kind, resp)
		}
		if available, _ := resp["available"].([]any); len(available) == 0 {
			t.Fatalf("get_status %q returned no bundled skills", requestID)
		}
	}
	expectStatusFailure := func(ctx context.Context, ws *websocket.Conn, requestID string) {
		t.Helper()
		sendSessionFrame(t, ctx, ws, map[string]any{
			"type": "agent.skills.get_status.request", "requestId": requestID,
		})
		kind, resp := readSessionResponseForTestRequest(t, ctx, ws, requestID)
		if kind != "rpc_error" || resp["code"] != "skills_unavailable" || resp["requestType"] != "agent.skills.get_status.request" {
			t.Fatalf("get_status %q = %s %+v, want a skills_unavailable rpc_error", requestID, kind, resp)
		}
		message, _ := resp["error"].(string)
		if !strings.Contains(message, errInjectedSkillsRead.Error()) || !strings.Contains(message, "retry") {
			t.Fatalf("get_status %q error = %q, want the injected failure and retry advice", requestID, message)
		}
	}

	expectStatusSuccess(healthyCtx, healthyWS, "healthy-first")
	healthyEntries, err := os.ReadDir(healthyTemp)
	if err != nil {
		t.Fatal(err)
	}
	if len(healthyEntries) != 1 {
		t.Fatalf("healthy extraction entries = %v, want one", healthyEntries)
	}
	healthyDir := filepath.Join(healthyTemp, healthyEntries[0].Name())

	expectStatusFailure(failingCtx, failingWS, "failing-first")
	failingEntries, err := os.ReadDir(failingTemp)
	if err != nil {
		t.Fatal(err)
	}
	if len(failingEntries) != 0 {
		t.Fatalf("failed extraction left temporary entries behind: %v", failingEntries)
	}
	if data, err := os.ReadFile(filepath.Join(healthyDir, "byspace", "SKILL.md")); err != nil || len(data) == 0 {
		t.Fatalf("failing server disturbed the healthy extraction: %v", err)
	}
	expectStatusSuccess(healthyCtx, healthyWS, "healthy-while-failing")

	failingFS.fail.Store(false)
	expectStatusSuccess(failingCtx, failingWS, "failing-recovered")
	failingEntries, err = os.ReadDir(failingTemp)
	if err != nil {
		t.Fatal(err)
	}
	if len(failingEntries) != 1 {
		t.Fatalf("recovered extraction entries = %v, want one", failingEntries)
	}
	failingDir := filepath.Join(failingTemp, failingEntries[0].Name())
	if failingDir == healthyDir {
		t.Fatalf("isolated servers shared extraction directory %s", healthyDir)
	}
	if data, err := os.ReadFile(filepath.Join(failingDir, "byspace", "SKILL.md")); err != nil || len(data) == 0 {
		t.Fatalf("recovered extraction is unreadable: %v", err)
	}
	expectStatusSuccess(healthyCtx, healthyWS, "healthy-after-recovery")

	if err := failingSrv.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(failingDir); !os.IsNotExist(err) {
		t.Fatalf("closing the failing server left its extraction directory: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(healthyDir, "byspace", "SKILL.md")); err != nil || len(data) == 0 {
		t.Fatalf("closing the failing server released the healthy extraction: %v", err)
	}
	expectStatusSuccess(healthyCtx, healthyWS, "healthy-after-failing-close")

	if err := healthySrv.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(healthyDir); !os.IsNotExist(err) {
		t.Fatalf("closing the healthy server left its extraction directory: %v", err)
	}
}

func TestDefaultSkillsServersShareExtractionUntilLastClose(t *testing.T) {
	sandboxUserHome(t)
	isolateBundledSkillsSource(t)
	tempRoot := t.TempDir()
	t.Setenv("TMPDIR", tempRoot)
	t.Setenv("TMP", tempRoot)
	t.Setenv("TEMP", tempRoot)

	first := newSkillsServer(t, nil)
	second := newSkillsServer(t, nil)
	firstDir, err := first.resolveSkillsSourceDir()
	if err != nil {
		t.Fatal(err)
	}
	secondDir, err := second.resolveSkillsSourceDir()
	if err != nil {
		t.Fatal(err)
	}
	if firstDir != secondDir {
		t.Fatalf("default servers leased different bundled skills directories: %q and %q", firstDir, secondDir)
	}
	if data, err := os.ReadFile(filepath.Join(secondDir, "byspace", "SKILL.md")); err != nil || len(data) == 0 {
		t.Fatalf("shared bundled skills are unreadable: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(secondDir, "byspace", "SKILL.md")); err != nil || len(data) == 0 {
		t.Fatalf("closing the first default server released the shared extraction: %v", err)
	}
	afterClose, err := second.resolveSkillsSourceDir()
	if err != nil || afterClose != secondDir {
		t.Fatalf("second default server after first close = %q, %v; want %q", afterClose, err, secondDir)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(firstDir); !os.IsNotExist(err) {
		t.Fatalf("last default server close left shared extraction behind: %v", err)
	}
}
