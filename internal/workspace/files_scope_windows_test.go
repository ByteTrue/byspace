package workspace

import (
	"testing"

	"github.com/ByteTrue/byspace/internal/proc"
)

func linkWorkspaceDir(t *testing.T, root, target, link string) {
	t.Helper()
	cmd := proc.CommandContext(t.Context(), "cmd.exe", "/d", "/c", "mklink", "/J", link, target)
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create junction: %v: %s", err, out)
	}
}
