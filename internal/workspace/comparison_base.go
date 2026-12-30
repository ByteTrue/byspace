package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/pathutil"
)

// LinkedMetadataDir verifies both directions of Git's worktree registration.
// A copied .git pointer must not redirect a metadata write to another checkout.
func LinkedMetadataDir(ctx context.Context, cwd, main string) (string, error) {
	invalid := errors.New("worktree registration changed")
	dir, common, err := ResolveGitDirs(ctx, cwd)
	if err != nil || filepath.Dir(dir) != filepath.Join(common, "worktrees") || !pathutil.AreEquivalent(filepath.Join(main, ".git"), common) {
		return "", invalid
	}
	entry := filepath.Join(cwd, ".git")
	info, err := os.Lstat(entry)
	if err != nil || !info.Mode().IsRegular() {
		return "", invalid
	}
	raw, err := os.ReadFile(filepath.Join(dir, "gitdir"))
	if err != nil {
		return "", invalid
	}
	back := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	if !filepath.IsAbs(back) {
		back = filepath.Join(dir, back)
	}
	if !pathutil.AreEquivalent(back, entry) {
		return "", invalid
	}
	path := worktreeMetadataFile(dir)
	physical, err := pathutil.CanonicalPath(path)
	if err != nil || physical != path {
		return "", errors.New("missing or redirected worktree metadata")
	}
	return dir, nil
}

func ComparisonRefs(ctx context.Context, cwd string) ([]string, error) {
	out, err := runGit(ctx, cwd, "for-each-ref", "--format=%(refname)%00%(symref)%00%(objecttype)", "refs/heads", "refs/remotes")
	if err != nil {
		return nil, err
	}
	refs := []string{}
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Split(line, "\x00")
		if len(fields) == 3 && fields[1] == "" && fields[2] == "commit" && utf8.ValidString(fields[0]) && BranchNameFromRef(fields[0]) != "HEAD" {
			refs = append(refs, fields[0])
		}
	}
	return refs, nil
}

// ComparisonBase reads the stored selection, or atomically replaces just the
// two base fields under the caller's repository gate. Keep extension fields.
func ComparisonBase(ctx context.Context, cwd, dir string, selection *string, admit func() error) (BranchRef, error) {
	var base BranchRef
	if selection != nil {
		if !strings.HasPrefix(*selection, "refs/heads/") && !strings.HasPrefix(*selection, "refs/remotes/") {
			return base, errors.New("expected a qualified branch ref")
		}
		var err error
		base, err = ResolveBranchRef(ctx, cwd, *selection)
		if err != nil {
			return BranchRef{}, errors.New("branch is missing or invalid")
		}
	}
	if selection == nil {
		if err := admit(); err != nil {
			return BranchRef{}, err
		}
	}
	path := worktreeMetadataFile(dir)
	raw, err := os.ReadFile(path)
	if err != nil {
		return BranchRef{}, errors.New("cannot read worktree metadata")
	}
	meta, err := parseWorktreeMetadata(raw)
	if err != nil || meta.UntrustedSource != nil && !meta.UntrustedSource.IsBlocked() {
		return BranchRef{}, errors.New("invalid worktree metadata")
	}
	if selection == nil {
		// An existing-branch checkout records its initial branch for display
		// only. Report the same default as Changes without persisting a choice.
		if meta.BaseRef == "" && meta.Version == 2 && meta.ChangeRequestLookupTarget == nil {
			return BranchRef{Name: resolveRepositoryBaseRef(ctx, cwd)}, nil
		}
		return BranchRef{Ref: meta.BaseRef, Name: meta.BaseRefName}, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return BranchRef{}, err
	}
	fields["baseRef"], _ = json.Marshal(base.Ref)
	fields["baseRefName"], _ = json.Marshal(base.Name)
	// Explicit selection must never use the legacy synthetic origin fallback.
	fields["baseRefSelected"] = json.RawMessage("true")
	data, err := json.MarshalIndent(fields, "", "  ")
	if err != nil {
		return BranchRef{}, err
	}
	saved, err := parseWorktreeMetadata(data)
	if err != nil || saved.BaseRef != base.Ref || saved.BaseRefName != base.Name {
		return BranchRef{}, errors.New("invalid comparison branch metadata")
	}
	if err := admit(); err != nil {
		return BranchRef{}, err
	}
	if err := home.WriteAtomic(path, append(data, '\n'), 0600); err != nil {
		return BranchRef{}, errors.New("cannot save worktree base")
	}
	return base, nil
}
