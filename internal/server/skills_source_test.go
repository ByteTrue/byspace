package server

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/coder/websocket"
)

func isolateBundledSkillsSource(t *testing.T) {
	t.Helper()
	t.Setenv("BYSPACE_SKILLS_DIR", "")
	t.Chdir(t.TempDir())
}

func useDefaultBundledSkillsStore(t *testing.T, store *bundledSkillsStore) {
	t.Helper()
	previous := defaultBundledSkills
	defaultBundledSkills = store
	t.Cleanup(func() { defaultBundledSkills = previous })
}

type switchableSkillsFS struct {
	fs.FS
	failPath string
	fail     atomic.Bool
}

func (f *switchableSkillsFS) ReadDir(name string) ([]fs.DirEntry, error) {
	return fs.ReadDir(f.FS, name)
}

func (f *switchableSkillsFS) ReadFile(name string) ([]byte, error) {
	if name == f.failPath && f.fail.Load() {
		return nil, errInjectedSkillsRead
	}
	return fs.ReadFile(f.FS, name)
}

func newSwitchableBundledSkillsStore(t *testing.T, failPath string) (*bundledSkillsStore, *switchableSkillsFS, string) {
	t.Helper()
	fsys := &switchableSkillsFS{FS: bundledSkillsFS, failPath: failPath}
	fsys.fail.Store(true)
	tempRoot := t.TempDir()
	store := newBundledSkillsStore(fsys, tempRoot)
	useDefaultBundledSkillsStore(t, store)
	return store, fsys, tempRoot
}

func newSkillsServer(t *testing.T) *Server {
	t.Helper()
	srv, err := New(isolatedServerOptions(t, Options{
		HomeDir:                   filepath.Join(t.TempDir(), "home"),
		Version:                   "test",
		SkipProviderCatalogWarmup: true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func newSkillsRPCServer(t *testing.T) (*Server, context.Context, *websocket.Conn) {
	t.Helper()
	srv := newSkillsServer(t)
	ctx, ws := dialNamedConnection(t, srv, "skills-source")
	return srv, ctx, ws
}

func TestSkillsGetStatusReportsExtractionFailureAndRecovers(t *testing.T) {
	sandboxUserHome(t)
	isolateBundledSkillsSource(t)
	_, fsys, tempRoot := newSwitchableBundledSkillsStore(t, "skills/byspace/SKILL.md")
	_, ctx, ws := newSkillsRPCServer(t)

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "agent.skills.get_status.request", "requestId": "status-failed",
	})
	kind, resp := readSessionResponseForTestRequest(t, ctx, ws, "status-failed")
	if kind != "rpc_error" || resp["code"] != "skills_unavailable" || resp["requestType"] != "agent.skills.get_status.request" {
		t.Fatalf("failed get_status response = %s %+v", kind, resp)
	}
	message, _ := resp["error"].(string)
	if !strings.Contains(message, errInjectedSkillsRead.Error()) || !strings.Contains(message, "retry") {
		t.Fatalf("expected an actionable extraction error, got %q", message)
	}
	entries, err := os.ReadDir(tempRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("failed extraction left temporary entries behind: %v", entries)
	}

	fsys.fail.Store(false)
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "agent.skills.get_status.request", "requestId": "status-recovered",
	})
	kind, resp = readSessionResponseForTestRequest(t, ctx, ws, "status-recovered")
	if kind != "agent.skills.get_status.response" || resp["error"] != nil {
		t.Fatalf("recovered get_status response = %s %+v", kind, resp)
	}
	available, _ := resp["available"].([]any)
	if len(available) == 0 {
		t.Fatal("recovered get_status returned no bundled skills")
	}
}

func TestSkillsGetStatusReportsTemporaryDirectoryFailureAndRecovers(t *testing.T) {
	sandboxUserHome(t)
	isolateBundledSkillsSource(t)
	store := newBundledSkillsStore(bundledSkillsFS, "")
	useDefaultBundledSkillsStore(t, store)
	_, ctx, ws := newSkillsRPCServer(t)

	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, []byte("blocker"), 0o600); err != nil {
		t.Fatal(err)
	}
	blockedTemp := filepath.Join(blocker, "temp")
	t.Setenv("TMPDIR", blockedTemp)
	t.Setenv("TMP", blockedTemp)
	t.Setenv("TEMP", blockedTemp)
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "agent.skills.get_status.request", "requestId": "temp-failed",
	})
	kind, resp := readSessionResponseForTestRequest(t, ctx, ws, "temp-failed")
	if kind != "rpc_error" || resp["code"] != "skills_unavailable" || resp["requestType"] != "agent.skills.get_status.request" {
		t.Fatalf("failed get_status response = %s %+v", kind, resp)
	}
	message, _ := resp["error"].(string)
	if message == "" || !strings.Contains(message, "retry") {
		t.Fatalf("expected an actionable temporary directory error, got %q", message)
	}

	validTemp := t.TempDir()
	t.Setenv("TMPDIR", validTemp)
	t.Setenv("TMP", validTemp)
	t.Setenv("TEMP", validTemp)
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "agent.skills.get_status.request", "requestId": "temp-recovered",
	})
	kind, resp = readSessionResponseForTestRequest(t, ctx, ws, "temp-recovered")
	if kind != "agent.skills.get_status.response" || resp["error"] != nil {
		t.Fatalf("recovered get_status response = %s %+v", kind, resp)
	}
	available, _ := resp["available"].([]any)
	if len(available) == 0 {
		t.Fatal("recovered get_status returned no bundled skills")
	}
	extracted, err := os.ReadDir(validTemp)
	if err != nil {
		t.Fatal(err)
	}
	if len(extracted) == 0 {
		t.Fatal("recovered extraction did not use the available temporary directory")
	}
}

func TestAutoUpdateInstalledSkillsStopsOnExtractionFailureAndRecovers(t *testing.T) {
	userHome := sandboxUserHome(t)
	isolateBundledSkillsSource(t)
	_, fsys, _ := newSwitchableBundledSkillsStore(t, "skills/byspace/SKILL.md")
	srv := newSkillsServer(t)
	if _, err := srv.Store().SaveDaemonConfigChecked(map[string]any{
		"skillsSelection": map[string]any{"mode": "all"},
	}); err != nil {
		t.Fatal(err)
	}

	srv.AutoUpdateInstalledSkills()
	for _, home := range skillHomes(userHome) {
		if _, err := os.Lstat(home.Dir); !os.IsNotExist(err) {
			t.Fatalf("failed auto-update created skill home %s: %v", home.Dir, err)
		}
	}

	fsys.fail.Store(false)
	srv.AutoUpdateInstalledSkills()
	for _, home := range skillHomes(userHome) {
		if _, err := os.Stat(filepath.Join(home.Dir, "byspace", "SKILL.md")); err != nil {
			t.Fatalf("recovered auto-update did not install into %s: %v", home.Dir, err)
		}
	}
}

func TestSkillsSaveSelectionStopsOnExtractionFailureAndRecovers(t *testing.T) {
	userHome := sandboxUserHome(t)
	isolateBundledSkillsSource(t)
	_, fsys, _ := newSwitchableBundledSkillsStore(t, "skills/byspace/SKILL.md")
	srv, ctx, ws := newSkillsRPCServer(t)

	if _, err := srv.Store().SaveDaemonConfigChecked(map[string]any{
		"skillsSelection": map[string]any{"mode": "custom", "skills": []any{}},
		"skillTargets":    []any{"agents"},
	}); err != nil {
		t.Fatal(err)
	}
	before := srv.Store().LoadDaemonConfig()

	request := map[string]any{
		"type": "agent.skills.save_selection.request", "requestId": "save-failed",
		"selection": map[string]any{"mode": "all"},
		"targets":   []any{"agents", "claude"},
	}
	sendSessionFrame(t, ctx, ws, request)
	kind, resp := readSessionResponseForTestRequest(t, ctx, ws, "save-failed")
	if kind != "rpc_error" || resp["code"] != "skills_save_failed" || resp["requestType"] != "agent.skills.save_selection.request" {
		t.Fatalf("failed save response = %s %+v", kind, resp)
	}
	message, _ := resp["error"].(string)
	if !strings.Contains(message, errInjectedSkillsRead.Error()) || !strings.Contains(message, "retry") {
		t.Fatalf("expected an actionable save error, got %q", message)
	}
	for _, home := range skillHomes(userHome) {
		if _, err := os.Lstat(home.Dir); !os.IsNotExist(err) {
			t.Fatalf("failed save created skill home %s: %v", home.Dir, err)
		}
	}
	after := srv.Store().LoadDaemonConfig()
	if !reflect.DeepEqual(after["skillsSelection"], before["skillsSelection"]) || !reflect.DeepEqual(after["skillTargets"], before["skillTargets"]) {
		t.Fatalf("failed save changed persisted selection: before=%+v after=%+v", before, after)
	}

	fsys.fail.Store(false)
	request["requestId"] = "save-recovered"
	sendSessionFrame(t, ctx, ws, request)
	kind, resp = readSessionResponseForTestRequest(t, ctx, ws, "save-recovered")
	if kind != "agent.skills.save_selection.response" || resp["selectionSaved"] != true || resp["confirmationRequired"] != nil {
		t.Fatalf("recovered save response = %s %+v", kind, resp)
	}
	for _, home := range skillHomes(userHome) {
		if _, err := os.Stat(filepath.Join(home.Dir, "byspace", "SKILL.md")); err != nil {
			t.Fatalf("recovered save did not install into %s: %v", home.Dir, err)
		}
	}
	after = srv.Store().LoadDaemonConfig()
	selection, _ := after["skillsSelection"].(map[string]any)
	if selection["mode"] != "all" {
		t.Fatalf("recovered save did not persist selection: %+v", after)
	}
}

func TestSkillsReconcileStopsOnExtractionFailureAndRecovers(t *testing.T) {
	userHome := sandboxUserHome(t)
	isolateBundledSkillsSource(t)
	_, fsys, _ := newSwitchableBundledSkillsStore(t, "skills/byspace/SKILL.md")
	srv, ctx, ws := newSkillsRPCServer(t)
	if _, err := srv.Store().SaveDaemonConfigChecked(map[string]any{
		"skillsSelection": map[string]any{"mode": "custom", "skills": []any{"byspace"}},
	}); err != nil {
		t.Fatal(err)
	}

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "agent.skills.reconcile.request", "requestId": "reconcile-failed",
	})
	kind, resp := readSessionResponseForTestRequest(t, ctx, ws, "reconcile-failed")
	if kind != "rpc_error" || resp["code"] != "skills_unavailable" || resp["requestType"] != "agent.skills.reconcile.request" {
		t.Fatalf("failed reconcile response = %s %+v", kind, resp)
	}
	message, _ := resp["error"].(string)
	if !strings.Contains(message, errInjectedSkillsRead.Error()) || !strings.Contains(message, "retry") {
		t.Fatalf("expected an actionable reconcile error, got %q", message)
	}
	for _, home := range skillHomes(userHome) {
		if _, err := os.Lstat(home.Dir); !os.IsNotExist(err) {
			t.Fatalf("failed reconcile created skill home %s: %v", home.Dir, err)
		}
	}

	fsys.fail.Store(false)
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "agent.skills.reconcile.request", "requestId": "reconcile-recovered",
	})
	kind, resp = readSessionResponseForTestRequest(t, ctx, ws, "reconcile-recovered")
	if kind != "agent.skills.reconcile.response" || resp["error"] != nil {
		t.Fatalf("recovered reconcile response = %s %+v", kind, resp)
	}
	installed, _ := resp["installed"].([]any)
	if len(installed) == 0 {
		t.Fatal("recovered reconcile installed nothing")
	}
	for _, home := range skillHomes(userHome) {
		if _, err := os.Stat(filepath.Join(home.Dir, "byspace", "SKILL.md")); err != nil {
			t.Fatalf("recovered reconcile did not install into %s: %v", home.Dir, err)
		}
	}
}

func TestSkillsUninstallStopsOnExtractionFailureAndRecovers(t *testing.T) {
	userHome := sandboxUserHome(t)
	isolateBundledSkillsSource(t)
	source := bundledSkillsForTest(t)
	if err := applySkillsStatus(source, userHome, getSkillsStatus(source, userHome, map[string]any{"mode": "all"}, SkillTargetIDs)); err != nil {
		t.Fatal(err)
	}
	_, fsys, _ := newSwitchableBundledSkillsStore(t, "skills/byspace/SKILL.md")
	srv, ctx, ws := newSkillsRPCServer(t)
	if _, err := srv.Store().SaveDaemonConfigChecked(map[string]any{
		"skillsSelection": map[string]any{"mode": "all"},
	}); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(userHome, ".agents", "skills", "byspace", "SKILL.md")
	original, err := os.ReadFile(entry)
	if err != nil {
		t.Fatal(err)
	}

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "agent.skills.uninstall.request", "requestId": "uninstall-failed",
	})
	kind, resp := readSessionResponseForTestRequest(t, ctx, ws, "uninstall-failed")
	if kind != "rpc_error" || resp["code"] != "skills_unavailable" || resp["requestType"] != "agent.skills.uninstall.request" {
		t.Fatalf("failed uninstall response = %s %+v", kind, resp)
	}
	message, _ := resp["error"].(string)
	if !strings.Contains(message, errInjectedSkillsRead.Error()) || !strings.Contains(message, "retry") {
		t.Fatalf("expected an actionable uninstall error, got %q", message)
	}
	if got, err := os.ReadFile(entry); err != nil || string(got) != string(original) {
		t.Fatalf("failed uninstall changed installed skill: %v", err)
	}
	selection, _ := srv.Store().LoadDaemonConfig()["skillsSelection"].(map[string]any)
	if selection["mode"] != "all" {
		t.Fatalf("failed uninstall changed persisted selection: %+v", selection)
	}

	fsys.fail.Store(false)
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "agent.skills.uninstall.request", "requestId": "uninstall-recovered",
	})
	kind, resp = readSessionResponseForTestRequest(t, ctx, ws, "uninstall-recovered")
	if kind != "agent.skills.uninstall.response" || resp["error"] != nil {
		t.Fatalf("recovered uninstall response = %s %+v", kind, resp)
	}
	selection, _ = resp["selection"].(map[string]any)
	if selection["mode"] != "custom" {
		t.Fatalf("recovered uninstall reported selection %+v", selection)
	}
	for _, home := range skillHomes(userHome) {
		if _, err := os.Stat(filepath.Join(home.Dir, "byspace")); !os.IsNotExist(err) {
			t.Fatalf("recovered uninstall left %s: %v", filepath.Join(home.Dir, "byspace"), err)
		}
	}
	selection, _ = srv.Store().LoadDaemonConfig()["skillsSelection"].(map[string]any)
	if selection["mode"] != "custom" {
		t.Fatalf("recovered uninstall did not persist the empty selection: %+v", selection)
	}
}
