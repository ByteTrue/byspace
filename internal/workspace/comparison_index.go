package workspace

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type comparisonIndexKey struct{}

// WithComparisonIndex makes paths removed from the real index but present in
// both the base tree and working tree visible to Git's net worktree diff.
func WithComparisonIndex(ctx context.Context, cwd, base string, untracked []string) (context.Context, func(), error) {
	const batchSize = 100
	var entries strings.Builder
	for start := 0; start < len(untracked); start += batchSize {
		args := []string{"--literal-pathspecs", "ls-tree", "-r", "-z", base, "--"}
		args = append(args, untracked[start:min(start+batchSize, len(untracked))]...)
		out, err := GitRawOutput(ctx, cwd, args...)
		if err != nil {
			return ctx, nil, err
		}
		entries.WriteString(out)
	}
	if entries.Len() == 0 {
		return ctx, func() {}, nil
	}

	path, err := GitRawOutput(ctx, cwd, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return ctx, nil, err
	}
	dir, err := os.MkdirTemp("", "byspace-comparison-index-")
	if err != nil {
		return ctx, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	index := filepath.Join(dir, "index")
	sourceTime, err := copyComparisonIndex(trimPullLineEnding(path), index)
	if err != nil && !os.IsNotExist(err) {
		cleanup()
		return ctx, nil, err
	}
	indexCtx := context.WithValue(ctx, comparisonIndexKey{}, index)
	_, err = GitWithInput(indexCtx, cwd, entries.String(), "update-index", "-z", "--index-info")
	// A newer index would make a same-tick edit look clean to Git's stat check.
	if err == nil && !sourceTime.IsZero() {
		err = os.Chtimes(index, sourceTime, sourceTime)
	}
	if err != nil {
		cleanup()
		return ctx, nil, err
	}
	return indexCtx, cleanup, nil
}

func copyComparisonIndex(source, target string) (time.Time, error) {
	original, err := os.Open(source)
	if err != nil {
		return time.Time{}, err
	}
	defer original.Close()
	info, err := original.Stat()
	if err != nil {
		return time.Time{}, err
	}
	copy, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return time.Time{}, err
	}
	_, err = io.Copy(copy, original)
	closeErr := copy.Close()
	if err != nil {
		return time.Time{}, err
	}
	mtime := info.ModTime().Truncate(time.Second)
	if closeErr != nil {
		return time.Time{}, closeErr
	}
	return mtime, os.Chtimes(target, mtime, mtime)
}
