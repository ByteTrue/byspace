package workspace

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// BranchRef identifies a direct branch tip. Ref is fully qualified, Name is
// the local branch spelling, and SHA is the commit at resolution time.
type BranchRef struct {
	Ref, Name, SHA string
}

func ValidateBranchName(ctx context.Context, cwd, name string) error {
	// --branch expands @{-n} in a repository. Never interpret user input.
	if name == "" || name == "@" || strings.HasPrefix(name, "-") || strings.Contains(name, "@{") {
		return fmt.Errorf("invalid branch name %q", name)
	}
	if _, err := runGit(ctx, cwd, "check-ref-format", "--branch", name); err != nil {
		return fmt.Errorf("invalid branch name %q: %w", name, err)
	}
	return nil
}

var errBranchNotFound = errors.New("invalid reference")

// ResolveBranchRef requires an exact match for a fully qualified ref.
// A short name prefers a local branch, then a unique configured remote.
func ResolveBranchRef(ctx context.Context, cwd, input string) (BranchRef, error) {
	name := input
	var candidates []string
	switch {
	case strings.HasPrefix(input, "refs/heads/"):
		name = strings.TrimPrefix(input, "refs/heads/")
		candidates = []string{input}
	case strings.HasPrefix(input, "refs/remotes/"):
		remote, branch, ok := strings.Cut(strings.TrimPrefix(input, "refs/remotes/"), "/")
		if !ok || remote == "" {
			return BranchRef{}, fmt.Errorf("invalid reference %q", input)
		}
		name = branch
		candidates = []string{input}
	case strings.HasPrefix(input, "refs/"):
		return BranchRef{}, fmt.Errorf("invalid reference %q", input)
	default:
		candidates = []string{"refs/heads/" + name}
		remotes, err := runGit(ctx, cwd, "remote")
		if err != nil {
			return BranchRef{}, err
		}
		for _, remote := range strings.Fields(remotes) {
			candidates = append(candidates, "refs/remotes/"+remote+"/"+name)
		}
	}
	if err := ValidateBranchName(ctx, cwd, name); err != nil {
		return BranchRef{}, err
	}
	var found BranchRef
	for _, ref := range candidates {
		out, err := runGit(ctx, cwd, "for-each-ref", "--format=%(refname)%00%(symref)%00%(objecttype)%00%(objectname)", ref)
		if err != nil {
			return BranchRef{}, err
		}
		for line := range strings.SplitSeq(out, "\n") {
			fields := strings.Split(line, "\x00")
			if fields[0] != ref {
				continue
			}
			if len(fields) != 4 || fields[1] != "" || fields[2] != "commit" {
				return BranchRef{}, fmt.Errorf("invalid reference %q: expected a direct branch", ref)
			}
			if found.Ref != "" {
				return BranchRef{}, fmt.Errorf("branch %q has multiple remote-tracking refs", name)
			}
			found = BranchRef{Ref: ref, Name: name, SHA: fields[3]}
			if strings.HasPrefix(ref, "refs/heads/") {
				return found, nil
			}
		}
	}
	if found.Ref == "" {
		if _, err := runGit(ctx, cwd, "show-ref", "--verify", candidates[0]); err != nil {
			return BranchRef{}, fmt.Errorf("%w %q: %w", errBranchNotFound, input, err)
		}
		return BranchRef{}, fmt.Errorf("invalid reference %q", input)
	}
	return found, nil
}

var ErrDirtySwitch = errors.New("Cannot switch with uncommitted changes")

// SwitchBranch runs under the caller's repository gate. Recheck admission
// after resolving refs and status, immediately before running git switch.
func SwitchBranch(ctx context.Context, cwd, branch string, create bool, baseRef string, admit func() error) error {
	if err := ValidateBranchName(ctx, cwd, branch); err != nil {
		return err
	}
	dir, _, err := ResolveGitDirs(ctx, cwd)
	if err != nil {
		return err
	}
	if err := checkCheckoutIdle(dir); err != nil {
		return err
	}
	args := []string{"switch", "--no-guess", "--no-overwrite-ignore"}
	if create {
		base, err := ResolveBranchRef(ctx, cwd, baseRef)
		if err != nil {
			return err
		}
		args = append(args, "--no-track", "-c", branch, "--", base.SHA)
	} else {
		if baseRef != "" {
			return errors.New("baseRef requires branch creation")
		}
		target, err := ResolveBranchRef(ctx, cwd, branch)
		if err != nil {
			return err
		}
		if target.Name != branch {
			return fmt.Errorf("expected local branch name %q", target.Name)
		}
		if strings.HasPrefix(target.Ref, "refs/remotes/") {
			args = append(args, "--track", "-c", branch, "--", target.Ref)
		} else {
			args = append(args, "--", branch)
		}
	}
	status, err := runGit(ctx, cwd, "--no-optional-locks", "status", "--porcelain=v1", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return err
	}
	if admit != nil {
		if err := admit(); err != nil {
			return err
		}
	}
	if status != "" {
		return ErrDirtySwitch
	}
	if _, err := runGit(ctx, cwd, args...); err != nil {
		return err
	}
	_, err = VerifyWorktreeBranch(ctx, cwd, branch)
	return err
}
