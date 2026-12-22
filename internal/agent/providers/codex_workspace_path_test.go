package providers

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil/codexfixture"
)

func TestProviderWorkspacePathKeepsDistinctPOSIXCase(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX filesystem case contract")
	}
	root := t.TempDir()
	upper, lower := filepath.Join(root, "Workspace"), filepath.Join(root, "workspace")
	for _, dir := range []string{upper, lower} {
		if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
			t.Fatal(err)
		}
	}
	upperInfo, err := os.Stat(upper)
	if err != nil {
		t.Fatal(err)
	}
	lowerInfo, err := os.Stat(lower)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(upperInfo, lowerInfo) {
		t.Skip("filesystem is case-insensitive")
	}
	if sameProviderPath(upper, lower) {
		t.Fatal("distinct case-sensitive workspace directories matched")
	}
}

func TestProviderWorkspacePathMissingHistoryUsesPlatformCase(t *testing.T) {
	root := t.TempDir()
	upper, lower := filepath.Join(root, "Missing"), filepath.Join(root, "missing")
	if got := sameProviderPath(upper, lower); got != (runtime.GOOS == "windows") {
		t.Fatalf("missing workspace case equality = %v on %s", got, runtime.GOOS)
	}
	if !sameProviderPath(upper, filepath.Join(root, "unused", "..", "Missing")) {
		t.Fatal("lexically equivalent historical workspace paths did not match")
	}
}

func TestCodexListingMatchesLinkedWorkspaceWithoutCrossingOwnership(t *testing.T) {
	root := t.TempDir()
	target, other, link := filepath.Join(root, "workspace"), filepath.Join(root, "other"), filepath.Join(root, "alias")
	for _, dir := range []string{target, other} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if runtime.GOOS == "windows" {
		command, err := exec.LookPath("cmd.exe")
		if err != nil {
			t.Fatal(err)
		}
		if !filepath.IsAbs(command) {
			t.Fatal("junction creator must be absolute")
		}
		info, err := os.Stat(command)
		if err != nil || !info.Mode().IsRegular() {
			t.Fatalf("invalid junction creator: %v", err)
		}
		argv := []string{"/d", "/c", "mklink", "/J", link, target}
		for _, arg := range argv {
			if strings.TrimSpace(arg) == "" {
				t.Fatal("blank junction argv")
			}
		}
		if output, err := exec.Command(command, argv...).CombinedOutput(); err != nil {
			t.Fatalf("create owned workspace junction: %v: %s", err, output)
		}
	} else if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	// Qualify the fixture using filesystem identity, not the helper under test.
	targetInfo, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	linkInfo, err := os.Stat(link)
	if err != nil {
		t.Fatal(err)
	}
	if !targetInfo.IsDir() || !linkInfo.IsDir() || !os.SameFile(targetInfo, linkInfo) {
		t.Fatal("owned workspace link does not resolve to the intended directory")
	}
	for _, tc := range []struct{ name, requested, listed string }{
		{"link request", link, target}, {"link metadata", target, link},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peer := codexfixture.New(t, "", []map[string]any{
				{"id": "linked", "cwd": tc.listed, "modelProvider": "byspace:work-codex"},
				{"id": "different-directory", "cwd": other, "modelProvider": "byspace:work-codex"},
				{"id": "different-instance", "cwd": tc.listed, "modelProvider": "byspace:other"},
			})
			rows, err := ListCodexSessions(context.Background(), LaunchConfig{Provider: "work-codex", CommandOverride: peer.Command[0], ProviderConfig: peer.Config("work-codex"), Cwd: tc.requested, Env: []string{"CODEX_HOME=" + peer.Home}}, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 1 || rows[0].ProviderHandleID != "linked" || rows[0].Provider != "work-codex" {
				t.Fatalf("linked workspace listing crossed a directory or instance: %#v", rows)
			}
		})
	}
}
