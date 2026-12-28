package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil"
)

// Exercise the same linked checkout through the initial pane, commit view and
// both metadata readers. Inspect argv without installing any helper command.
func TestCheckoutPatchContract(t *testing.T) {
	testutil.IsolateFileGit(t)
	f := newMergeGateFixture(t)
	dir := f.source
	ctx := t.Context()
	f.commit(t, dir, "shared.txt", "base\n\nanchor\n\n", "before")
	mergeGateGit(t, dir, "branch", "review-base")
	head := f.commit(t, dir, "shared.txt", "committed\n\nanchor\n\n", "after")
	mergeGateWrite(t, dir, "shared.txt", "working\n\nanchor\n\n")
	mergeGateGit(t, dir, "config", "diff.suppressBlankEmpty", "true")
	mergeGateGit(t, dir, "config", "diff.noprefix", "true")
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("BYSPACE_GIT_TRACE_FILE", trace)

	check := func(view string, files []ParsedDiffFile, err error, old, next string) {
		t.Helper()
		if err != nil || len(files) != 1 || files[0].Path != "shared.txt" || len(files[0].Hunks) != 1 {
			t.Errorf("%s: %+v %v", view, files, err)
			return
		}
		h := files[0].Hunks[0]
		want := []DiffLine{{"header", "@@ -1,4 +1,4 @@"}, {"remove", old}, {"add", next}, {"context", ""}, {"context", "anchor"}, {"context", ""}}
		if !slices.Equal(h.Lines, want) {
			t.Errorf("%s lost line anchors: %#v", view, h.Lines)
		}
	}
	work, err := GetWorkingDiff(ctx, dir, true)
	check("working", work, err, "committed", "working")
	base, err := GetBaseDiff(ctx, dir, "review-base", false)
	check("base", base, err, "base", "committed")
	file, err := GetCommitFileDiff(ctx, dir, head, "shared.txt")
	if err != nil || file == nil {
		t.Fatalf("commit file: %+v %v", file, err)
	}
	check("commit", []ParsedDiffFile{*file}, nil, "base", "committed")
	prompt, err := GetDiffSummaryForPrompt(ctx, dir)
	if err != nil || !strings.Contains(prompt, "+working\n \n anchor\n ") {
		t.Errorf("commit prompt: %q %v", prompt, err)
	}
	pr, err := committedPRDiff(ctx, dir, "review-base", head)
	if err != nil || !strings.Contains(pr, "+committed\n \n anchor\n ") || strings.Contains(pr, "working") {
		t.Errorf("PR prompt: %q %v", pr, err)
	}

	data, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	var patches [][]string
	for line := range strings.Lines(string(data)) {
		var event struct{ Args []string }
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		if slices.Contains(event.Args, "diff") || slices.Contains(event.Args, "show") {
			patches = append(patches, event.Args)
		}
	}
	want := [][]string{{"diff", "-w", "HEAD"}, {"diff", "review-base...HEAD"}, {"show", "--format=", "--end-of-options", head, "--", "shared.txt"}, {"diff", "HEAD"}, {"diff", "refs/heads/review-base..." + head, "--"}}
	if len(patches) != len(want) {
		t.Fatalf("patch commands: %q", patches)
	}
	for i, command := range want {
		args := []string{"-c", "diff.suppressBlankEmpty=false", command[0], "--no-ext-diff", "--no-textconv", "--no-color", "--src-prefix=a/", "--dst-prefix=b/"}
		if !slices.Equal(patches[i], append(args, command[1:]...)) {
			t.Errorf("patch %d: %q", i, patches[i])
		}
	}
}
