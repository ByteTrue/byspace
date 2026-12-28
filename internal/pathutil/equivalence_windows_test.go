package pathutil

import (
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/proc"
)

func TestJunctionDirectoryIdentity(t *testing.T) {
	real, sibling := t.TempDir(), t.TempDir()
	alias := filepath.Join(t.TempDir(), "junction")
	if out, err := proc.CommandContext(t.Context(), "cmd.exe", "/d", "/c", "mklink", "/J", alias, real).CombinedOutput(); err != nil {
		t.Fatalf("junction: %v %s", err, out)
	}
	for _, pair := range [][2]string{{real, alias}, {alias, real}} {
		matches := EquivalenceMatcher(pair[0])
		if !AreEquivalent(pair[0], pair[1]) || !matches(pair[1]) {
			t.Errorf("junction and target differ: equivalent=%v matcher=%v", AreEquivalent(pair[0], pair[1]), matches(pair[1]))
		}
		if AreEquivalent(pair[0], sibling) || matches(sibling) {
			t.Error("distinct sibling matched")
		}
	}
}
