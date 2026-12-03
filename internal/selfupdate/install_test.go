package selfupdate

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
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
	declined  []string
	asked     []string
	askReply  string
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
	return f
}

func (f *installFixture) host(withAsk bool) settleHost {
	var prompt folderPromptFunc
	if withAsk {
		prompt = func(suggest string, check func(string) error) string {
			f.asked = append(f.asked, suggest)
			if f.askReply == "" {
				return ""
			}
			if err := check(f.askReply); err != nil {
				return ""
			}
			return f.askReply
		}
	}
	return settleHost{
		defaultInstallPath: func() string { return f.to },
		isDownloadDir:      func(dir string) bool { return samePath(dir, f.downloads) },
		exeVersion: func(p string) uint64 {
			for k, v := range f.versions {
				if samePath(k, p) {
					return v
				}
			}
			return 0
		},
		isLegacyCLI: func(p string) bool {
			for k, v := range f.legacy {
				if samePath(k, p) {
					return v
				}
			}
			return false
		},
		addCLIToPath: func(exe string) error {
			f.placed = append(f.placed, filepath.Dir(exe))
			return nil
		},
		readInstallDir:  func() string { return f.record },
		writeInstallDir: func(dir string) error { f.record = dir; return nil },
		hasDeclined: func(exe string) bool {
			return slices.ContainsFunc(f.declined, func(d string) bool { return samePath(d, exe) })
		},
		recordDeclined: func(exe string) error {
			f.declined = append(f.declined, exe)
			return nil
		},
		askFolder: prompt,
	}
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
	to, err := settleWith(f.exe, f.host(false))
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
	host := f.host(false)

	tools := filepath.Join(f.home, "Tools", "byspace.exe")
	if err := os.MkdirAll(filepath.Dir(tools), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tools, []byte("MZ tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	if to, err := settleWith(tools, host); to != "" || err != nil {
		t.Fatalf("renamed non-download opened %q (%v)", to, err)
	}

	if err := os.WriteFile(filepath.Join(f.downloads, ".portable"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if to, err := settleWith(f.exe, host); to != "" || err != nil {
		t.Fatalf(".portable marker still settled to %q (%v)", to, err)
	}
	_ = os.Remove(filepath.Join(f.downloads, ".portable"))

	if to, err := settleWith(f.to, host); to != "" || err != nil {
		t.Fatalf("already-installed exe settled to %q (%v)", to, err)
	}
	if exists(f.to) {
		t.Fatal("target binary was unexpectedly created by escape-hatch checks")
	}

	t.Setenv(NoInstallEnv, "1")
	if from, to := Settle(nil); from != "" || to != "" {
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

			to, err := settleWith(f.exe, f.host(false))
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
	dir := t.TempDir()
	from := filepath.Join(dir, "byspace-windows-amd64.exe")
	to := filepath.Join(dir, "byspace.exe")

	// 1. Child touches the BYSPACE_STARTED marker -> Forward succeeds.
	host := settleHost{
		launch: func(exe string, _ []string, env []string) (<-chan error, func(), error) {
			marker, gotFrom := "", ""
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
		},
	}
	if err := forwardWith(from, to, host); err != nil {
		t.Fatalf("Forward with marker failed: %v", err)
	}

	// 2. Child exits 0 immediately (e.g. handed off to existing GUI instance) -> Forward succeeds.
	host.launch = func(_ string, _ []string, _ []string) (<-chan error, func(), error) {
		ch := make(chan error, 1)
		ch <- nil
		return ch, func() {}, nil
	}
	if err := forwardWith(from, to, host); err != nil {
		t.Fatalf("Forward on clean exit failed: %v", err)
	}

	// 3. Child exits non-zero before signalling -> Forward returns error so caller falls back.
	host.launch = func(_ string, _ []string, _ []string) (<-chan error, func(), error) {
		ch := make(chan error, 1)
		ch <- errors.New("exit status 1")
		return ch, func() {}, nil
	}
	if err := forwardWith(from, to, host); err == nil {
		t.Fatal("expected Forward error when child exits non-zero before signalling")
	}
}

func TestInstallDirAppendsBySpaceUnlessBinOrBySpace(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		in, want string
	}{
		{filepath.Join(root, "Tools"), filepath.Join(root, "Tools", "BySpace")},
		{filepath.Join(root, "Tools", "BySpace"), filepath.Join(root, "Tools", "BySpace")},
		{filepath.Join(root, "Tools", "byspace"), filepath.Join(root, "Tools", "byspace")},
		{filepath.Join(root, ".local", "bin"), filepath.Join(root, ".local", "bin")},
	} {
		if got := InstallDir(tc.in); !samePath(got, tc.want) {
			t.Fatalf("InstallDir(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestInstallableRefusesDownloadFolderAndCleansProbeDirs(t *testing.T) {
	f := newInstallFixture(t)
	if err := checkInstallable(f.downloads, f.host(false).isDownloadDir); !errors.Is(err, ErrDownloadFolder) {
		t.Fatalf("checkInstallable(downloads) = %v, want ErrDownloadFolder", err)
	}
	candidate := filepath.Join(f.home, "Apps", "NewSub", "BySpace")
	if err := checkInstallable(candidate, f.host(false).isDownloadDir); err != nil {
		t.Fatalf("checkInstallable(%q) failed: %v", candidate, err)
	}
	if exists(filepath.Join(f.home, "Apps")) {
		t.Fatal("checkInstallable left probe directories behind")
	}
}

func TestSettleAsksFirstTimeRemembersChosenFolderAndDeclines(t *testing.T) {
	// 1. Site-named download outside Downloads asks via prompt and remembers chosen dir.
	f := newInstallFixture(t)
	altDir := filepath.Join(f.home, "CustomDownloads")
	altExe := filepath.Join(altDir, "byspace-windows-amd64 (1).exe")
	if err := os.MkdirAll(altDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(altExe, []byte("MZ alt"), 0o755); err != nil {
		t.Fatal(err)
	}
	chosen := filepath.Join(f.home, "Apps", "BySpace")
	f.askReply = chosen
	host := f.host(true)

	to, err := settleWith(altExe, host)
	if err != nil {
		t.Fatal(err)
	}
	wantChosenExe := filepath.Join(chosen, "byspace.exe")
	if !samePath(to, wantChosenExe) {
		t.Fatalf("settle = %q, want %q", to, wantChosenExe)
	}
	if !samePath(f.record, chosen) {
		t.Fatalf("recordedDir = %q, want %q", f.record, chosen)
	}

	// Next download opened from Downloads silently targets the remembered chosen folder without asking.
	f.asked = nil
	f.versions[altExe] = 1<<32 | 100<<16
	f.versions[wantChosenExe] = 1<<32 | 100<<16
	f.versions[f.exe] = 1<<32 | 200<<16
	to2, err := settleWith(f.exe, host)
	if err != nil || !samePath(to2, wantChosenExe) {
		t.Fatalf("second settle = %q, %v; want %q", to2, err, wantChosenExe)
	}
	if len(f.asked) != 0 {
		t.Fatalf("should not ask again once installed, asked: %v", f.asked)
	}
	if got := readInstallString(t, wantChosenExe); got != "MZ new download" {
		t.Fatalf("remembered install holds %q", got)
	}

	// 2. Cancelling on a site-named download outside download folders records per-path decline and stops asking.
	f2 := newInstallFixture(t)
	otherDir := filepath.Join(f2.home, "KeepHere")
	otherExe := filepath.Join(otherDir, "byspace-windows-arm64.exe")
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(otherExe, []byte("MZ keep"), 0o755); err != nil {
		t.Fatal(err)
	}
	host2 := f2.host(true)
	if to3, err := settleWith(otherExe, host2); to3 != "" || err != nil {
		t.Fatalf("cancelled settle = %q, %v; want empty", to3, err)
	}
	if len(f2.declined) != 1 || !samePath(f2.declined[0], otherExe) {
		t.Fatalf("declined = %v, want [%q]", f2.declined, otherExe)
	}
	f2.asked = nil
	if to4, err := settleWith(otherExe, host2); to4 != "" || err != nil {
		t.Fatalf("re-run after cancel = %q, %v; want empty", to4, err)
	}
	if len(f2.asked) != 0 {
		t.Fatalf("re-prompted declined executable: %v", f2.asked)
	}
}
