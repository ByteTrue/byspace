package selfupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil/updatefixture"
)

func serveReleasePayload(t *testing.T, version string, payload []byte) *Release {
	t.Helper()
	sum := sha256.Sum256(payload)
	sumHex := hex.EncodeToString(sum[:])
	assetName := BinaryAsset()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/feed":
			_ = json.NewEncoder(w).Encode(Release{
				Version: version,
				URL:     "https://example.invalid/releases/v" + version,
				Assets: map[string]Asset{
					assetName: {
						URL:    "http://" + r.Host + "/download/" + assetName,
						Size:   int64(len(payload)),
						SHA256: sumHex,
					},
				},
			})
		case "/download/" + assetName:
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("BYSPACE_UPDATE_FEED", srv.URL+"/feed")
	rel, err := Latest(context.Background())
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	return rel
}

func alternateOSAndArch() (wrongOS, wrongArch string) {
	wrongOS = "linux"
	if runtime.GOOS == "linux" {
		wrongOS = "windows"
	}
	wrongArch = "arm64"
	if runtime.GOARCH == "arm64" {
		wrongArch = "amd64"
	}
	return wrongOS, wrongArch
}

func TestStageVerifiedBinaryRejectsInvalidExecutablesBeforePromotion(t *testing.T) {
	predecessor := updatefixture.BySpaceBinary(t, "0.38.1")
	wrongProduct := updatefixture.WrongProductBinary(t, "0.38.2")
	wrongOS, wrongArch := alternateOSAndArch()
	wrongOSBinary := updatefixture.BySpaceBinaryFor(t, "0.38.2", wrongOS, runtime.GOARCH)
	wrongArchBinary := updatefixture.BySpaceBinaryFor(t, "0.38.2", runtime.GOOS, wrongArch)
	devBinary := updatefixture.BySpaceBinary(t, "dev")

	markerPath := filepath.Join(t.TempDir(), "wrong-product-executed")
	t.Setenv("BYSPACE_WRONG_PRODUCT_MARKER", markerPath)

	cases := []struct {
		name      string
		payload   []byte
		wantError string
	}{
		{
			name:      "16-byte plain text payload with valid checksum",
			payload:   []byte("not-a-real-bin!\n"),
			wantError: "not a valid",
		},
		{
			name:      "shell script masquerading as version 0.38.2",
			payload:   []byte("#!/bin/sh\necho 0.38.2\n"),
			wantError: "not a valid",
		},
		{
			name:      "wrong version 0.38.1 advertised as 0.38.2",
			payload:   predecessor,
			wantError: `reports version "0.38.1", want "0.38.2"`,
		},
		{
			name:      "unreleased dev binary advertised as 0.38.2",
			payload:   devBinary,
			wantError: `reports version "dev", want "0.38.2"`,
		},
		{
			name:      "wrong product executable for current OS and arch",
			payload:   wrongProduct,
			wantError: "wrong product executable",
		},
		{
			name:      "wrong OS BySpace binary",
			payload:   wrongOSBinary,
			wantError: "not a valid",
		},
		{
			name:      "wrong architecture BySpace binary",
			payload:   wrongArchBinary,
			wantError: "wrong",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			exe := filepath.Join(dir, updatefixture.ExecutableName())
			if err := os.WriteFile(exe, predecessor, 0o755); err != nil {
				t.Fatal(err)
			}
			rel := serveReleasePayload(t, "0.38.2", tc.payload)

			staged, err := StageVerifiedBinary(context.Background(), rel, exe)
			if err == nil {
				t.Fatalf("expected StageVerifiedBinary to reject %s, got %+v", tc.name, staged)
			}
			if !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantError)
			}
			if _, statErr := os.Lstat(exe + ".new"); !os.IsNotExist(statErr) {
				t.Fatalf("rejected staged file %s.new was not cleaned up: %v", exe, statErr)
			}
			gotBytes, err := os.ReadFile(exe)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(gotBytes, predecessor) {
				t.Fatalf("predecessor executable was modified on rejected stage")
			}
			updatefixture.AssertInstalledProductAndVersion(t, exe, "0.38.1")
		})
	}

	if _, err := os.Stat(markerPath); !os.IsNotExist(err) {
		t.Fatalf("wrong-product executable was executed before static product verification")
	}
}

func TestVerifyExecutableHeadersAcrossAllSupportedPlatforms(t *testing.T) {
	linuxAMD64 := updatefixture.BySpaceBinaryFor(t, "0.38.2", "linux", "amd64")
	darwinARM64 := updatefixture.BySpaceBinaryFor(t, "0.38.2", "darwin", "arm64")
	windowsAMD64 := updatefixture.BySpaceBinaryFor(t, "0.38.2", "windows", "amd64")
	windowsARM64 := updatefixture.BySpaceBinaryFor(t, "0.38.2", "windows", "arm64")

	for _, tc := range []struct {
		name      string
		data      []byte
		goos      string
		goarch    string
		wantError string
	}{
		{"linux/amd64 valid", linuxAMD64, "linux", "amd64", ""},
		{"darwin/arm64 valid", darwinARM64, "darwin", "arm64", ""},
		{"windows/amd64 valid", windowsAMD64, "windows", "amd64", ""},
		{"windows/arm64 valid", windowsARM64, "windows", "arm64", ""},
		{"linux ELF rejected on windows", linuxAMD64, "windows", "amd64", "not a valid windows/amd64 PE"},
		{"windows PE rejected on linux", windowsAMD64, "linux", "amd64", "not a valid linux/amd64 ELF"},
		{"darwin Mach-O rejected on linux", darwinARM64, "linux", "arm64", "not a valid linux/arm64 ELF"},
		{"windows arm64 rejected for amd64", windowsARM64, "windows", "amd64", "wrong windows executable architecture"},
		{"linux amd64 rejected for arm64", linuxAMD64, "linux", "arm64", "wrong linux executable architecture"},
		{"darwin arm64 rejected for amd64", darwinARM64, "darwin", "amd64", "wrong darwin executable architecture"},
		{"PE without Go buildinfo rejected", makeMinimalPE(2), "windows", "amd64", "not marked executable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := verifyExecutableHeadersAndProduct(bytes.NewReader(tc.data), "0.38.2", tc.goos, tc.goarch)
			if tc.wantError == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("err = %v, want substring %q", err, tc.wantError)
			}
		})
	}
}

func TestVerifyBinaryFailsClosedOnUnverifiableProbe(t *testing.T) {
	valid := updatefixture.BySpaceBinary(t, "0.38.2")
	sum := sha256.Sum256(valid)
	sumHex := hex.EncodeToString(sum[:])

	path := filepath.Join(t.TempDir(), updatefixture.ExecutableName())
	if err := os.WriteFile(path, valid, 0o755); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name      string
		probe     func(context.Context, string) (string, error)
		wantError string
	}{
		{
			name: "probe error",
			probe: func(context.Context, string) (string, error) {
				return "", errors.New("probe timed out")
			},
			wantError: "probe timed out",
		},
		{
			name: "probe returns empty",
			probe: func(context.Context, string) (string, error) {
				return "", nil
			},
			wantError: `reports version "", want "0.38.2"`,
		},
		{
			name: "probe returns wrong version",
			probe: func(context.Context, string) (string, error) {
				return "0.38.1", nil
			},
			wantError: `reports version "0.38.1", want "0.38.2"`,
		},
		{
			name: "probe returns unreleased dirty build",
			probe: func(context.Context, string) (string, error) {
				return "0.38.2-dirty", nil
			},
			wantError: `reports version "0.38.2-dirty", want "0.38.2"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := verifyBinary(context.Background(), path, "0.38.2", sumHex, runtime.GOOS, runtime.GOARCH, tc.probe); err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("err = %v, want substring %q", err, tc.wantError)
			}
		})
	}
}

func TestInstallVerifiedBinaryRejectsStagedFileTamperingBeforeTouchingPredecessor(t *testing.T) {
	predecessor := updatefixture.BySpaceBinary(t, "0.38.1")
	successor := updatefixture.BySpaceBinary(t, "0.38.2")

	dir := t.TempDir()
	exe := filepath.Join(dir, updatefixture.ExecutableName())
	if err := os.WriteFile(exe, predecessor, 0o755); err != nil {
		t.Fatal(err)
	}
	rel := serveReleasePayload(t, "0.38.2", successor)
	staged, err := StageVerifiedBinary(context.Background(), rel, exe)
	if err != nil {
		t.Fatalf("StageVerifiedBinary: %v", err)
	}

	// Mutate the staged file after verification and before promotion.
	if err := os.WriteFile(staged.Path, []byte("tampered-after-stage"), 0o755); err != nil {
		t.Fatal(err)
	}

	err = InstallVerifiedBinary(context.Background(), staged, exe)
	if err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("expected pre-promotion tamper error, got %v", err)
	}
	got, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, predecessor) {
		t.Fatalf("predecessor executable was altered despite pre-promotion tamper rejection")
	}
	updatefixture.AssertInstalledProductAndVersion(t, exe, "0.38.1")
}

func TestInstallVerifiedBinaryRestoresPredecessorOnFailedPromotionAndFailedFinalVerification(t *testing.T) {
	predecessor := updatefixture.BySpaceBinary(t, "0.38.1")
	successor := updatefixture.BySpaceBinary(t, "0.38.2")

	t.Run("failed promotion restores verified predecessor", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, updatefixture.ExecutableName())
		if err := os.WriteFile(exe, predecessor, 0o755); err != nil {
			t.Fatal(err)
		}
		rel := serveReleasePayload(t, "0.38.2", successor)
		staged, err := StageVerifiedBinary(context.Background(), rel, exe)
		if err != nil {
			t.Fatalf("StageVerifiedBinary: %v", err)
		}

		ops := defaultPromotionOps()
		ops.promote = func(from, to string) error {
			return errors.New("simulated promotion I/O error")
		}
		err = installVerifiedBinaryWith(context.Background(), staged, exe, ops)
		if err == nil || !strings.Contains(err.Error(), "simulated promotion I/O error") {
			t.Fatalf("err = %v, want promotion failure", err)
		}
		got, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, predecessor) {
			t.Fatalf("predecessor bytes were not restored after failed promotion")
		}
		updatefixture.AssertInstalledProductAndVersion(t, exe, "0.38.1")
	})

	t.Run("failed post-promotion verification restores verified predecessor", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, updatefixture.ExecutableName())
		if err := os.WriteFile(exe, predecessor, 0o755); err != nil {
			t.Fatal(err)
		}
		rel := serveReleasePayload(t, "0.38.2", successor)
		staged, err := StageVerifiedBinary(context.Background(), rel, exe)
		if err != nil {
			t.Fatalf("StageVerifiedBinary: %v", err)
		}

		ops := defaultPromotionOps()
		ops.verifyFinal = func(context.Context, string, string, string) (*StagedBinary, error) {
			return nil, errors.New("simulated post-promotion usability check failed")
		}
		err = installVerifiedBinaryWith(context.Background(), staged, exe, ops)
		if err == nil || !strings.Contains(err.Error(), "restored verified previous executable") {
			t.Fatalf("err = %v, want restored verified previous executable notice", err)
		}
		got, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, predecessor) {
			t.Fatalf("predecessor bytes were not restored after failed final verification")
		}
		updatefixture.AssertInstalledProductAndVersion(t, exe, "0.38.1")
	})

	t.Run("failed restoration preserves backup and surfaces visible recovery information", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, updatefixture.ExecutableName())
		if err := os.WriteFile(exe, predecessor, 0o755); err != nil {
			t.Fatal(err)
		}
		prevSum := sha256.Sum256(predecessor)
		prevHex := hex.EncodeToString(prevSum[:])
		rel := serveReleasePayload(t, "0.38.2", successor)
		staged, err := StageVerifiedBinary(context.Background(), rel, exe)
		if err != nil {
			t.Fatalf("StageVerifiedBinary: %v", err)
		}

		ops := defaultPromotionOps()
		ops.verifyFinal = func(context.Context, string, string, string) (*StagedBinary, error) {
			return nil, errors.New("promoted executable unusable")
		}
		ops.restore = func(from, to string) error {
			return errors.New("simulated restore permission denied")
		}
		err = installVerifiedBinaryWith(context.Background(), staged, exe, ops)
		var recErr *PromotionRecoveryError
		if !errors.As(err, &recErr) {
			t.Fatalf("err = %T (%v), want *PromotionRecoveryError", err, err)
		}
		if recErr.TargetPath != exe || recErr.BackupPath == "" || recErr.PreviousSHA256 != prevHex {
			t.Fatalf("unexpected recovery metadata: %+v", recErr)
		}
		msg := err.Error()
		for _, want := range []string{"recovery required", exe, recErr.BackupPath, prevHex, "simulated restore permission denied"} {
			if !strings.Contains(msg, want) {
				t.Fatalf("recovery error %q missing %q", msg, want)
			}
		}
		// The preserved backup must still hold the exact working predecessor executable.
		backupBytes, readErr := os.ReadFile(recErr.BackupPath)
		if readErr != nil {
			t.Fatalf("backup missing at %s: %v", recErr.BackupPath, readErr)
		}
		if !bytes.Equal(backupBytes, predecessor) {
			t.Fatalf("preserved backup bytes differ from predecessor")
		}
		updatefixture.AssertInstalledProductAndVersion(t, recErr.BackupPath, "0.38.1")
	})

	t.Run("unix promotion keeps recoverable backup until verified successor is usable", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, updatefixture.ExecutableName())
		if err := os.WriteFile(exe, predecessor, 0o755); err != nil {
			t.Fatal(err)
		}
		linuxTarget := updatefixture.BySpaceBinaryFor(t, "0.38.2", "linux", "amd64")
		sum := sha256.Sum256(linuxTarget)
		stagedPath := exe + ".new"
		if err := os.WriteFile(stagedPath, linuxTarget, 0o755); err != nil {
			t.Fatal(err)
		}
		info, err := os.Lstat(stagedPath)
		if err != nil {
			t.Fatal(err)
		}
		staged := &StagedBinary{
			Path:    stagedPath,
			Version: "0.38.2",
			SHA256:  hex.EncodeToString(sum[:]),
			OS:      "linux",
			Arch:    "amd64",
			info:    info,
		}

		sawBackupDuringFinalVerify := false
		ops := defaultPromotionOps()
		ops.targetOS = "linux"
		ops.targetArch = "amd64"
		ops.promote = os.Rename
		ops.restore = os.Rename
		ops.verifyFinal = func(_ context.Context, path, version, digest string) (*StagedBinary, error) {
			// Backup must still exist and match predecessor bytes while verifying the promoted binary.
			backupData, err := os.ReadFile(exe + ".old")
			if err != nil || !bytes.Equal(backupData, predecessor) {
				t.Fatalf("predecessor backup unavailable during final verification: %v", err)
			}
			sawBackupDuringFinalVerify = true
			return &StagedBinary{Path: path, Version: version, SHA256: digest, OS: "linux", Arch: "amd64"}, nil
		}

		if err := installVerifiedBinaryWith(context.Background(), staged, exe, ops); err != nil {
			t.Fatalf("unix promotion failed: %v", err)
		}
		if !sawBackupDuringFinalVerify {
			t.Fatal("final verification did not observe recoverable predecessor backup")
		}
		if _, err := os.Stat(exe + ".old"); !os.IsNotExist(err) {
			t.Fatalf("unix predecessor backup was not removed after verified successor became usable: %v", err)
		}
	})
}
