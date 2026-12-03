package selfupdate

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type installFixture struct {
	home      string
	downloads string
	exe       string
	to        string
	versions  map[string]uint64
	legacy    map[string]bool
	placed    []string
	record    string
	declined  string
	asked     []string
}

func newInstallFixture(t *testing.T) *installFixture {
	t.Helper()
	root := t.TempDir()
	f := &installFixture{
		home:      root,
		downloads: filepath.Join(root, "Downloads"),
		to:        filepath.Join(root, ".local", "bin", "byspace.exe"),
		versions:  map[string]uint64{},
		legacy:    map[string]bool{},
	}
	f.exe = filepath.Join(f.downloads, "byspace-windows-amd64.exe")
	if err := os.MkdirAll(f.downloads, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.exe, []byte("MZ new download"), 0o755); err != nil {
		t.Fatal(err)
	}

	origTarget := installTarget
	origDownload := downloadFolder
	origVersion := fileVersion
	origLegacy := legacyCLI
	origCLI := installCLI
	origReadDir := recordedDir
	origWriteDir := recordDir
	origReadDeclined := declinedExe
	origWriteDeclined := declineExe
	origAsk := AskFolder
	t.Cleanup(func() {
		installTarget = origTarget
		downloadFolder = origDownload
		fileVersion = origVersion
		legacyCLI = origLegacy
		installCLI = origCLI
		recordedDir = origReadDir
		recordDir = origWriteDir
		declinedExe = origReadDeclined
		declineExe = origWriteDeclined
		AskFolder = origAsk
	})

	installTarget = func() string { return f.to }
	downloadFolder = func(dir string) bool { return samePath(dir, f.downloads) }
	fileVersion = func(p string) uint64 {
		for k, v := range f.versions {
			if samePath(k, p) {
				return v
			}
		}
		return 0
	}
	legacyCLI = func(p string) bool {
		for k, v := range f.legacy {
			if samePath(k, p) {
				return v
			}
		}
		return false
	}
	installCLI = func(exe string) error {
		f.placed = append(f.placed, filepath.Dir(exe))
		return nil
	}
	recordedDir = func() string { return f.record }
	recordDir = func(dir string) error { f.record = dir; return nil }
	declinedExe = func() string { return f.declined }
	declineExe = func(exe string) error { f.declined = exe; return nil }
	AskFolder = nil
	return f
}

func readInstallString(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSettleInstallsDownloadToLocalBinAndAddsPath(t *testing.T) {
	f := newInstallFixture(t)
	to, err := settle(f.exe)
	if err != nil {
		t.Fatal(err)
	}
	if to != f.to {
		t.Fatalf("settle opens %q, want %q", to, f.to)
	}
	if got := readInstallString(t, f.to); got != "MZ new download" {
		t.Fatalf("installed copy = %q", got)
	}
	if got := readInstallString(t, f.exe); got != "MZ new download" {
		t.Fatalf("download was modified or removed: %q", got)
	}
	if len(f.placed) != 1 || !samePath(f.placed[0], filepath.Dir(f.to)) {
		t.Fatalf("PATH given %v, want %q once", f.placed, filepath.Dir(f.to))
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(f.to), ".byspace-install-*"))
	if len(left) != 0 {
		t.Fatalf("staging files left behind: %v", left)
	}
	if strings.Contains(strings.ToLower(f.to), "programs") {
		t.Fatalf("unexpected Programs path: %q", f.to)
	}
}

func TestSettleRespectsEscapeHatches(t *testing.T) {
	f := newInstallFixture(t)
	tools := filepath.Join(f.home, "Tools", "byspace.exe")
	if err := os.MkdirAll(filepath.Dir(tools), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tools, []byte("MZ tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	if to, err := settle(tools); to != "" || err != nil {
		t.Fatalf("renamed non-download opened %q (%v)", to, err)
	}

	if err := os.WriteFile(filepath.Join(f.downloads, ".portable"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if to, err := settle(f.exe); to != "" || err != nil {
		t.Fatalf(".portable marker still settled to %q (%v)", to, err)
	}
	_ = os.Remove(filepath.Join(f.downloads, ".portable"))

	if to, err := settle(f.to); to != "" || err != nil {
		t.Fatalf("already-installed exe settled to %q (%v)", to, err)
	}
	if exists(f.to) {
		t.Fatal("target binary was unexpectedly created by escape-hatch checks")
	}

	t.Setenv(NoInstallEnv, "1")
	if from, to := Settle(); from != "" || to != "" {
		t.Fatalf("BYSPACE_NO_INSTALL=1 returned (%q, %q)", from, to)
	}
}

func TestSettleUpgradesNewerAndLegacyCLIBinary(t *testing.T) {
	for _, tc := range []struct {
		name         string
		mine, theirs uint64
		legacy       bool
		wantBody     string
	}{
		{"older download keeps installed", 1<<32 | 100<<16, 1<<32 | 200<<16, false, "MZ installed"},
		{"same version keeps installed", 1<<32 | 200<<16, 1<<32 | 200<<16, false, "MZ installed"},
		{"unknown version in download keeps installed", 0, 1<<32 | 200<<16, false, "MZ installed"},
		{"unknown version in installed custom build is kept", 1<<32 | 300<<16, 0, false, "MZ installed"},
		{"newer download upgrades installed", 1<<32 | 300<<16, 1<<32 | 200<<16, false, "MZ new download"},
		{"legacy console CLI replaced even when version equal", 1<<32 | 200<<16, 1<<32 | 200<<16, true, "MZ new download"},
		{"legacy console CLI replaced even when version zero", 0, 0, true, "MZ new download"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newInstallFixture(t)
			if err := os.MkdirAll(filepath.Dir(f.to), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f.to, []byte("MZ installed"), 0o755); err != nil {
				t.Fatal(err)
			}
			f.versions[f.exe] = tc.mine
			f.versions[f.to] = tc.theirs
			f.legacy[f.to] = tc.legacy

			to, err := settle(f.exe)
			if err != nil || to != f.to {
				t.Fatalf("settle = %q, %v; want %q", to, err, f.to)
			}
			if got := readInstallString(t, f.to); got != tc.wantBody {
				t.Fatalf("installed body = %q, want %q", got, tc.wantBody)
			}
			if len(f.placed) != 0 {
				t.Fatalf("PATH should not be rewritten on update: %v", f.placed)
			}
		})
	}
}

func makeMinimalPE(subsystem uint16) []byte {
	const peOffset = 0x80
	buf := make([]byte, peOffset+4+20+240)
	buf[0], buf[1] = 'M', 'Z'
	binary.LittleEndian.PutUint32(buf[0x3c:], peOffset)
	copy(buf[peOffset:], "PE\x00\x00")
	coff := peOffset + 4
	binary.LittleEndian.PutUint16(buf[coff:], 0x8664) // AMD64
	binary.LittleEndian.PutUint16(buf[coff+16:], 240) // SizeOfOptionalHeader
	opt := coff + 20
	binary.LittleEndian.PutUint16(buf[opt:], 0x020b) // PE32+
	binary.LittleEndian.PutUint16(buf[opt+68:], subsystem)
	binary.LittleEndian.PutUint32(buf[opt+108:], 16) // NumberOfRvaAndSizes
	return buf
}

func TestIsLegacyCLIBinaryInspectsPESubsystem(t *testing.T) {
	dir := t.TempDir()
	consoleExe := filepath.Join(dir, "legacy-cli.exe")
	guiExe := filepath.Join(dir, "unified-gui.exe")
	if err := os.WriteFile(consoleExe, makeMinimalPE(3), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(guiExe, makeMinimalPE(2), 0o755); err != nil {
		t.Fatal(err)
	}
	if !isLegacyCLIBinary(consoleExe) {
		t.Fatal("expected PE subsystem 3 (Windows CUI) to be detected as legacy CLI")
	}
	if isLegacyCLIBinary(guiExe) {
		t.Fatal("expected PE subsystem 2 (Windows GUI) not to be detected as legacy CLI")
	}
}

func TestSettledClearsSourceLeftoversOnly(t *testing.T) {
	dir := t.TempDir()
	from := filepath.Join(dir, "byspace-windows-amd64.exe")
	if err := os.WriteFile(from, []byte("MZ download"), 0o755); err != nil {
		t.Fatal(err)
	}
	shim, err := writeShim(from)
	if err != nil {
		t.Fatal(err)
	}
	for _, extra := range []string{from + ".old", from + ".old-2", from + ".new"} {
		if err := os.WriteFile(extra, []byte("leftover"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(dir, "other.cmd")
	if err := os.WriteFile(other, []byte("@echo keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv(installedFromEnv, from)
	Settled()

	if os.Getenv(installedFromEnv) != "" {
		t.Fatal("expected BYSPACE_INSTALLED_FROM to be unset after Settled")
	}
	for _, gone := range []string{shim, from + ".old", from + ".old-2", from + ".new"} {
		if exists(gone) {
			t.Fatalf("expected leftover %s to be removed", gone)
		}
	}
	for _, kept := range []string{from, other} {
		if !exists(kept) {
			t.Fatalf("expected %s to be preserved", kept)
		}
	}

	// A byspace.cmd written for a different executable must be preserved.
	foreignShim := filepath.Join(dir, shimName)
	if err := os.WriteFile(foreignShim, []byte("@echo off\r\n\"%~dp0other.exe\" %*\r\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(installedFromEnv, from)
	Settled()
	if !exists(foreignShim) {
		t.Fatal("Settled removed a byspace.cmd belonging to another executable")
	}
}

func TestForwardSignalsAndHandlesChildLifecycle(t *testing.T) {
	origLaunch := launchProcess
	t.Cleanup(func() { launchProcess = origLaunch })

	dir := t.TempDir()
	from := filepath.Join(dir, "byspace-windows-amd64.exe")
	to := filepath.Join(dir, "byspace.exe")

	// 1. Child touches the BYSPACE_STARTED marker -> Forward succeeds.
	launchProcess = func(exe string, args []string, env []string) (<-chan error, func(), error) {
		marker := ""
		var gotFrom string
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, startedEnv+"="); ok {
				marker = v
			}
			if v, ok := strings.CutPrefix(kv, installedFromEnv+"="); ok {
				gotFrom = v
			}
		}
		if exe != to || gotFrom != from || marker == "" {
			t.Fatalf("unexpected launch params: exe=%q from=%q marker=%q", exe, gotFrom, marker)
		}
		if err := os.WriteFile(marker, []byte("ok"), 0o644); err != nil {
			return nil, nil, err
		}
		ch := make(chan error, 1)
		return ch, func() {}, nil
	}
	if err := Forward(from, to); err != nil {
		t.Fatalf("Forward with marker failed: %v", err)
	}

	// 2. Child exits 0 immediately (e.g. handed off to existing GUI instance) -> Forward succeeds.
	launchProcess = func(_ string, _ []string, _ []string) (<-chan error, func(), error) {
		ch := make(chan error, 1)
		ch <- nil
		return ch, func() {}, nil
	}
	if err := Forward(from, to); err != nil {
		t.Fatalf("Forward on clean exit failed: %v", err)
	}

	// 3. Child exits non-zero before signalling -> Forward returns error so caller falls back.
	launchProcess = func(_ string, _ []string, _ []string) (<-chan error, func(), error) {
		ch := make(chan error, 1)
		ch <- errors.New("exit status 1")
		return ch, func() {}, nil
	}
	if err := Forward(from, to); err == nil {
		t.Fatal("expected Forward error when child exits non-zero before signalling")
	}
}

func TestInstallPathUsesUserProfileLocalBin(t *testing.T) {
	if runtime.GOOS != "windows" {
		return
	}
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	want := filepath.Join(home, ".local", "bin", "byspace.exe")
	if got := installPath(); !samePath(got, want) {
		t.Fatalf("installPath() = %q, want %q", got, want)
	}
}
