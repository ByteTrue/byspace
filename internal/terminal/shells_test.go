package terminal

import (
	"errors"
	"io/fs"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

type fakeFileInfo struct{ name string }

func (f fakeFileInfo) Name() string       { return f.name }
func (f fakeFileInfo) Size() int64        { return 0 }
func (f fakeFileInfo) Mode() fs.FileMode  { return 0o755 }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return false }
func (f fakeFileInfo) Sys() any           { return nil }

func fakeWindowsDeps(env map[string]string, lookPath map[string]string, files []string) shellDetectDeps {
	fileSet := make(map[string]bool, len(files))
	for _, f := range files {
		fileSet[normalizeWindowsPath(f)] = true
	}
	return shellDetectDeps{
		goos: "windows",
		getenv: func(key string) string {
			return env[key]
		},
		lookPath: func(name string) (string, error) {
			if p, ok := lookPath[strings.ToLower(name)]; ok {
				return p, nil
			}
			return "", errors.New("not found")
		},
		stat: func(path string) (fs.FileInfo, error) {
			if fileSet[normalizeWindowsPath(path)] {
				return fakeFileInfo{name: path}, nil
			}
			return nil, os.ErrNotExist
		},
		abs: func(path string) (string, error) {
			return path, nil
		},
	}
}

// The picker must only offer shells that exist; a dead entry fails at spawn time.
func TestDetectInstalledShellsReturnsExisting(t *testing.T) {
	shells := DetectInstalledShells()
	if len(shells) == 0 {
		t.Skip("no shells detected in this environment")
	}
	for _, sh := range shells {
		if info, err := os.Stat(sh.Path); err != nil || info.IsDir() {
			t.Fatalf("detected a shell that does not exist: %s", sh.Path)
		}
		if sh.Name == "" {
			t.Fatalf("shell %s has no display name", sh.Path)
		}
	}
	// Exactly one default, and it comes first.
	defaults := 0
	for _, sh := range shells {
		if sh.IsDefault {
			defaults++
		}
	}
	if defaults != 1 || !shells[0].IsDefault {
		t.Fatalf("expected one default in first position, got %d", defaults)
	}
}

// $SHELL is the strongest signal of what the user actually runs.
func TestDetectInstalledShellsPrefersEnvShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix ordering")
	}
	target := ""
	for _, candidate := range []string{"/bin/sh", "/bin/bash", "/bin/zsh"} {
		if _, err := os.Stat(candidate); err == nil {
			target = candidate
			break
		}
	}
	if target == "" {
		t.Skip("no unix shell available")
	}
	t.Setenv("SHELL", target)
	shells := DetectInstalledShells()
	if len(shells) == 0 {
		t.Fatal("no shells detected")
	}
	if shells[0].Path != target {
		t.Fatalf("$SHELL should win: got %s, want %s", shells[0].Path, target)
	}
	if shells[0].Source != "env" {
		t.Fatalf("source = %q, want env", shells[0].Source)
	}
}

// A configured shell that does not exist must not become the default: the terminal would fail
// to spawn with an opaque error.
func TestResolveDefaultShellFallsBackWhenConfiguredIsGone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix paths")
	}
	got := ResolveDefaultShell("/nonexistent/shell-xyz")
	if got == "/nonexistent/shell-xyz" {
		t.Fatal("a missing configured shell must not be used")
	}
	if info, err := os.Stat(got); err != nil || info.IsDir() {
		t.Fatalf("fallback shell %q does not exist", got)
	}
}

// An explicit existing shell wins over discovery.
func TestResolveDefaultShellHonoursConfigured(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix paths")
	}
	target := ""
	for _, candidate := range []string{"/bin/sh", "/bin/bash"} {
		if _, err := os.Stat(candidate); err == nil {
			target = candidate
			break
		}
	}
	if target == "" {
		t.Skip("no unix shell available")
	}
	if got := ResolveDefaultShell(target); got != target {
		t.Fatalf("configured shell ignored: got %s", got)
	}
}

type appExecutionAlias struct{ fakeFileInfo }

func (appExecutionAlias) Mode() fs.FileMode { return fs.ModeIrregular | 0o666 }

func TestWindowsAutoSkipsAppExecutionAlias(t *testing.T) {
	alias := `C:\Users\alice\AppData\Local\Microsoft\WindowsApps\pwsh.exe`
	pwsh := `C:\Program Files\PowerShell\7\pwsh.exe`
	ps := `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	env := map[string]string{"ProgramFiles": `C:\Program Files`, "LOCALAPPDATA": `C:\Users\alice\AppData\Local`, "SystemRoot": `C:\Windows`}
	deps := fakeWindowsDeps(env, map[string]string{"pwsh.exe": alias}, []string{ps, pwsh})
	stat := deps.stat
	deps.stat = func(path string) (fs.FileInfo, error) {
		if path == alias {
			return appExecutionAlias{fakeFileInfo{name: path}}, nil
		}
		return stat(path)
	}
	if got := resolveDefaultShellWith("", deps); got != pwsh {
		t.Fatalf("Auto = %q, want installed PowerShell 7 %q", got, pwsh)
	}
	delete(env, "ProgramFiles")
	if got := resolveDefaultShellWith("", deps); got != ps {
		t.Fatalf("Auto = %q, want Windows PowerShell %q", got, ps)
	}
	if shells := detectInstalledShellsWith(deps); len(shells) != 1 || !shells[0].IsDefault || shells[0].Path != ps {
		t.Fatalf("picker disagrees with Auto: %+v", shells)
	}
	for configured, want := range map[string]string{alias: alias, "pwsh.exe": alias, ps: ps} {
		if got := resolveDefaultShellWith(configured, deps); got != want {
			t.Fatalf("redirected configured shell %q to %q", configured, got)
		}
	}
}

func TestDetectInstalledShellsWindowsPriorityAndNames(t *testing.T) {
	pwsh := `C:\Users\alice\AppData\Local\Microsoft\WindowsApps\pwsh.exe`
	ps := `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	comspec := `C:\WINDOWS\system32\cmd.exe`
	cmdLower := `C:\Windows\System32\cmd.exe`
	gitBash := `C:\Program Files\Git\bin\bash.exe`

	deps := fakeWindowsDeps(
		map[string]string{
			"ComSpec":      comspec,
			"ProgramFiles": `C:\Program Files`,
			"LOCALAPPDATA": `C:\Users\alice\AppData\Local`,
			"SystemRoot":   `C:\Windows`,
		},
		map[string]string{
			"pwsh.exe":       pwsh,
			"powershell.exe": ps,
			"cmd.exe":        cmdLower,
		},
		[]string{pwsh, ps, comspec, cmdLower, gitBash},
	)

	shells := detectInstalledShellsWith(deps)
	want := []struct {
		path      string
		name      string
		source    string
		isDefault bool
	}{
		{pwsh, "PowerShell 7", "well-known", true},
		{ps, "Windows PowerShell", "well-known", false},
		{comspec, "CMD", "env", false},
		{gitBash, "Git Bash", "well-known", false},
	}
	if len(shells) != len(want) {
		t.Fatalf("got %d shells %+v, want %d", len(shells), shells, len(want))
	}
	for i, w := range want {
		got := shells[i]
		if got.Path != w.path || got.Name != w.name || got.Source != w.source || got.IsDefault != w.isDefault {
			t.Fatalf("shell[%d] = %+v, want %+v", i, got, w)
		}
	}
}

func TestDetectInstalledShellsWindowsFallsBackToStandardPathsWithoutPATH(t *testing.T) {
	pwsh := `C:\Program Files\PowerShell\7\pwsh.exe`
	ps := `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	cmd := `C:\Windows\System32\cmd.exe`
	gitBash := `C:\Program Files\Git\bin\bash.exe`

	deps := fakeWindowsDeps(
		map[string]string{
			"ProgramFiles": `C:\Program Files`,
			"SystemRoot":   `C:\Windows`,
		},
		map[string]string{},
		[]string{pwsh, ps, cmd, gitBash},
	)

	shells := detectInstalledShellsWith(deps)
	if len(shells) != 4 {
		t.Fatalf("expected 4 shells from standard paths, got %+v", shells)
	}
	if shells[0].Path != pwsh || !shells[0].IsDefault || shells[0].Name != "PowerShell 7" {
		t.Fatalf("unexpected default shell: %+v", shells[0])
	}
	if shells[1].Path != ps || shells[2].Path != cmd || shells[3].Path != gitBash {
		t.Fatalf("unexpected order: %+v", shells)
	}
}

func TestDetectInstalledShellsWindowsPrefersPowerShellOverCmdWhenPwshMissing(t *testing.T) {
	ps := `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	cmd := `C:\WINDOWS\system32\cmd.exe`

	deps := fakeWindowsDeps(
		map[string]string{
			"ComSpec":    cmd,
			"SystemRoot": `C:\Windows`,
		},
		map[string]string{},
		[]string{ps, cmd},
	)

	shells := detectInstalledShellsWith(deps)
	if len(shells) != 2 {
		t.Fatalf("got %+v, want 2 shells", shells)
	}
	if shells[0].Path != ps || !shells[0].IsDefault {
		t.Fatalf("expected Windows PowerShell to beat ComSpec CMD, got %+v", shells)
	}
}

func TestShellDisplayNameHandlesUppercaseExeAndUnknownShell(t *testing.T) {
	if got := shellDisplayNameWith(`C:\Windows\System32\CMD.EXE`, "windows"); got != "CMD" {
		t.Fatalf("got %q, want CMD", got)
	}
	if got := shellDisplayNameWith(`C:\tools\nu.EXE`, "windows"); got != "Nu" {
		t.Fatalf("got %q, want Nu", got)
	}
	if got := shellDisplayNameWith(`C:\Windows\System32\bash.exe`, "windows"); got != "Bash" {
		t.Fatalf("got %q, want Bash", got)
	}
}

func TestResolveDefaultShellWithWindowsHonoursConfiguredAndFallsBack(t *testing.T) {
	pwsh := `C:\Program Files\PowerShell\7\pwsh.exe`
	cmd := `C:\Windows\System32\cmd.exe`
	deps := fakeWindowsDeps(
		map[string]string{
			"ComSpec":      cmd,
			"ProgramFiles": `C:\Program Files`,
			"SystemRoot":   `C:\Windows`,
		},
		map[string]string{"cmd.exe": cmd},
		[]string{pwsh, cmd},
	)
	if got := resolveDefaultShellWith(cmd, deps); got != cmd {
		t.Fatalf("configured CMD ignored: got %q, want %q", got, cmd)
	}
	if got := resolveDefaultShellWith("cmd.exe", deps); got != cmd {
		t.Fatalf("configured bare cmd.exe ignored: got %q, want %q", got, cmd)
	}
	if got := resolveDefaultShellWith(`C:\missing\shell.exe`, deps); got != pwsh {
		t.Fatalf("missing configured should fall back to PowerShell 7: got %q, want %q", got, pwsh)
	}
}

func TestDetectInstalledShellsWindowsGitBashNeverClaimsDefault(t *testing.T) {
	gitBash := `C:\Program Files\Git\bin\bash.exe`
	deps := fakeWindowsDeps(
		map[string]string{"ProgramFiles": `C:\Program Files`},
		map[string]string{},
		[]string{gitBash},
	)
	shells := detectInstalledShellsWith(deps)
	if len(shells) != 1 || shells[0].Path != gitBash || shells[0].IsDefault {
		t.Fatalf("Git Bash alone must not claim default: got %+v", shells)
	}
	if got := resolveDefaultShellWith("", deps); got != "cmd.exe" {
		t.Fatalf("auto default with only Git Bash = %q, want cmd.exe", got)
	}
}
