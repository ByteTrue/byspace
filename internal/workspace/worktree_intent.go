package workspace

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Worktree creation intent, ported from resolve-worktree-creation-intent.ts.
//
// The client says *what* it wants in three loosely coupled fields (`action`, `refName`,
// `checkoutSource`), and the combinations mean different things:
//
//	action=branch-off            new branch from refName (or the default branch)
//	action=checkout + refName    check out that existing branch
//	action=checkout + PR number  check out a change request
//	action omitted + PR number   the same, for clients that predate `action`
//
// Resolving that once, up front, keeps the git layer from growing a matrix of cases.

// IntentKind is what the caller asked for.
type IntentKind string

const (
	// IntentBranchOff creates a new branch from a base.
	IntentBranchOff IntentKind = "branch-off"
	// IntentCheckoutBranch checks out an existing branch.
	IntentCheckoutBranch IntentKind = "checkout-branch"
	// IntentCheckoutChangeRequest checks out a pull/merge request's head.
	IntentCheckoutChangeRequest IntentKind = "checkout-change-request"
)

// WorktreeIntent is the resolved plan.
type WorktreeIntent struct {
	Kind       IntentKind
	BaseBranch string // branch-off: where the new branch starts (display name)
	// BaseRef is the exact ref the worktree was cut from, e.g. "refs/remotes/upstream/main".
	// Recorded in the worktree metadata so a later diff uses the same base even if the remote's
	// default branch changes.
	BaseRef    string
	BranchName string // branch-off/checkout-branch: the local branch
	// ChangeRequest fields are set for IntentCheckoutChangeRequest.
	Forge               string
	ChangeRequestNumber int
	HeadRef             string
	BaseRefName         string
	UnverifiedHead      bool
	IsCrossRepository   bool
	HeadRepository      string
}

// MissingCheckoutTargetError mirrors the node error of the same name.
type MissingCheckoutTargetError struct{}

func (MissingCheckoutTargetError) Error() string {
	return `action "checkout" requires refName or checkoutSource`
}

// ForgeMismatchError reports a checkout source that belongs to a different forge.
type ForgeMismatchError struct {
	CheckoutSourceForge string
	WorkspaceForge      string
}

func (e ForgeMismatchError) Error() string {
	return fmt.Sprintf("checkout source is for %s, but this workspace resolved to %s",
		e.CheckoutSourceForge, e.WorkspaceForge)
}

// CheckoutSource is the structured change-request reference from the protocol.
type CheckoutSource struct {
	// Kind is `change_request`; carried for protocol fidelity and future kind values.
	Kind        string `json:"kind,omitempty"`
	Number      int    `json:"number"`
	Forge       string `json:"forge,omitempty"`
	ProjectPath string `json:"projectPath,omitempty"`
}

// WorktreeIntentInput is the subset of the request the resolver needs.
type WorktreeIntentInput struct {
	WorktreeSlug   string
	BranchName     string
	RefName        string
	Action         string // "branch-off" | "checkout" | ""
	CheckoutSource *CheckoutSource
}

// WorktreeIntentDeps is what the resolver needs from the environment.
type WorktreeIntentDeps struct {
	// Forge is the repository's resolved forge id ("github", "gitlab", "gitea").
	Forge string
	// DefaultBranch resolves the repository's default branch.
	DefaultBranch func(ctx context.Context, repoRoot string) (string, error)
	// ChangeRequestTarget resolves a PR/MR head. nil uses the real forge CLI; a test that asserts
	// how a structure field turns into an intent passes a stub instead of depending on `gh` being
	// installed and authenticated.
	ChangeRequestTarget func(ctx context.Context, forge, repoCwd string, number int) (ChangeRequestCheckoutTarget, error)
}

// changeRequestTarget applies the injected resolver, defaulting to the forge CLI.
func (deps WorktreeIntentDeps) changeRequestTarget(ctx context.Context, repoRoot string, number int) (ChangeRequestCheckoutTarget, error) {
	if deps.ChangeRequestTarget != nil {
		return deps.ChangeRequestTarget(ctx, deps.Forge, repoRoot, number)
	}
	return ResolveChangeRequestCheckoutTarget(ctx, deps.Forge, repoRoot, number)
}

// ResolveWorktreeIntent turns the request fields into one intent.
func ResolveWorktreeIntent(ctx context.Context, input WorktreeIntentInput, repoRoot string, deps WorktreeIntentDeps) (WorktreeIntent, error) {
	branchName := input.BranchName
	if branchName == "" {
		branchName = strings.TrimSpace(input.WorktreeSlug)
	}
	refName := input.RefName

	changeRequest, err := resolveInputChangeRequest(input, deps.Forge)
	if err != nil {
		return WorktreeIntent{}, err
	}

	if input.Action == "branch-off" {
		if changeRequest != nil {
			crIntent, err := resolveChangeRequestIntent(ctx, refName, *changeRequest, repoRoot, deps)
			if err != nil {
				return WorktreeIntent{}, err
			}
			baseName := crIntent.BaseRefName
			if !crIntent.IsCrossRepository && crIntent.HeadRef != "" {
				baseName = crIntent.HeadRef
			}
			crIntent.Kind = IntentBranchOff
			crIntent.BranchName = branchName
			crIntent.BaseBranch = baseName
			crIntent.BaseRef = resolveBaseRef(baseName)
			return crIntent, nil
		}
		base := refName
		if base == "" {
			resolved, err := deps.DefaultBranch(ctx, repoRoot)
			if err != nil {
				return WorktreeIntent{}, err
			}
			base = resolved
		}
		return WorktreeIntent{Kind: IntentBranchOff, BaseBranch: base, BaseRef: resolveBaseRef(base), BranchName: branchName}, nil
	}

	if input.Action == "checkout" {
		if changeRequest != nil {
			return resolveChangeRequestIntent(ctx, refName, *changeRequest, repoRoot, deps)
		}
		if refName == "" {
			return WorktreeIntent{}, MissingCheckoutTargetError{}
		}
		return WorktreeIntent{Kind: IntentCheckoutBranch, BranchName: refName}, nil
	}

	// No action: a change request still wins, then a plain ref, then the default branch.
	if changeRequest != nil {
		return resolveChangeRequestIntent(ctx, refName, *changeRequest, repoRoot, deps)
	}
	if refName != "" {
		return WorktreeIntent{
			Kind: IntentBranchOff, BaseBranch: refName, BaseRef: resolveBaseRef(refName), BranchName: branchName,
		}, nil
	}
	resolved, err := deps.DefaultBranch(ctx, repoRoot)
	if err != nil {
		return WorktreeIntent{}, err
	}
	return WorktreeIntent{
		Kind: IntentBranchOff, BaseBranch: resolved, BaseRef: resolveBaseRef(resolved), BranchName: branchName,
	}, nil
}

// resolveInputChangeRequest picks the structured change-request reference.
func resolveInputChangeRequest(input WorktreeIntentInput, workspaceForge string) (*CheckoutSource, error) {
	source := input.CheckoutSource
	if source == nil || source.Number <= 0 {
		return nil, nil
	}
	if source.Forge != "" && workspaceForge != "" && source.Forge != workspaceForge {
		return nil, ForgeMismatchError{CheckoutSourceForge: source.Forge, WorkspaceForge: workspaceForge}
	}
	return source, nil
}

// resolveChangeRequestIntent resolves the head ref for a change request.
func resolveChangeRequestIntent(ctx context.Context, refName string, source CheckoutSource, repoRoot string, deps WorktreeIntentDeps) (WorktreeIntent, error) {
	// A client ref is a naming hint, never evidence of where the PR came from.
	target, err := deps.changeRequestTarget(ctx, repoRoot, source.Number)
	if err != nil {
		return WorktreeIntent{}, err
	}
	headRef := target.HeadRef
	if headRef == "" {
		headRef = refName
	}
	baseRefName := target.BaseRefName
	if baseRefName == "" {
		if resolved, err := deps.DefaultBranch(ctx, repoRoot); err == nil {
			baseRefName = resolved
		}
	}

	return WorktreeIntent{
		Kind:                IntentCheckoutChangeRequest,
		Forge:               deps.Forge,
		ChangeRequestNumber: source.Number,
		HeadRef:             headRef,
		BaseRefName:         baseRefName,
		UnverifiedHead:      target.UnverifiedHead,
		IsCrossRepository:   target.IsCrossRepository,
		HeadRepository:      target.HeadRepository,
	}, nil
}

// ChangeRequestCheckoutTarget is the forge-independent view of a PR/MR.
type ChangeRequestCheckoutTarget struct {
	HeadRef           string
	BaseRefName       string
	UnverifiedHead    bool
	IsCrossRepository bool
	HeadRepository    string
}

// CreateWorktreeFromIntent materialises a worktree for the resolved intent.
func CreateWorktreeFromIntent(ctx context.Context, repoCwd, worktreesBaseDir string, intent WorktreeIntent, slug string) (string, string, error) {
	return intent.Create(ctx, repoCwd, worktreesBaseDir, slug)
}

// Create retains the exact resolved source on the intent for metadata registration.
func (intent *WorktreeIntent) Create(ctx context.Context, repoCwd, worktreesBaseDir, slug string) (string, string, error) {
	switch intent.Kind {
	case IntentCheckoutBranch:
		return checkoutExistingBranch(ctx, repoCwd, worktreesBaseDir, slug, intent.BranchName)
	case IntentCheckoutChangeRequest:
		return checkoutChangeRequest(ctx, repoCwd, worktreesBaseDir, slug, *intent)
	default:
		if intent.ChangeRequestNumber > 0 {
			return branchOffChangeRequest(ctx, repoCwd, worktreesBaseDir, slug, *intent)
		}
		var path, branch string
		err := WithCheckoutMutation(ctx, repoCwd, func() error {
			start := intent.BaseBranch
			// Workspace branch-off requests carry a base ref. Agent launch plans
			// can instead start at HEAD or a private pull-request ref.
			if intent.BaseRef != "" {
				base, err := ResolveBranchRef(ctx, repoCwd, start)
				// Older callers send origin/name. A literal local branch with
				// that spelling still wins over the remote shorthand.
				if errors.Is(err, errBranchNotFound) && strings.HasPrefix(start, "origin/") {
					base, err = ResolveBranchRef(ctx, repoCwd, "refs/remotes/"+start)
				}
				if err != nil {
					return err
				}
				intent.BaseRef = base.Ref
				start = base.SHA
			}
			var err error
			path, branch, err = createWorktree(ctx, repoCwd, worktreesBaseDir, slug, intent.BranchName, start)
			return err
		})
		return path, branch, err
	}
}

// Worktree wire error codes, ported from worktree-errors.ts.
//
// The client switches on these to offer the right next step: a branch already checked out means
// "pick another name", an unknown branch means "fetch first". Go previously answered with one
// generic code, so every failure looked the same.
const (
	WorktreeErrBranchAlreadyCheckedOut = "branch_already_checked_out"
	WorktreeErrMissingCheckoutTarget   = "missing_checkout_target"
	WorktreeErrUnknownBranch           = "unknown_branch"
	WorktreeErrUnknown                 = "unknown"
)

// ToWorktreeWireError classifies a worktree creation failure.
//
// Classification is by git's own wording rather than typed errors: the git layer returns plain
// errors from a dozen call sites, and threading a typed error through all of them would be a
// larger change than the information is worth.
func ToWorktreeWireError(err error) (code, message string) {
	if err == nil {
		return WorktreeErrUnknown, ""
	}
	message = err.Error()
	lowered := strings.ToLower(message)

	var missing MissingCheckoutTargetError
	if errors.As(err, &missing) {
		return WorktreeErrMissingCheckoutTarget, message
	}
	switch {
	case strings.Contains(lowered, "already checked out"),
		strings.Contains(lowered, "is already used by worktree"):
		return WorktreeErrBranchAlreadyCheckedOut, message
	case strings.Contains(lowered, "invalid reference"),
		strings.Contains(lowered, "unknown revision"),
		strings.Contains(lowered, "not a valid object name"),
		strings.Contains(lowered, "did not match any"):
		return WorktreeErrUnknownBranch, message
	default:
		return WorktreeErrUnknown, message
	}
}

// resolveBaseRef expands a branch name into the ref it actually points at.
//
// Recorded in the worktree metadata so a later diff uses the same base: "main" is ambiguous
// between the local branch, origin/main and upstream/main, and the remote default branch can
// change after the worktree was created.
func resolveBaseRef(branch string) string {
	name := strings.TrimSpace(branch)
	if name == "" {
		return ""
	}
	if strings.HasPrefix(name, "refs/") {
		return name
	}
	// A remote-tracking name is what a cut-from-remote worktree actually branched from.
	name = strings.TrimPrefix(name, "origin/")
	return "refs/remotes/origin/" + name
}
