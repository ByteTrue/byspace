package providers

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil/codexfixture"
)

func TestCodexListingMatchesLinkedWorkspaceWithoutCrossingOwnership(t *testing.T) {
	root := t.TempDir()
	target, other, link := filepath.Join(root, "workspace"), filepath.Join(root, "other"), filepath.Join(root, "alias")
	for _, dir := range []string{target, other} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	createProviderWorkspaceLink(t, target, link)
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
