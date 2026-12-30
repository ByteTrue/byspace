package workspace

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

func TestComparisonBaseMetadata(t *testing.T) {
	ctx := t.Context()
	repo := diffStatRepo(t)
	cwd := filepath.Join(t.TempDir(), "topic")
	gitOutput(t, repo, "worktree", "add", "-b", "topic", cwd)
	const name = "发布/#12\u00a0"
	local, remote := "refs/heads/"+name, "refs/remotes/origin/"+name
	gitOutput(t, cwd, "branch", name)
	if err := os.WriteFile(filepath.Join(cwd, "only-local"), []byte("added\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, cwd, "add", ".")
	gitOutput(t, cwd, "commit", "-m", "next")
	gitOutput(t, cwd, "update-ref", remote, "HEAD")
	meta := WorktreeMetadata{Version: 2, BaseRef: "refs/heads/main", BaseRefName: "main",
		UntrustedSource:           &store.UntrustedSource{Kind: "change_request", HeadRepository: "owner/repo"},
		ChangeRequestLookupTarget: &ChangeRequestLookupTarget{HeadRef: "head", ChangeRequestNumber: 7},
		FirstAgentBranchAutoName:  &BranchAutoName{Status: "pending", PlaceholderBranchName: "topic"}}
	if err := WriteWorktreeMetadata(cwd, meta); err != nil {
		t.Fatal(err)
	}
	dir, err := LinkedMetadataDir(ctx, cwd, repo)
	if err != nil {
		t.Fatal(err)
	}
	set := func(ref string) error {
		return WithCheckoutMutation(ctx, cwd, func() error {
			_, err := ComparisonBase(ctx, cwd, dir, &ref, ctx.Err)
			return err
		})
	}
	for _, ref := range []string{local, remote} {
		if err := set(ref); err != nil {
			t.Fatal(err)
		}
		meta.BaseRef, meta.BaseRefName, meta.BaseRefSelected = ref, name, true
		if got := ReadWorktreeMetadata(cwd); !reflect.DeepEqual(got, &meta) {
			t.Fatal(got)
		}
		if base, err := originPRBase(ctx, cwd, ""); err != nil || base != name {
			t.Fatal(base, err)
		}
		stat := GetCheckoutDiffStat(ctx, cwd)
		if ref == local && (stat == nil || stat.Additions != 1) || ref == remote && stat != nil {
			t.Errorf("wrong comparison for %s: %+v", ref, stat)
		}
	}
	// A removed remote must not trigger the fallback for legacy synthetic
	// origin refs, even when the same branch name exists locally.
	gitOutput(t, cwd, "remote", "remove", "origin")
	if got := ResolveDiffBaseRef(ctx, cwd); got != remote {
		t.Fatalf("missing selected ref changed to %q, want %q", got, remote)
	}
	if _, err := GetBaseDiff(ctx, cwd, "", false); err == nil {
		t.Fatal("comparison fell back after the selected remote disappeared")
	}
	path := worktreeMetadataFile(dir)
	read := func() string {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	before := read()
	gitOutput(t, cwd, "branch", "\u00a0")
	if set("refs/heads/\u00a0") == nil || read() != before {
		t.Fatal("saved a branch that would make worktree metadata unreadable")
	}
	for _, ref := range []string{"main", "refs/heads/missing", "refs/remotes/origin/HEAD", "refs/tags/main", "--help", "refs/heads/main~1"} {
		if set(ref) == nil || read() != before {
			t.Fatalf("accepted %q or changed metadata", ref)
		}
	}
	t.Run("write failure", func(t *testing.T) {
		if err := os.Chmod(filepath.Dir(path), 0500); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := os.Chmod(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
		}()
		if probe, err := os.CreateTemp(filepath.Dir(path), "probe"); err == nil {
			_ = probe.Close()
			t.Skip("directory remains writable on this platform")
		}
		if err := set(local); err == nil || read() != before {
			t.Error("write failure did not preserve original")
		}
	})
	for _, bad := range []string{"{", `{"version":99,"baseRefName":"main"}`, `{"version":2,"baseRefName":"main","untrustedSource":{}}`} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if set(local) == nil || read() != bad {
			t.Fatal("damaged metadata overwritten")
		}
	}
}

func TestCheckoutComparisonUsesEffectiveBase(t *testing.T) {
	ctx := t.Context()
	repo := diffStatRepo(t)
	gitOutput(t, repo, "remote", "remove", "origin")
	gitOutput(t, repo, "branch", "topic")
	cwd, _, err := CreateWorktreeFromIntent(ctx, repo, t.TempDir(), WorktreeIntent{Kind: IntentCheckoutBranch, BranchName: "topic"}, "attach")
	if err != nil {
		t.Fatal(err)
	}
	gitOutput(t, cwd, "commit", "--allow-empty", "-m", "topic work")
	if err := WriteWorktreeMetadata(cwd, WorktreeMetadata{Version: 2, BaseRefName: "topic"}); err != nil {
		t.Fatal(err)
	}
	dir, err := LinkedMetadataDir(ctx, cwd, repo)
	if err != nil {
		t.Fatal(err)
	}
	base, err := ComparisonBase(ctx, cwd, dir, nil, ctx.Err)
	if err != nil || base.Name != "main" || ResolveDiffBaseRef(ctx, cwd) != "main" {
		t.Fatalf("checkout comparison %+v, %v", base, err)
	}
}
