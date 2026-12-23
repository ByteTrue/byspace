//go:build windows

package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/proc"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/testutil/opencodefixture"
	"golang.org/x/sys/windows"
)

// Every process is our own absolute test executable. The outer Job is held by the
// test, so killing the in-process Server owner cannot make that safety net pass.
func TestOpenCodeDaemonOwnedTrees(t *testing.T) {
	for _, version := range []int{1, 2} {
		for _, mode := range []string{"close", "hard-exit", "hard-startup-exit"} {
			t.Run(fmt.Sprintf("v%d/%s", version, mode), func(t *testing.T) {
				dir := t.TempDir()
				executable, args := verifiedOpenCodeDaemonFixture(t)
				externalDir := filepath.Join(dir, "external")
				if err := os.MkdirAll(externalDir, 0700); err != nil {
					t.Fatal(err)
				}
				externalEnv := append(cleanOpenCodeDaemonFixtureEnv(), "BYSPACE_TEST_NATIVE_OPENCODE=1", "BYSPACE_TEST_NATIVE_VERSION=1", "BYSPACE_TEST_NATIVE_TREE="+externalDir)
				external, stopExternal, err := proc.StartOwnedProcess(executable, append(append([]string{}, args...), "serve", "--port", "0"), externalDir, externalEnv)
				if err != nil {
					t.Fatal(err)
				}
				externalDone := make(chan struct{})
				go func() { _, _ = external.Wait(); close(externalDone) }()
				t.Cleanup(func() {
					stopExternal()
					<-externalDone
					for _, file := range []string{"root.lock", "child.lock"} {
						waitOpenCodeDaemonUnlock(t, filepath.Join(externalDir, file))
					}
				})
				waitOpenCodeDaemonFile(t, filepath.Join(externalDir, "child.lock.ready"))
				env := append(cleanOpenCodeDaemonFixtureEnv(), "BYSPACE_TEST_DAEMON_OWNER="+dir, "BYSPACE_TEST_DAEMON_VERSION="+strconv.Itoa(version), "BYSPACE_TEST_DAEMON_MODE="+mode)
				owner, stopOwner, err := proc.StartOwnedProcess(executable, args, dir, env)
				if err != nil {
					t.Fatal(err)
				}
				ownerDone := make(chan struct{})
				go func() { _, _ = owner.Wait(); close(ownerDone) }()
				t.Cleanup(func() {
					stopOwner()
					<-ownerDone
					for _, file := range []string{"root.lock", "child.lock"} {
						waitOpenCodeDaemonUnlock(t, filepath.Join(dir, file))
					}
				})
				ready := "acquired"
				if mode == "hard-startup-exit" {
					ready = "starting"
				}
				waitOpenCodeDaemonFile(t, filepath.Join(dir, ready))
				if mode != "hard-startup-exit" {
					for _, file := range []string{"session-1", "session-2"} {
						waitOpenCodeDaemonFile(t, filepath.Join(dir, file))
					}
					if version == 2 {
						for _, file := range []string{"bound-one", "bound-two"} {
							waitOpenCodeDaemonFile(t, filepath.Join(dir, file))
						}
					}
				}
				for _, file := range []string{"root.lock", "child.lock"} {
					assertOpenCodeDaemonLock(t, filepath.Join(dir, file))
				}
				if mode == "close" {
					if err := os.WriteFile(filepath.Join(dir, "close"), nil, 0600); err != nil {
						t.Fatal(err)
					}
				} else if err := owner.Kill(); err != nil {
					t.Fatal(err)
				}
				select {
				case <-ownerDone:
				case <-time.After(5 * time.Second):
					t.Fatal("in-process owner did not exit")
				}
				for _, file := range []string{"root.lock", "child.lock"} {
					waitOpenCodeDaemonUnlock(t, filepath.Join(dir, file))
				}
				for _, file := range []string{"root.lock", "child.lock"} {
					assertOpenCodeDaemonLock(t, filepath.Join(externalDir, file))
				}
				if mode == "close" {
					waitOpenCodeDaemonFile(t, filepath.Join(dir, "closed"))
				}
			})
		}
	}
}

func TestOpenCodeDaemonOwnerHelper(t *testing.T) {
	if os.Getenv("BYSPACE_TEST_NATIVE_OPENCODE") == "1" {
		opencodefixture.Main()
		os.Exit(0)
	}
	dir := os.Getenv("BYSPACE_TEST_DAEMON_OWNER")
	if dir == "" {
		return
	}
	executable, args := verifiedOpenCodeDaemonFixture(t)
	version := os.Getenv("BYSPACE_TEST_DAEMON_VERSION")
	mode := os.Getenv("BYSPACE_TEST_DAEMON_MODE")
	env := map[string]any{"BYSPACE_TEST_NATIVE_OPENCODE": "1", "BYSPACE_TEST_NATIVE_VERSION": version, "BYSPACE_TEST_NATIVE_TREE": dir, "OPENCODE_SERVER_URL": "", "OPENCODE_PASSWORD": "configured-secret", "OPENCODE_SERVER_PASSWORD": "configured-secret"}
	if mode == "hard-startup-exit" {
		env["BYSPACE_TEST_NATIVE_SIGNAL"] = "stall"
		env["BYSPACE_TEST_NATIVE_STARTED"] = filepath.Join(dir, "starting")
	}
	command := []any{executable}
	for _, arg := range args {
		command = append(command, arg)
	}
	// Validate before any configuration is persisted or a Server is constructed.
	home := filepath.Join(dir, "home")
	st := store.New(home)
	if _, err := st.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"opencode": map[string]any{"command": command, "env": env}}}); err != nil {
		t.Fatal(err)
	}
	srv := newAgentCreateTestServerAt(t, home)
	var wg sync.WaitGroup
	failures := make(chan error, 2)
	for _, id := range []string{"one", "two"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := srv.startOrGetPiAgent(store.AgentRecord{ID: id, Provider: "opencode", Cwd: dir})
			failures <- err
		}()
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	// Successful native session construction requires the version-specific readiness
	// and the per-process client authorization, not merely an open TCP port.
	if err := os.WriteFile(filepath.Join(dir, "acquired"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitOpenCodeDaemonFile(t, filepath.Join(dir, "close"))
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"root.lock", "child.lock"} {
		if err := os.Remove(filepath.Join(dir, file)); err != nil {
			t.Fatal("Server.Close returned while owned resources remained")
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "closed"), nil, 0600); err != nil {
		t.Fatal(err)
	}
}

func verifiedOpenCodeDaemonFixture(t *testing.T) (string, []string) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil || !filepath.IsAbs(executable) {
		t.Fatal("fixture executable must be absolute")
	}
	info, err := os.Stat(executable)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatal("fixture executable must be an existing regular file")
	}
	args := []string{"-test.run=^TestOpenCodeDaemonOwnerHelper$", "--"}
	for _, arg := range append([]string{executable}, args...) {
		if strings.TrimSpace(arg) == "" {
			t.Fatal("blank fixture argv")
		}
	}
	return executable, args
}

func cleanOpenCodeDaemonFixtureEnv() []string {
	var env []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(strings.ToUpper(key), "BYSPACE_TEST_") || strings.EqualFold(key, "OPENCODE_SERVER_URL") {
			continue
		}
		env = append(env, entry)
	}
	return env
}

func waitOpenCodeDaemonFile(t *testing.T, path string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("fixture did not acknowledge " + filepath.Base(path))
		case <-time.After(10 * time.Millisecond):
		}
	}
}
func assertOpenCodeDaemonLock(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("owned resource not locked: %s", filepath.Base(path))
	}
}
func waitOpenCodeDaemonUnlock(t *testing.T, path string) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		err := os.Remove(path)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return
		}
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			t.Fatal(err)
		}
		select {
		case <-deadline:
			t.Fatal("owned resource survived owner exit: " + filepath.Base(path))
		case <-time.After(10 * time.Millisecond):
		}
	}
}
