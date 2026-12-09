package chief

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/ByteTrue/byspace/internal/proc"
)

const (
	// dreamCommitPrefix marks the commits a Dream run creates. Only those are offered as history
	// to list or to undo.
	dreamCommitPrefix = "dream:"
	// dreamCommitPeriodic is the subject of a commit made by a scheduled Dream run.
	dreamCommitPeriodic = "dream: periodic memory consolidation"
	// dreamCommitManual is the subject of a commit made by a run the user asked for.
	dreamCommitManual = "dream: manual run"
	// dreamRevertPrefix starts the subject of the commit that undoes a Dream commit.
	dreamRevertPrefix = "revert: undo "
	// memoryCommitAuthor is the identity every workspace repository commit carries.
	memoryCommitAuthor = "bychief"
	memoryCommitEmail  = "bychief@local"
)

// The workspace repository tracks the memory and nothing else: the long-term memory, the memory
// wiki, SOUL, the user profile and the Dream cursor. The journal, its cursor, the archive
// position, AGENTS.md, HEARTBEAT.md and the workspace skills stay on disk, untracked.
var (
	memoryContentPaths = []string{"SOUL.md", "USER.md", "memory/MEMORY.md"}
	memoryWikiPath     = "memory/wiki"
	memoryStatePaths   = []string{"memory/.dream_cursor"}
)

// MemoryTrackedPaths returns the workspace-relative paths the workspace repository tracks.
func MemoryTrackedPaths() []string {
	paths := make([]string, 0, len(memoryContentPaths)+len(memoryStatePaths)+1)
	paths = append(paths, memoryContentPaths...)
	paths = append(paths, memoryWikiPath)
	paths = append(paths, memoryStatePaths...)
	return paths
}

// inMemoryScope reports whether a workspace-relative path is tracked memory.
func inMemoryScope(rel string) bool {
	if slices.Contains(memoryContentPaths, rel) || slices.Contains(memoryStatePaths, rel) {
		return true
	}
	return rel == memoryWikiPath || strings.HasPrefix(rel, memoryWikiPath+"/")
}

// DreamCommit is one commit in the workspace memory history.
type DreamCommit struct {
	SHA     string `json:"sha"`
	Message string `json:"message"`
	Date    string `json:"date"`
}

// Subject is the first line of the commit message: what a history list shows.
func (c DreamCommit) Subject() string { return commitSubject(c.Message) }

// MemoryFileChange is what a commit did to one file.
type MemoryFileChange struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Binary  bool   `json:"binary"`
}

// MemoryCommitDetail is one commit of the workspace memory history with the tracked memory it
// changed, read from the repository itself.
type MemoryCommitDetail struct {
	SHA     string             `json:"sha"`
	Message string             `json:"message"`
	Date    string             `json:"date"`
	Files   []MemoryFileChange `json:"files"`
	// Summary is the same rendering a commit body carries: one "path: +N -M" line per file,
	// then git's totals.
	Summary string `json:"summary"`
}

// Subject is the first line of the commit message.
func (d MemoryCommitDetail) Subject() string { return commitSubject(d.Message) }

func commitSubject(message string) string {
	subject, _, _ := strings.Cut(message, "\n")
	return strings.TrimRight(subject, " \t\r")
}

// DefaultDreamCommitLimit bounds how many Dream commits ListDreamCommits returns by default.
const DefaultDreamCommitLimit = 20

// The refusals a Dream command answers with. They are sentinels so a surface can tell "there is
// nothing to undo" from git failing, and say so, instead of reading a formatted string.
var (
	// ErrMemoryCommitNotFound reports an id that names no commit in the workspace repository.
	ErrMemoryCommitNotFound = errors.New("chief: memory commit was not found")
	// ErrNotDreamCommit reports a commit Dream did not make, so there is nothing to undo.
	ErrNotDreamCommit = errors.New("chief: commit is not a Dream commit")
	// ErrMemoryDirty reports uncommitted changes in the tracked tree.
	ErrMemoryDirty = errors.New("chief: memory has uncommitted changes")
	// ErrNothingToUndo reports a commit whose memory changes are no longer there to undo.
	ErrNothingToUndo = errors.New("chief: there is nothing to undo")
)

// memoryGitRun runs git in the workspace repository and reports its output, what it wrote to
// stderr and the error, so a caller can tell a revision that does not exist from git failing.
func memoryGitRun(workspaceDir string, env []string, args ...string) ([]byte, string, error) {
	return memoryGitInput(workspaceDir, env, nil, args...)
}

// memoryGitInput is memoryGitRun with something on git's standard input. Line endings are pinned
// to the bytes on disk: the daemon writes the memory itself, and an undo that let the machine's
// core.autocrlf rewrite the files it checks out would change bytes nobody asked to change.
func memoryGitInput(workspaceDir string, env []string, stdin []byte, args ...string) ([]byte, string, error) {
	full := append([]string{"-C", workspaceDir, "-c", "core.quotepath=false", "-c", "core.autocrlf=false"}, args...)
	cmd := proc.Command("git", full...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	return out, strings.TrimSpace(stderr.String()), err
}

// memoryGit runs git in the workspace repository with machine-readable path output.
func memoryGit(workspaceDir string, args ...string) ([]byte, error) {
	return memoryGitEnv(workspaceDir, nil, args...)
}

// memoryGitEnv runs git with extra environment, for the commands that work on a second index.
func memoryGitEnv(workspaceDir string, env []string, args ...string) ([]byte, error) {
	out, reason, err := memoryGitRun(workspaceDir, env, args...)
	if err != nil {
		if reason == "" {
			reason = err.Error()
		}
		return nil, fmt.Errorf("chief: git %s: %s", strings.Join(args, " "), reason)
	}
	return out, nil
}

// memoryGitLines splits NUL-separated git output into paths.
func memoryGitLines(out []byte) []string {
	var lines []string
	for _, line := range bytes.Split(out, []byte{0}) {
		if len(line) > 0 {
			lines = append(lines, string(line))
		}
	}
	return lines
}

// trackedMemoryPaths lists what the repository tracks under the memory scope.
func trackedMemoryPaths(workspaceDir string) ([]string, error) {
	out, err := memoryGit(workspaceDir, append([]string{"ls-files", "-z", "--"}, MemoryTrackedPaths()...)...)
	if err != nil {
		return nil, err
	}
	return memoryGitLines(out), nil
}

// stageMemory stages the tracked memory and drops every other path from the index, so a commit
// records memory changes only. Dropped paths stay on disk.
func stageMemory(workspaceDir string) error {
	out, err := memoryGit(workspaceDir, "ls-files", "-z")
	if err != nil {
		return err
	}
	tracked := memoryGitLines(out)
	trackedSet := make(map[string]struct{}, len(tracked))
	for _, path := range tracked {
		trackedSet[path] = struct{}{}
	}

	var stage []string
	for _, root := range MemoryTrackedPaths() {
		_, err := os.Stat(filepath.Join(workspaceDir, filepath.FromSlash(root)))
		if err == nil || trackedUnder(trackedSet, root) {
			stage = append(stage, root)
		}
	}
	if len(stage) > 0 {
		if _, err := memoryGit(workspaceDir, append([]string{"add", "--"}, stage...)...); err != nil {
			return err
		}
	}

	var untrack []string
	for _, path := range tracked {
		if !inMemoryScope(path) {
			untrack = append(untrack, path)
		}
	}
	for chunk := range slices.Chunk(untrack, 64) {
		if _, err := memoryGit(workspaceDir, append([]string{"update-index", "--force-remove", "--"}, chunk...)...); err != nil {
			return err
		}
	}
	return nil
}

// trackedUnder reports whether the index holds root itself or anything beneath it.
func trackedUnder(tracked map[string]struct{}, root string) bool {
	if _, ok := tracked[root]; ok {
		return true
	}
	for path := range tracked {
		if strings.HasPrefix(path, root+"/") {
			return true
		}
	}
	return false
}

// stagedMemorySummary renders the staged diff the way a Dream commit body reads: one
// "path: +N -M" line per file, then git's totals. It reports false when nothing is staged.
func stagedMemorySummary(workspaceDir string) (string, bool, error) {
	out, err := memoryGit(workspaceDir, "diff", "--cached", "--numstat", "--no-renames", "-z")
	if err != nil {
		return "", false, err
	}
	files := parseNumstat(out)
	if len(files) == 0 {
		return "", false, nil
	}
	totals, err := memoryGit(workspaceDir, "diff", "--cached", "--shortstat")
	if err != nil {
		return "", false, err
	}
	return memoryDiffSummary(files, totals), true, nil
}

// parseNumstat reads git's NUL-separated --numstat output into one change per file.
func parseNumstat(out []byte) []MemoryFileChange {
	var files []MemoryFileChange
	for _, record := range memoryGitLines(out) {
		fields := strings.SplitN(record, "\t", 3)
		if len(fields) != 3 {
			continue
		}
		added, removed, path := fields[0], fields[1], fields[2]
		file := MemoryFileChange{Path: path}
		if added == "-" || removed == "-" {
			file.Binary = true
		} else {
			file.Added, _ = strconv.Atoi(added)
			file.Removed, _ = strconv.Atoi(removed)
		}
		files = append(files, file)
	}
	return files
}

// memoryDiffSummary renders per-file changes the way a commit body reads: one "path: +N -M"
// line per file, then git's totals.
func memoryDiffSummary(files []MemoryFileChange, totals []byte) string {
	lines := make([]string, 0, len(files))
	for _, file := range files {
		if file.Binary {
			lines = append(lines, file.Path+": binary file changed")
			continue
		}
		lines = append(lines, fmt.Sprintf("%s: +%d -%d", file.Path, file.Added, file.Removed))
	}
	return strings.Join(lines, "\n") + "\n\n" + strings.TrimSpace(string(totals))
}

// BuildDreamCommitMessage puts the machine-generated diff summary under the commit subject.
func BuildDreamCommitMessage(subject, diffSummary string) string {
	diffSummary = strings.TrimSpace(diffSummary)
	if diffSummary == "" {
		return subject
	}
	return subject + "\n\n" + diffSummary
}

// commitMemoryHistory commits what is staged and returns the new commit's short sha.
func commitMemoryHistory(workspaceDir, message string) (string, error) {
	file, err := os.CreateTemp("", "byspace-chief-commit-*.txt")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	if _, err := file.WriteString(message); err != nil {
		file.Close()
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	_, err = memoryGit(workspaceDir,
		"-c", "user.name="+memoryCommitAuthor,
		"-c", "user.email="+memoryCommitEmail,
		"-c", "commit.gpgsign=false",
		"commit", "-q", "--cleanup=whitespace", "-F", file.Name(),
	)
	if err != nil {
		return "", err
	}
	return memoryGitShortSHA(workspaceDir, "HEAD")
}

// memoryGitShortSHA resolves a revision to its short sha.
func memoryGitShortSHA(workspaceDir, rev string) (string, error) {
	out, err := memoryGit(workspaceDir, "rev-parse", "--short", rev)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// CommitMemory stages the tracked memory paths and nothing else, drops any other path the
// repository still tracks from the index (the files stay on disk), and commits under subject with
// a machine-generated summary of the staged diff. It returns the new commit's short sha and
// whether anything was committed: a run that changed no memory commits nothing.
func CommitMemory(workspaceDir, subject string) (string, bool, error) {
	workspaceDir = ExpandPath(workspaceDir)
	if err := stageMemory(workspaceDir); err != nil {
		return "", false, err
	}
	summary, changed, err := stagedMemorySummary(workspaceDir)
	if err != nil {
		return "", false, err
	}
	if !changed {
		return "", false, nil
	}
	sha, err := commitMemoryHistory(workspaceDir, BuildDreamCommitMessage(subject, summary))
	if err != nil {
		return "", false, err
	}
	return sha, true, nil
}

// memoryGitHasHEAD reports whether the repository has a commit yet.
func memoryGitHasHEAD(workspaceDir string) bool {
	_, err := memoryGit(workspaceDir, "rev-parse", "--verify", "--quiet", "HEAD")
	return err == nil
}

// ListDreamCommits returns the Dream history newest first: the commits a Dream run made and the
// reverts that undid one of them, so an undo is visible in the history it happened to. A limit of
// zero or less uses DefaultDreamCommitLimit.
func ListDreamCommits(workspaceDir string, limit int) ([]DreamCommit, error) {
	workspaceDir = ExpandPath(workspaceDir)
	if limit <= 0 {
		limit = DefaultDreamCommitLimit
	}
	if !memoryGitHasHEAD(workspaceDir) {
		return nil, nil
	}
	out, err := memoryGit(workspaceDir, "log", "--format=%h%x1f%aI%x1f%B%x1e")
	if err != nil {
		return nil, err
	}
	var commits []DreamCommit
	for _, record := range strings.Split(string(out), "\x1e") {
		fields := strings.SplitN(strings.TrimLeft(record, "\n"), "\x1f", 3)
		if len(fields) != 3 {
			continue
		}
		message := strings.TrimSpace(fields[2])
		if !strings.HasPrefix(message, dreamCommitPrefix) && !strings.HasPrefix(message, dreamRevertPrefix) {
			continue
		}
		commits = append(commits, DreamCommit{SHA: fields[0], Message: message, Date: fields[1]})
		if len(commits) == limit {
			break
		}
	}
	return commits, nil
}

// resolveMemoryCommit resolves an id a user typed to a commit object and its short sha. An id
// that names no commit, an empty one and one that starts with a dash are all
// ErrMemoryCommitNotFound; git failing for any other reason is that failure, reported as it is.
func resolveMemoryCommit(workspaceDir, sha string) (commit, short string, err error) {
	rev := strings.TrimSpace(sha)
	if rev == "" || strings.HasPrefix(rev, "-") {
		return "", "", fmt.Errorf("%w: %q", ErrMemoryCommitNotFound, sha)
	}
	// Resolve to a commit object first, so an unknown or ambiguous id fails before any diff. With
	// --quiet git says nothing on stderr when the revision does not exist, and does say something
	// when it failed for another reason.
	out, reason, runErr := memoryGitRun(workspaceDir, nil, "rev-parse", "--verify", "--quiet", rev+"^{commit}")
	if runErr != nil {
		var exitErr *exec.ExitError
		if reason == "" && errors.As(runErr, &exitErr) {
			return "", "", fmt.Errorf("%w: %q", ErrMemoryCommitNotFound, sha)
		}
		if reason == "" {
			reason = runErr.Error()
		}
		return "", "", fmt.Errorf("chief: git rev-parse %s: %s", rev, reason)
	}
	commit = strings.TrimSpace(string(out))
	short, err = memoryGitShortSHA(workspaceDir, commit)
	if err != nil {
		return "", "", err
	}
	return commit, short, nil
}

// ShowMemoryCommit reads one commit of the workspace memory history from the repository itself:
// its identity and the tracked memory it changed. An id that names no commit is
// ErrMemoryCommitNotFound.
func ShowMemoryCommit(workspaceDir, sha string) (MemoryCommitDetail, error) {
	workspaceDir = ExpandPath(workspaceDir)
	commit, short, err := resolveMemoryCommit(workspaceDir, sha)
	if err != nil {
		return MemoryCommitDetail{}, err
	}
	meta, err := memoryGit(workspaceDir, "show", "-s", "--format=%aI%x1f%B", commit)
	if err != nil {
		return MemoryCommitDetail{}, err
	}
	date, message, _ := strings.Cut(strings.TrimRight(string(meta), "\n"), "\x1f")
	paths := MemoryTrackedPaths()
	numstat, err := memoryGit(workspaceDir, append([]string{"show", "--numstat", "--no-renames", "-z", "--format=", commit, "--"}, paths...)...)
	if err != nil {
		return MemoryCommitDetail{}, err
	}
	detail := MemoryCommitDetail{
		SHA:     short,
		Message: strings.TrimSpace(message),
		Date:    date,
		Files:   parseNumstat(numstat),
	}
	if len(detail.Files) == 0 {
		return detail, nil
	}
	totals, err := memoryGit(workspaceDir, append([]string{"show", "--shortstat", "--format=", commit, "--"}, paths...)...)
	if err != nil {
		return MemoryCommitDetail{}, err
	}
	detail.Summary = memoryDiffSummary(detail.Files, totals)
	return detail, nil
}

// RevertDreamCommit undoes the memory changes of the Dream commit sha and records that as a
// "revert: undo <sha>" commit. Only that commit is undone: what later Dream commits wrote stays,
// and a memory file sha still had that a later commit deleted comes back. The Dream cursor never
// moves backwards. It holds the workspace memory lock for the whole operation, so it is refused
// while a Dream run or another restore is in flight, and it leaves the memory, the index and HEAD
// exactly as they were when the revert cannot be recorded.
func RevertDreamCommit(workspaceDir, sha string) (string, error) {
	workspaceDir = ExpandPath(workspaceDir)
	release, err := AcquireDreamLock(workspaceDir)
	if err != nil {
		return "", err
	}
	defer release()
	return revertDreamCommit(workspaceDir, sha)
}

// revertDreamCommit is RevertDreamCommit for a caller that already holds the workspace memory lock.
func revertDreamCommit(workspaceDir, sha string) (string, error) {
	commit, short, err := resolveMemoryCommit(workspaceDir, sha)
	if err != nil {
		return "", err
	}
	subject, err := memoryGit(workspaceDir, "log", "-1", "--format=%s", commit)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(strings.TrimSpace(string(subject)), dreamCommitPrefix) {
		return "", fmt.Errorf("%w: %s", ErrNotDreamCommit, short)
	}
	parentOut, err := memoryGit(workspaceDir, "rev-parse", "--verify", "--quiet", commit+"^")
	if err != nil {
		return "", fmt.Errorf("chief: commit %s has no earlier memory state to restore", short)
	}
	parent := strings.TrimSpace(string(parentOut))
	headOut, err := memoryGit(workspaceDir, "rev-parse", "--verify", "--quiet", "HEAD")
	if err != nil {
		return "", err
	}
	head := strings.TrimSpace(string(headOut))

	// The revert rewrites the index and the worktree and puts them back from HEAD when it cannot
	// be recorded, so nothing tracked may be uncommitted when it starts.
	status, err := memoryGit(workspaceDir, "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return "", err
	}
	if len(bytes.TrimSpace(status)) > 0 {
		return "", fmt.Errorf("%w; commit or discard them before undoing %s", ErrMemoryDirty, short)
	}

	tree, err := undoneMemoryTree(workspaceDir, commit, head, parent)
	if err != nil {
		return "", err
	}
	if _, err := memoryGit(workspaceDir, "read-tree", "-u", "--reset", tree); err != nil {
		resetMemoryToHEAD(workspaceDir)
		return "", err
	}
	staged, err := memoryGit(workspaceDir, "diff", "--cached", "--name-only", "-z")
	if err != nil {
		resetMemoryToHEAD(workspaceDir)
		return "", err
	}
	paths := memoryGitLines(staged)
	if len(paths) == 0 {
		resetMemoryToHEAD(workspaceDir)
		return "", fmt.Errorf("%w: commit %s changed no memory", ErrNothingToUndo, short)
	}
	for _, path := range paths {
		if !inMemoryScope(path) {
			resetMemoryToHEAD(workspaceDir)
			return "", fmt.Errorf("chief: undoing %s would change %s, which is not tracked memory", short, path)
		}
	}
	revertSHA, err := commitMemoryHistory(workspaceDir, dreamRevertPrefix+short)
	if err != nil {
		resetMemoryToHEAD(workspaceDir)
		return "", err
	}
	return revertSHA, nil
}

// resetMemoryToHEAD puts the index and the worktree back to HEAD. A revert never moves HEAD and
// the tracked tree was clean when it started, so this is the state before the call.
func resetMemoryToHEAD(workspaceDir string) {
	_, _ = memoryGit(workspaceDir, "read-tree", "-u", "--reset", "HEAD")
}

// memoryIndexEntry is one tree entry: the file mode and the blob it points at.
type memoryIndexEntry struct {
	mode string
	blob string
}

func sameMemoryEntry(a, b *memoryIndexEntry) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.mode == b.mode && a.blob == b.blob
}

// memoryTreeEntry reads what rev holds for path, or nil when rev does not have it.
func memoryTreeEntry(workspaceDir, rev, path string) (*memoryIndexEntry, error) {
	out, err := memoryGit(workspaceDir, "ls-tree", rev, "--", path)
	if err != nil {
		return nil, err
	}
	return parseLsTreeEntry(out), nil
}

// undoneMemoryTree computes the tree that undoes commit on top of head: commit's memory changes
// inverse-applied to the memory head has now. What later Dream commits wrote stays wherever it
// does not overlap what commit wrote, and a memory file commit still had that a later commit
// deleted comes back. The Dream cursor is put back to head's, so undoing a commit never replays
// journal records that were already consolidated.
func undoneMemoryTree(workspaceDir, commit, head, parent string) (string, error) {
	// The result is built in a second index inside the repository, so the real index and the
	// worktree stay untouched until the whole result is known.
	dir, err := os.MkdirTemp(filepath.Join(workspaceDir, ".git"), "dream-revert-")
	if err != nil {
		return "", fmt.Errorf("chief: could not prepare a second index: %w", err)
	}
	defer os.RemoveAll(dir)
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(dir, "index")}
	if _, err := memoryGitEnv(workspaceDir, env, "read-tree", head); err != nil {
		return "", err
	}

	cursor := memoryStatePaths[0]
	changed, err := memoryGit(workspaceDir, append([]string{"diff", "--name-only", "-z", parent, commit, "--"}, MemoryTrackedPaths()...)...)
	if err != nil {
		return "", err
	}
	for _, path := range memoryGitLines(changed) {
		// The cursor is state, not memory: it is put back below.
		if path == cursor || !inMemoryScope(path) {
			continue
		}
		base, err := memoryTreeEntry(workspaceDir, commit, path)
		if err != nil {
			return "", err
		}
		ours, err := memoryTreeEntry(workspaceDir, head, path)
		if err != nil {
			return "", err
		}
		theirs, err := memoryTreeEntry(workspaceDir, parent, path)
		if err != nil {
			return "", err
		}
		entry, err := undoneMemoryEntry(workspaceDir, dir, base, ours, theirs)
		if err != nil {
			return "", err
		}
		if entry == nil {
			if _, err := memoryGitEnv(workspaceDir, env, "update-index", "--force-remove", "--", path); err != nil {
				return "", err
			}
			continue
		}
		if _, err := memoryGitEnv(workspaceDir, env, "update-index", "--add", "--cacheinfo", entry.mode+","+entry.blob+","+path); err != nil {
			return "", err
		}
	}

	// The Dream cursor records which journal records were consolidated, and undoing a commit must
	// not make the next run read them again.
	headCursor, err := memoryTreeEntry(workspaceDir, head, cursor)
	if err != nil {
		return "", err
	}
	if headCursor != nil {
		if _, err := memoryGitEnv(workspaceDir, env, "update-index", "--add", "--cacheinfo", headCursor.mode+","+headCursor.blob+","+cursor); err != nil {
			return "", err
		}
	} else if _, err := memoryGitEnv(workspaceDir, env, "update-index", "--force-remove", "--", cursor); err != nil {
		return "", err
	}

	tree, err := memoryGitEnv(workspaceDir, env, "write-tree")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(tree)), nil
}

// undoneMemoryEntry is what a path holds once a commit is undone: base is what the commit left,
// ours what the memory has now and theirs what was there before the commit.
func undoneMemoryEntry(workspaceDir, dir string, base, ours, theirs *memoryIndexEntry) (*memoryIndexEntry, error) {
	switch {
	case sameMemoryEntry(base, ours):
		// Nothing after the commit touched the path, so undoing the commit is the state before it.
		return theirs, nil
	case sameMemoryEntry(base, theirs):
		// The commit left the path as it was; whatever the memory has now stays.
		return ours, nil
	case theirs == nil:
		// The commit added the path, so undoing the commit removes it.
		return nil, nil
	case ours == nil:
		// A later commit deleted the path: undoing the commit brings back what was there before it.
		return theirs, nil
	default:
		// Both sides changed the path. Merge them against what the commit left, so a later Dream
		// commit keeps the lines the undone commit did not write.
		merged, clean, err := mergeMemoryBlobs(workspaceDir, dir, base, ours, theirs)
		if err != nil {
			return nil, err
		}
		if !clean {
			// The two changes overlap and cannot both stand: the state before the commit wins, so
			// the undo always ends at memory that was really there before the commit.
			return theirs, nil
		}
		out, reason, err := memoryGitInput(workspaceDir, nil, merged, "hash-object", "-w", "--stdin")
		if err != nil {
			if reason == "" {
				reason = err.Error()
			}
			return nil, fmt.Errorf("chief: git hash-object: %s", reason)
		}
		return &memoryIndexEntry{mode: theirs.mode, blob: strings.TrimSpace(string(out))}, nil
	}
}

// mergeMemoryBlobs merges what the memory has now with what was there before the undone commit,
// against what the commit left. It reports false when the two changes overlap, or when the
// content cannot be merged as text.
func mergeMemoryBlobs(workspaceDir, dir string, base, ours, theirs *memoryIndexEntry) ([]byte, bool, error) {
	names := []string{"base", "ours", "theirs"}
	entries := []*memoryIndexEntry{base, ours, theirs}
	files := make([]string, 0, len(names))
	for i, entry := range entries {
		content, err := memoryGit(workspaceDir, "cat-file", "blob", entry.blob)
		if err != nil {
			return nil, false, err
		}
		file := filepath.Join(dir, names[i])
		if err := os.WriteFile(file, content, 0o600); err != nil {
			return nil, false, fmt.Errorf("chief: could not stage the memory merge: %w", err)
		}
		files = append(files, file)
	}
	// git merge-file exits with the number of conflicts, so anything but a clean exit means the
	// two changes cannot both stand.
	out, _, err := memoryGitRun(workspaceDir, nil, "merge-file", "-p", "-q", "-L", "now", "-L", "undone", "-L", "before", files[1], files[0], files[2])
	if err != nil {
		return nil, false, nil
	}
	return out, true, nil
}

// parseLsTreeEntry reads one "git ls-tree" line into the entry it names, or nil when there is none.
func parseLsTreeEntry(out []byte) *memoryIndexEntry {
	line := strings.TrimSpace(string(out))
	meta, _, ok := strings.Cut(line, "\t")
	if !ok {
		return nil
	}
	fields := strings.Fields(meta)
	if len(fields) != 3 {
		return nil
	}
	return &memoryIndexEntry{mode: fields[0], blob: fields[2]}
}
