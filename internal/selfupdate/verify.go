package selfupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/proc"
)

const (
	expectedProductModule  = "github.com/ByteTrue/byspace"
	expectedProductPackage = "github.com/ByteTrue/byspace"
	identityProbeTimeout   = 10 * time.Second
	identityProbeWaitDelay = 2 * time.Second
	identityProbeMaxOutput = 4096
)

// StagedBinary is a standalone executable whose integrity, format, product identity,
// target OS/architecture, and reported version have been verified before promotion.
type StagedBinary struct {
	Path    string
	Version string
	SHA256  string
	OS      string
	Arch    string
	info    os.FileInfo
}

// PromotionRecoveryError reports that promotion failed and automatic restoration of the
// previous executable also failed, leaving actionable recovery paths visible to callers.
type PromotionRecoveryError struct {
	TargetPath     string
	BackupPath     string
	PreviousSHA256 string
	PromoteErr     error
	RestoreErr     error
}

func (e *PromotionRecoveryError) Error() string {
	return fmt.Sprintf(
		"update promotion failed (%v) and automatic restoration of %s failed (%v); recovery required: previous verified executable (sha256 %s) is preserved at %s — restore it by moving %s to %s",
		e.PromoteErr, e.TargetPath, e.RestoreErr, e.PreviousSHA256, e.BackupPath, e.BackupPath, e.TargetPath,
	)
}

func (e *PromotionRecoveryError) Unwrap() []error {
	return []error{e.PromoteErr, e.RestoreErr}
}

type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.limit <= 0 {
		b.truncated = true
		return len(p), nil
	}
	remain := b.limit - b.buf.Len()
	if remain <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > remain {
		_, _ = b.buf.Write(p[:remain])
		b.truncated = true
		return len(p), nil
	}
	return b.buf.Write(p)
}

func isSHA256Hex(value string) bool {
	if len(value) != 64 {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func normalizeReleaseVersion(version string) string {
	return strings.TrimPrefix(strings.TrimSpace(version), "v")
}

// VerifyBinary verifies that path is a regular standalone BySpace executable for the
// current OS and architecture, matching expectedSHA256 and reporting expectedVersion.
func VerifyBinary(ctx context.Context, path, expectedVersion, expectedSHA256 string) (*StagedBinary, error) {
	return verifyBinary(ctx, path, expectedVersion, expectedSHA256, runtime.GOOS, runtime.GOARCH, probeExecutableVersion)
}

func verifyBinary(
	ctx context.Context,
	path, expectedVersion, expectedSHA256, targetOS, targetArch string,
	probe func(context.Context, string) (string, error),
) (*StagedBinary, error) {
	wantVersion := normalizeReleaseVersion(expectedVersion)
	if wantVersion == "" || !Released(wantVersion) {
		return nil, fmt.Errorf("refusing update: invalid release version %q", expectedVersion)
	}
	wantSHA256 := strings.ToLower(strings.TrimSpace(expectedSHA256))
	if !isSHA256Hex(wantSHA256) {
		return nil, fmt.Errorf("refusing update %s: invalid expected SHA-256 checksum", wantVersion)
	}
	beforeInfo, err := verifyStaticBinaryFile(path, wantVersion, wantSHA256, targetOS, targetArch)
	if err != nil {
		return nil, err
	}
	reportedVersion, err := probe(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("refusing update %s: could not verify executable identity: %w", wantVersion, err)
	}
	if !Released(reportedVersion) || reportedVersion != wantVersion {
		return nil, fmt.Errorf("refusing update %s: staged executable reports version %q, want %q", wantVersion, reportedVersion, wantVersion)
	}
	afterInfo, err := verifyStaticBinaryFile(path, wantVersion, wantSHA256, targetOS, targetArch)
	if err != nil {
		return nil, fmt.Errorf("refusing update %s: staged executable changed during verification: %w", wantVersion, err)
	}
	if !sameStagedSnapshot(beforeInfo, afterInfo) {
		return nil, fmt.Errorf("refusing update %s: staged executable changed during verification", wantVersion)
	}
	return &StagedBinary{
		Path:    path,
		Version: reportedVersion,
		SHA256:  wantSHA256,
		OS:      targetOS,
		Arch:    targetArch,
		info:    afterInfo,
	}, nil
}

func sameStagedSnapshot(a, b os.FileInfo) bool {
	if a == nil || b == nil {
		return false
	}
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func verifyStaticBinaryFile(path, wantVersion, wantSHA256, targetOS, targetArch string) (os.FileInfo, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("refusing update %s: staged executable unavailable: %w", wantVersion, err)
	}
	if !linfo.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing update %s: staged path is not a regular file", wantVersion)
	}
	if runtime.GOOS != "windows" && linfo.Mode().Perm()&0o111 == 0 {
		return nil, fmt.Errorf("refusing update %s: staged file is not executable", wantVersion)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("refusing update %s: cannot open staged executable: %w", wantVersion, err)
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("refusing update %s: cannot stat staged executable: %w", wantVersion, err)
	}
	if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		return nil, fmt.Errorf("refusing update %s: staged file identity changed while opening", wantVersion)
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, fmt.Errorf("refusing update %s: cannot hash staged executable: %w", wantVersion, err)
	}
	gotSHA256 := hex.EncodeToString(h.Sum(nil))
	if gotSHA256 != wantSHA256 {
		return nil, fmt.Errorf("refusing update %s: SHA-256 mismatch (got %s, want %s)", wantVersion, gotSHA256, wantSHA256)
	}
	if err := verifyExecutableHeadersAndProduct(f, wantVersion, targetOS, targetArch); err != nil {
		return nil, err
	}
	return finfo, nil
}

func verifyExecutableHeadersAndProduct(r io.ReaderAt, wantVersion, targetOS, targetArch string) error {
	if err := verifyNativeExecutableFormat(r, targetOS, targetArch); err != nil {
		return fmt.Errorf("refusing update %s: %w", wantVersion, err)
	}
	bi, err := buildinfo.Read(r)
	if err != nil {
		return fmt.Errorf("refusing update %s: staged executable is not a BySpace binary (unreadable Go build metadata: %w)", wantVersion, err)
	}
	if bi.Main.Path != expectedProductModule || bi.Path != expectedProductPackage {
		return fmt.Errorf(
			"refusing update %s: wrong product executable %q (module %q), want %q",
			wantVersion, bi.Path, bi.Main.Path, expectedProductPackage,
		)
	}
	var buildOS, buildArch, buildMode string
	for _, setting := range bi.Settings {
		switch setting.Key {
		case "GOOS":
			buildOS = setting.Value
		case "GOARCH":
			buildArch = setting.Value
		case "-buildmode":
			buildMode = setting.Value
		}
	}
	if buildOS != targetOS || buildArch != targetArch {
		return fmt.Errorf(
			"refusing update %s: executable build target is %s/%s, want %s/%s",
			wantVersion, buildOS, buildArch, targetOS, targetArch,
		)
	}
	if buildMode != "" && buildMode != "exe" {
		return fmt.Errorf("refusing update %s: executable build mode is %q, want \"exe\"", wantVersion, buildMode)
	}
	return nil
}

func verifyNativeExecutableFormat(r io.ReaderAt, targetOS, targetArch string) error {
	switch targetOS {
	case "windows":
		pf, err := pe.NewFile(r)
		if err != nil {
			return fmt.Errorf("staged file is not a valid windows/%s PE executable: %w", targetArch, err)
		}
		defer pf.Close()
		if pf.Characteristics&pe.IMAGE_FILE_DLL != 0 {
			return errors.New("staged PE file is a DLL, not an executable")
		}
		if pf.Characteristics&pe.IMAGE_FILE_EXECUTABLE_IMAGE == 0 {
			return errors.New("staged PE file is not marked executable")
		}
		wantMachine, ok := expectedPEMachine(targetArch)
		if !ok {
			return fmt.Errorf("unsupported windows architecture %q", targetArch)
		}
		if pf.Machine != wantMachine {
			return fmt.Errorf("wrong windows executable architecture: got PE machine 0x%x, want 0x%x (%s)", pf.Machine, wantMachine, targetArch)
		}
		return nil

	case "linux":
		ef, err := elf.NewFile(r)
		if err != nil {
			return fmt.Errorf("staged file is not a valid linux/%s ELF executable: %w", targetArch, err)
		}
		defer ef.Close()
		if ef.Type != elf.ET_EXEC && ef.Type != elf.ET_DYN {
			return fmt.Errorf("staged ELF file type %s is not executable", ef.Type)
		}
		if ef.OSABI != elf.ELFOSABI_NONE && ef.OSABI != elf.ELFOSABI_LINUX {
			return fmt.Errorf("wrong ELF OS ABI %s, want Linux", ef.OSABI)
		}
		wantMachine, ok := expectedELFMachine(targetArch)
		if !ok {
			return fmt.Errorf("unsupported linux architecture %q", targetArch)
		}
		if ef.Machine != wantMachine {
			return fmt.Errorf("wrong linux executable architecture: got %s, want %s (%s)", ef.Machine, wantMachine, targetArch)
		}
		return nil

	case "darwin":
		wantCPU, ok := expectedMachOCPU(targetArch)
		if !ok {
			return fmt.Errorf("unsupported darwin architecture %q", targetArch)
		}
		if mf, err := macho.NewFile(r); err == nil {
			defer mf.Close()
			if mf.Type != macho.TypeExec {
				return fmt.Errorf("staged Mach-O file type %s is not executable", mf.Type)
			}
			if mf.Cpu != wantCPU {
				return fmt.Errorf("wrong darwin executable architecture: got %s, want %s (%s)", mf.Cpu, wantCPU, targetArch)
			}
			return nil
		}
		fat, err := macho.NewFatFile(r)
		if err != nil {
			return fmt.Errorf("staged file is not a valid darwin/%s Mach-O executable: %w", targetArch, err)
		}
		defer fat.Close()
		for _, arch := range fat.Arches {
			if arch.File != nil && arch.File.Type == macho.TypeExec && arch.Cpu == wantCPU {
				return nil
			}
		}
		return fmt.Errorf("wrong darwin executable architecture: universal binary lacks %s slice", targetArch)

	default:
		return fmt.Errorf("unsupported target platform %s/%s", targetOS, targetArch)
	}
}

func expectedPEMachine(goarch string) (uint16, bool) {
	switch goarch {
	case "amd64":
		return pe.IMAGE_FILE_MACHINE_AMD64, true
	case "arm64":
		return pe.IMAGE_FILE_MACHINE_ARM64, true
	case "386":
		return pe.IMAGE_FILE_MACHINE_I386, true
	case "arm":
		return pe.IMAGE_FILE_MACHINE_ARMNT, true
	default:
		return 0, false
	}
}

func expectedELFMachine(goarch string) (elf.Machine, bool) {
	switch goarch {
	case "amd64":
		return elf.EM_X86_64, true
	case "arm64":
		return elf.EM_AARCH64, true
	case "386":
		return elf.EM_386, true
	case "arm":
		return elf.EM_ARM, true
	case "riscv64":
		return elf.EM_RISCV, true
	case "ppc64le":
		return elf.EM_PPC64, true
	case "s390x":
		return elf.EM_S390, true
	default:
		return 0, false
	}
}

func expectedMachOCPU(goarch string) (macho.Cpu, bool) {
	switch goarch {
	case "amd64":
		return macho.CpuAmd64, true
	case "arm64":
		return macho.CpuArm64, true
	default:
		return 0, false
	}
}

func probeEnv() []string {
	env := []string{
		NoInstallEnv + "=1",
		"BYSPACE_DISABLE_HOME_WORKSPACE=1",
	}
	if runtime.GOOS == "windows" {
		for _, key := range []string{"SystemRoot", "WINDIR"} {
			if val := strings.TrimSpace(os.Getenv(key)); val != "" {
				env = append(env, key+"="+val)
			}
		}
	}
	return env
}

func probeExecutableVersion(ctx context.Context, path string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, identityProbeTimeout)
	defer cancel()

	cmd := proc.CommandContext(probeCtx, path, "version")
	cmd.Env = probeEnv()
	cmd.Stdin = nil
	cmd.WaitDelay = identityProbeWaitDelay
	stdout := &limitedBuffer{limit: identityProbeMaxOutput}
	stderr := &limitedBuffer{limit: identityProbeMaxOutput}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	if err := cmd.Run(); err != nil {
		errText := strings.TrimSpace(stderr.buf.String())
		if errText != "" {
			return "", fmt.Errorf("version probe exited with %w (%s)", err, errText)
		}
		return "", fmt.Errorf("version probe exited with %w", err)
	}
	if stdout.truncated || stderr.truncated {
		return "", errors.New("version probe produced oversized output")
	}
	if errText := strings.TrimSpace(stderr.buf.String()); errText != "" {
		return "", fmt.Errorf("version probe wrote unexpected stderr: %q", errText)
	}
	raw := strings.TrimRight(stdout.buf.String(), "\r\n")
	if raw == "" {
		return "", errors.New("version probe returned empty output")
	}
	if strings.ContainsAny(raw, "\r\n") {
		return "", fmt.Errorf("version probe returned multi-line output %q", raw)
	}
	if strings.TrimSpace(raw) != raw {
		return "", fmt.Errorf("version probe returned unexpected whitespace %q", raw)
	}
	return raw, nil
}

type promotionOps struct {
	targetOS    string
	targetArch  string
	moveAside   func(exe string) (string, error)
	backupUnix  func(exe string) (string, error)
	promote     func(from, to string) error
	restore     func(from, to string) error
	verifyFinal func(ctx context.Context, path, version, sha256 string) (*StagedBinary, error)
	remove      func(path string) error
}

func defaultPromotionOps() promotionOps {
	return promotionOps{
		targetOS:   runtime.GOOS,
		targetArch: runtime.GOARCH,
		moveAside:  moveAside,
		backupUnix: backupPredecessorUnix,
		promote: func(from, to string) error {
			if runtime.GOOS == "windows" {
				return moveIn(from, to)
			}
			return os.Rename(from, to)
		},
		restore: func(from, to string) error {
			if runtime.GOOS == "windows" {
				return moveIn(from, to)
			}
			return os.Rename(from, to)
		},
		verifyFinal: VerifyBinary,
		remove:      os.Remove,
	}
}

func nextBackupPath(exe string) string {
	name := exe + ".old"
	for n := 2; ; n++ {
		if _, err := os.Lstat(name); errors.Is(err, fs.ErrNotExist) {
			return name
		}
		name = fmt.Sprintf("%s.old-%d", exe, n)
	}
}

func backupPredecessorUnix(exe string) (string, error) {
	backup := nextBackupPath(exe)
	if err := os.Link(exe, backup); err == nil {
		return backup, nil
	}
	src, err := os.Open(exe)
	if err != nil {
		return "", fmt.Errorf("open current executable %s for backup: %w", exe, err)
	}
	defer src.Close()
	mode := fs.FileMode(0o755)
	if info, statErr := src.Stat(); statErr == nil && info.Mode().Perm() != 0 {
		mode = info.Mode().Perm()
	}
	dst, err := os.OpenFile(backup, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return "", fmt.Errorf("create predecessor backup %s: %w", backup, err)
	}
	_, copyErr := io.Copy(dst, src)
	if copyErr == nil {
		copyErr = dst.Sync()
	}
	if closeErr := dst.Close(); copyErr == nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		_ = os.Remove(backup)
		return "", fmt.Errorf("copy current executable to %s: %w", backup, copyErr)
	}
	return backup, nil
}

// InstallVerifiedBinary verifies that staged still holds the exact verified artifact,
// keeps a recoverable predecessor until the promoted binary is confirmed usable at exe,
// restores the predecessor if promotion or post-promotion verification fails, and returns
// actionable recovery information if automatic restoration fails.
func InstallVerifiedBinary(ctx context.Context, staged *StagedBinary, exe string) error {
	stageInstallMu.Lock()
	defer stageInstallMu.Unlock()
	return installVerifiedBinaryWith(ctx, staged, exe, defaultPromotionOps())
}

func installVerifiedBinaryWith(ctx context.Context, staged *StagedBinary, exe string, ops promotionOps) error {
	if staged == nil || staged.Path == "" || staged.Version == "" || !isSHA256Hex(staged.SHA256) {
		return errors.New("refusing promotion: missing verified staging receipt")
	}
	if staged.OS != ops.targetOS || staged.Arch != ops.targetArch {
		return fmt.Errorf("refusing promotion: verified target %s/%s does not match host %s/%s", staged.OS, staged.Arch, ops.targetOS, ops.targetArch)
	}
	if exe == "" {
		return errors.New("refusing promotion: empty target executable path")
	}
	if sameFile(staged.Path, exe) {
		return errors.New("refusing promotion: staged path and target executable refer to the same file")
	}

	// Re-verify the exact staged bytes under lock right before touching the working executable.
	currentStageInfo, err := verifyStaticBinaryFile(staged.Path, staged.Version, staged.SHA256, ops.targetOS, ops.targetArch)
	if err != nil {
		_ = ops.remove(staged.Path)
		return fmt.Errorf("staged executable failed pre-promotion check: %w", err)
	}
	if staged.info != nil && !sameStagedSnapshot(staged.info, currentStageInfo) {
		_ = ops.remove(staged.Path)
		return fmt.Errorf("refusing update %s: staged executable changed before promotion", staged.Version)
	}

	var backup, previousSHA256 string
	if _, statErr := os.Lstat(exe); statErr == nil {
		previousSHA256 = fileSHA256(exe)
		if previousSHA256 == "" {
			return fmt.Errorf("cannot verify rollback image at %s", exe)
		}
		if ops.targetOS == "windows" {
			backup, err = ops.moveAside(exe)
		} else {
			backup, err = ops.backupUnix(exe)
		}
		if err != nil {
			return fmt.Errorf("preserve previous executable before promotion: %w", err)
		}
		if fileSHA256(backup) != previousSHA256 {
			if ops.targetOS != "windows" {
				_ = ops.remove(backup)
			}
			return fmt.Errorf("predecessor backup at %s did not match previous executable digest", backup)
		}
	} else if !errors.Is(statErr, fs.ErrNotExist) {
		return fmt.Errorf("inspect target executable %s: %w", exe, statErr)
	}

	restorePredecessor := func(cause error) error {
		if backup == "" {
			return cause
		}
		// If a failed candidate currently occupies exe, move it aside before restoring so the
		// verified predecessor at backup is never overwritten or removed before recovery completes.
		var failedCopy string
		if _, err := os.Lstat(exe); err == nil {
			if ops.targetOS != "windows" && fileSHA256(exe) == previousSHA256 {
				_ = ops.remove(backup)
				return fmt.Errorf("update %s promotion failed (%w); previous executable at %s remained unchanged", staged.Version, cause, exe)
			}
			failedCopy = nextFailedPath(exe)
			if moveErr := os.Rename(exe, failedCopy); moveErr != nil {
				if ops.targetOS == "windows" {
					return &PromotionRecoveryError{
						TargetPath:     exe,
						BackupPath:     backup,
						PreviousSHA256: previousSHA256,
						PromoteErr:     cause,
						RestoreErr:     fmt.Errorf("move failed candidate aside from %s: %w", exe, moveErr),
					}
				}
				failedCopy = ""
			}
		}
		if restoreErr := ops.restore(backup, exe); restoreErr != nil {
			return &PromotionRecoveryError{
				TargetPath:     exe,
				BackupPath:     backup,
				PreviousSHA256: previousSHA256,
				PromoteErr:     cause,
				RestoreErr:     restoreErr,
			}
		}
		if got := fileSHA256(exe); got != previousSHA256 {
			return &PromotionRecoveryError{
				TargetPath:     exe,
				BackupPath:     backup,
				PreviousSHA256: previousSHA256,
				PromoteErr:     cause,
				RestoreErr:     fmt.Errorf("restored executable SHA-256 mismatch (got %q, want %s)", got, previousSHA256),
			}
		}
		if failedCopy != "" {
			_ = ops.remove(failedCopy)
		}
		return fmt.Errorf("update %s promotion failed (%w); restored verified previous executable at %s", staged.Version, cause, exe)
	}

	if err := ops.promote(staged.Path, exe); err != nil {
		_ = ops.remove(staged.Path)
		return restorePredecessor(err)
	}

	// Confirm the promoted executable at its final path holds the exact bytes and runs cleanly
	// as the expected release before discarding the recoverable predecessor on Unix or issuing
	// a successor receipt.
	finalVerified, err := ops.verifyFinal(ctx, exe, staged.Version, staged.SHA256)
	if err != nil {
		return restorePredecessor(err)
	}
	if finalVerified == nil || finalVerified.Version != staged.Version || finalVerified.SHA256 != staged.SHA256 {
		return restorePredecessor(errors.New("promoted executable identity did not match verified artifact"))
	}

	// On Windows, keep backup (.old / .old-N) so OldImages retires it only after the successor
	// daemon is ready and earlier terminal workers have exited. On Unix, running processes keep
	// their open inode, so the backup can be removed once the verified successor is usable.
	if ops.targetOS != "windows" && backup != "" {
		_ = ops.remove(backup)
	}
	return nil
}

func nextFailedPath(exe string) string {
	name := exe + ".failed"
	for n := 2; ; n++ {
		if _, err := os.Lstat(name); errors.Is(err, fs.ErrNotExist) {
			return name
		}
		name = fmt.Sprintf("%s.failed-%d", exe, n)
	}
}
