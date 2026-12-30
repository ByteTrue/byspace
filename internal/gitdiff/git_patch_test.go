package gitdiff

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func TestLivePatchContract(t *testing.T) {
	testutil.IsolateFileGit(t)
	dir := gitRepo(t)
	git := func(args ...string) {
		t.Helper()
		if _, err := workspace.Git(t.Context(), dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	writeRepoFile(t, dir, "a.txt", "old\n\nanchor\n\n")
	git("commit", "-am", "context")
	writeRepoFile(t, dir, "a.txt", "new\n\nanchor\n\n")
	git("config", "diff.suppressBlankEmpty", "true")
	git("config", "diff.mnemonicPrefix", "true")
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("BYSPACE_GIT_TRACE_FILE", trace)
	result, _ := computeGit(t.Context(), Key{Cwd: dir, IgnoreWhitespace: true}, nil)
	if result.Err != nil || len(result.Files) != 1 || len(result.Files[0].Hunks) != 1 {
		t.Fatalf("comparison: %+v", result)
	}
	lines := result.Files[0].Hunks[0].Lines
	blank := workspace.DiffLine{Type: "context"}
	if len(lines) != 6 || lines[3] != blank || lines[4].Content != "anchor" || lines[5] != blank {
		t.Errorf("context: %+v", lines)
	}

	data, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	var diffs [][]string
	for line := range strings.Lines(string(data)) {
		var event struct{ Args []string }
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		if slices.Contains(event.Args, "diff") {
			diffs = append(diffs, event.Args)
		}
	}
	if len(diffs) != 2 {
		t.Fatalf("live commands: %q", diffs)
	}
	head, err := workspace.Git(t.Context(), dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	for i, tail := range [][]string{{"--raw", "-z", "-M", head}, {"-w", "-M", head, "--", ":(literal)a.txt"}} {
		args := []string{"-c", "diff.suppressBlankEmpty=false", "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--src-prefix=a/", "--dst-prefix=b/"}
		if !slices.Equal(diffs[i], append(args, tail...)) {
			t.Errorf("live command %d: %q", i, diffs[i])
		}
	}
}
