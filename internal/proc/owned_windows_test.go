//go:build windows

package proc

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

type ownedLaunchReport struct {
	Args []string
	Dir  string
	Env  string
}

func TestOwnedProcessLaunchContract(t *testing.T) {
	exe, err := os.Executable()
	if err != nil || !filepath.IsAbs(exe) {
		t.Fatal("owned fixture executable must be absolute")
	}
	info, err := os.Stat(exe)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatal("owned fixture executable must be a regular file")
	}
	dir := filepath.Join(t.TempDir(), "owned helper 空间")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	args := []string{"a b", `quote"inside`, `trailing\`, "空间"}
	commandArgs := append([]string{"-test.run=^TestOwnedProcessHelper$", "--"}, args...)
	for _, arg := range commandArgs {
		if strings.TrimSpace(arg) == "" {
			t.Fatal("blank owned fixture argument")
		}
	}
	env := append(os.Environ(), "BYSPACE_OWNED_TEST_REPORT=report.json", "byspace_owned_test_value=old", "BYSPACE_OWNED_TEST_VALUE=last value 空间")
	// An immediately exiting executable exercises acquiring the wait handle even if the
	// root has finished by the time CreateProcess returns to the caller.
	for range 20 {
		process, stop, err := StartOwnedProcess(exe, commandArgs, dir, env)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(stop)
		state, err := process.Wait()
		stop()
		if err != nil || !state.Success() {
			t.Fatalf("wait = %v, %v", state, err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got ownedLaunchReport
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Args, args) || got.Env != "last value 空间" || !strings.EqualFold(got.Dir, dir) {
		t.Fatalf("launch report = %#v", got)
	}
}

func TestOwnedProcessFailedLaunch(t *testing.T) {
	process, stop, err := StartOwnedProcess(filepath.Join(t.TempDir(), "missing.exe"), nil, "", nil)
	if stop != nil {
		stop()
		stop()
	}
	if process != nil || !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		t.Fatalf("failed launch = %v, %v", process, err)
	}
}

func TestOwnedProcessHelper(t *testing.T) {
	path := os.Getenv("BYSPACE_OWNED_TEST_REPORT")
	if path == "" {
		return
	}
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	report := ownedLaunchReport{Dir: dir, Env: os.Getenv("BYSPACE_OWNED_TEST_VALUE")}
	for i, arg := range os.Args {
		if arg == "--" {
			report.Args = os.Args[i+1:]
			break
		}
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}
