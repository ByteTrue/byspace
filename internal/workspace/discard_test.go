package workspace

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil"
)

func TestDiscardPathsProtectsIndexAndLinkedParent(t *testing.T) {
	testutil.IsolateFileGit(t)
	root := t.TempDir()
	runGitTest(t, root, "init", "-b", "main")
	mergeGateWrite(t, root, "src/file", "old")
	runGitTest(t, root, "add", "src/file")
	runGitTest(t, root, "commit", "-qm", "base")
	runGitTest(t, root, "rm", "src/file")
	mergeGateWrite(t, root, "other/file", "sentinel")
	linkWorkspaceDir(t, root, "other", "src")

	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	before := read(".git/index")
	ref := mergeGateHead(t, root)
	for _, paths := range [][]string{nil, {}, {"src/file"}, {"src"}} {
		if err := DiscardPaths(t.Context(), root, paths); err == nil {
			t.Fatalf("accepted %q", paths)
		}
		if read(".git/index") != before || read("other/file") != "sentinel" || mergeGateHead(t, root) != ref {
			t.Fatalf("mutation after refusing %q", paths)
		}
	}
}
