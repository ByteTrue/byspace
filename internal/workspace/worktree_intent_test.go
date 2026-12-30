package workspace

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"testing"
)

func defaultMain(context.Context, string) (string, error) { return "main", nil }

// The client says what it wants across three loosely coupled fields; each combination has a
// different meaning, and reading only refName collapses them all into "branch off refName".
func TestResolveWorktreeIntent(t *testing.T) {
	deps := WorktreeIntentDeps{Forge: "github", DefaultBranch: defaultMain, ChangeRequestTarget: func(context.Context, string, string, int) (ChangeRequestCheckoutTarget, error) {
		return ChangeRequestCheckoutTarget{HeadRef: "pr-head", BaseRefName: "main"}, nil
	}}

	cases := []struct {
		name  string
		input WorktreeIntentInput
		want  WorktreeIntent
	}{
		{
			name:  "bare request branches off the default",
			input: WorktreeIntentInput{WorktreeSlug: "feat-x"},
			want:  WorktreeIntent{Kind: IntentBranchOff, BaseBranch: "main", BranchName: "feat-x"},
		},
		{
			name:  "refName becomes the base",
			input: WorktreeIntentInput{WorktreeSlug: "feat-x", RefName: "develop"},
			want:  WorktreeIntent{Kind: IntentBranchOff, BaseBranch: "develop", BranchName: "feat-x"},
		},
		{
			name:  "explicit branch-off wins over refName shape",
			input: WorktreeIntentInput{WorktreeSlug: "feat-x", RefName: "release", Action: "branch-off"},
			want:  WorktreeIntent{Kind: IntentBranchOff, BaseBranch: "release", BranchName: "feat-x"},
		},
		{
			name:  "checkout with refName checks out that branch",
			input: WorktreeIntentInput{RefName: "existing", Action: "checkout"},
			want:  WorktreeIntent{Kind: IntentCheckoutBranch, BranchName: "existing"},
		},
		{
			name: "structured checkoutSource resolves a change-request checkout",
			input: WorktreeIntentInput{
				CheckoutSource: &CheckoutSource{Kind: "change_request", Number: 9},
				RefName:        "pr-head",
			},
			want: WorktreeIntent{
				Kind: IntentCheckoutChangeRequest, Forge: "github", ChangeRequestNumber: 9,
				HeadRef: "pr-head", BaseRefName: "main",
			},
		},
	}

	for _, tc := range cases {
		got, err := ResolveWorktreeIntent(context.Background(), tc.input, "/repo", deps)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got.Kind != tc.want.Kind || got.BaseBranch != tc.want.BaseBranch ||
			got.BranchName != tc.want.BranchName || got.HeadRef != tc.want.HeadRef ||
			got.BaseRefName != tc.want.BaseRefName || got.ChangeRequestNumber != tc.want.ChangeRequestNumber {
			t.Fatalf("%s: got %+v want %+v", tc.name, got, tc.want)
		}
	}
}

// "checkout" with nothing to check out is an error, not a silent branch-off.
func TestResolveWorktreeIntentMissingCheckoutTarget(t *testing.T) {
	deps := WorktreeIntentDeps{Forge: "github", DefaultBranch: defaultMain}
	_, err := ResolveWorktreeIntent(context.Background(),
		WorktreeIntentInput{Action: "checkout"}, "/repo", deps)
	var missing MissingCheckoutTargetError
	if !errors.As(err, &missing) {
		t.Fatalf("expected MissingCheckoutTargetError, got %v", err)
	}
}

// A change request belonging to a different forge cannot be checked out here.
func TestResolveWorktreeIntentForgeMismatch(t *testing.T) {
	deps := WorktreeIntentDeps{Forge: "gitlab", DefaultBranch: defaultMain}
	_, err := ResolveWorktreeIntent(context.Background(), WorktreeIntentInput{
		CheckoutSource: &CheckoutSource{Kind: "change_request", Number: 3, Forge: "github"},
	}, "/repo", deps)
	var mismatch ForgeMismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("expected ForgeMismatchError, got %v", err)
	}
	if mismatch.CheckoutSourceForge != "github" || mismatch.WorkspaceForge != "gitlab" {
		t.Fatalf("mismatch fields: %+v", mismatch)
	}
}

// BaseRef is recorded so a later diff uses the same base even if the remote's default branch
// changes. Every branch-off path must set it, not just the explicit action.
func TestResolveWorktreeIntentSetsBaseRefOnEveryBranchOffPath(t *testing.T) {
	deps := WorktreeIntentDeps{Forge: "github", DefaultBranch: defaultMain}
	cases := []WorktreeIntentInput{
		{WorktreeSlug: "a"},                     // default branch
		{WorktreeSlug: "b", RefName: "develop"}, // explicit base
		{WorktreeSlug: "c", Action: "branch-off"},
	}
	for _, input := range cases {
		got, err := ResolveWorktreeIntent(context.Background(), input, "/repo", deps)
		if err != nil {
			t.Fatalf("%+v: %v", input, err)
		}
		if got.Kind != IntentBranchOff {
			continue
		}
		if got.BaseRef == "" {
			t.Fatalf("%+v: BaseRef must be set for every branch-off", input)
		}
	}
}

func TestCreateWorktreeFromIntentUsesResolvedBranchName(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "Tester")
	run("config", "user.email", "tester@example.com")
	if res := WriteFile(repo, "README.md", "# Test\n", "", ""); res.Status != "written" {
		t.Fatalf("write failed: %+v", res)
	}
	run("add", "README.md")
	run("commit", "-m", "initial")
	run("branch", "existing-feature")

	wtBase := t.TempDir()
	deps := WorktreeIntentDeps{DefaultBranch: defaultMain}

	branchOffIntent, err := ResolveWorktreeIntent(ctx, WorktreeIntentInput{
		Action:       "branch-off",
		RefName:      "main",
		BranchName:   "feat/explicit-branch",
		WorktreeSlug: "wt-dir-slug",
	}, repo, deps)
	if err != nil {
		t.Fatalf("ResolveWorktreeIntent(branch-off): %v", err)
	}
	wtPath, branch, err := CreateWorktreeFromIntent(ctx, repo, wtBase, branchOffIntent, "wt-dir-slug")
	if err != nil {
		t.Fatalf("CreateWorktreeFromIntent(branch-off): %v", err)
	}
	if branch != "feat/explicit-branch" {
		t.Fatalf("branch = %q, want feat/explicit-branch", branch)
	}
	if filepath.Base(wtPath) != "wt-dir-slug" {
		t.Fatalf("wtPath = %q, want dir slug wt-dir-slug", wtPath)
	}
	if cur, curErr := runGit(ctx, wtPath, "branch", "--show-current"); curErr != nil || cur != "feat/explicit-branch" {
		t.Fatalf("checked out branch = %q (%v), want feat/explicit-branch", cur, curErr)
	}

	checkoutIntent, err := ResolveWorktreeIntent(ctx, WorktreeIntentInput{
		Action:       "checkout",
		RefName:      "existing-feature",
		WorktreeSlug: "wt-existing-slug",
	}, repo, deps)
	if err != nil {
		t.Fatalf("ResolveWorktreeIntent(checkout): %v", err)
	}
	checkoutPath, checkoutBranch, err := CreateWorktreeFromIntent(ctx, repo, wtBase, checkoutIntent, "wt-existing-slug")
	if err != nil {
		t.Fatalf("CreateWorktreeFromIntent(checkout): %v", err)
	}
	if checkoutBranch != "existing-feature" {
		t.Fatalf("checkout branch = %q, want existing-feature", checkoutBranch)
	}
	if cur, curErr := runGit(ctx, checkoutPath, "branch", "--show-current"); curErr != nil || cur != "existing-feature" {
		t.Fatalf("checked out existing branch = %q (%v), want existing-feature", cur, curErr)
	}
}

func TestChangeRequestRefHintPreservesFork(t *testing.T) {
	for _, action := range []string{"checkout", "branch-off"} {
		intent, err := ResolveWorktreeIntent(t.Context(), WorktreeIntentInput{Action: action, RefName: "topic", CheckoutSource: &CheckoutSource{Number: 42}}, t.TempDir(), WorktreeIntentDeps{Forge: "github", DefaultBranch: defaultMain, ChangeRequestTarget: func(context.Context, string, string, int) (ChangeRequestCheckoutTarget, error) {
			return ChangeRequestCheckoutTarget{HeadRef: "topic", BaseRefName: "main", IsCrossRepository: true, HeadRepository: "fork/repo"}, nil
		}})
		if err != nil || !intent.IsCrossRepository || intent.HeadRepository != "fork/repo" {
			t.Fatalf("%s: %+v %v", action, intent, err)
		}
	}
}

func TestBranchOffOriginShorthand(t *testing.T) {
	ctx := t.Context()
	repo := diffStatRepo(t)
	gitOutput(t, repo, "update-ref", "refs/remotes/origin/release/next", "HEAD")
	gitOutput(t, repo, "commit", "--allow-empty", "-m", "local")
	for _, tc := range []struct{ branch, ref string }{{"from-remote", "refs/remotes/origin/release/next"}, {"from-local", "refs/heads/origin/release/next"}} {
		if tc.branch == "from-local" {
			gitOutput(t, repo, "branch", "origin/release/next")
		}
		intent, err := ResolveWorktreeIntent(ctx, WorktreeIntentInput{RefName: "origin/release/next", WorktreeSlug: tc.branch}, repo, WorktreeIntentDeps{})
		if err != nil {
			t.Fatal(err)
		}
		cwd, _, err := intent.Create(ctx, repo, t.TempDir(), tc.branch)
		if err != nil {
			t.Fatal(err)
		}
		if intent.BaseRef != tc.ref || gitOutput(t, cwd, "rev-parse", "HEAD") != gitOutput(t, repo, "rev-parse", tc.ref) {
			t.Fatalf("wrong source: %+v", intent)
		}
	}
}
