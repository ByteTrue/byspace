package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSetupChangeStatus(t *testing.T) {
	r, git, write := localReviewFixture(t)
	setup := func(v any) result { return result{"worktree": result{"setup": v}} }
	if setupChanged(r.Cwd, nil) || !setupChanged(r.Cwd, setup("fixture A")) {
		t.Fatal("missing config")
	}
	write("byspace.json", `{"worktree":{"setup":["fixture A","  "],"teardown":"fixture B"}}`)
	git("add", "byspace.json")
	if !setupChanged(r.Cwd, setup("fixture A")) {
		t.Fatal("staging does not commit")
	}
	git("commit", "-m", "fixture settings")
	if setupChanged(r.Cwd, setup("fixture A")) || !setupChanged(r.Cwd, nil) || !setupChanged(r.Cwd, setup("fixture C")) {
		t.Fatal("only compare normalized setup against HEAD")
	}
	nested := filepath.Join(r.Cwd, "nested project")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	write("nested project/byspace.json", `{"worktree":{"setup":"nested"}}`)
	git("add", "nested project/byspace.json")
	git("commit", "-m", "nested fixture")
	if setupChanged(nested, setup("nested")) || !setupChanged(nested, setup("fixture A")) {
		t.Fatal("compare nested project, not parent")
	}
	if setupChanged(t.TempDir(), setup("fixture")) {
		t.Fatal("not a repository")
	}
}
