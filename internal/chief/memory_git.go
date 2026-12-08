package chief

import (
	"bytes"
	"fmt"
	"os"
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

// memoryGit runs git in the workspace repository with machine-readable path output.
func memoryGit(workspaceDir string, args ...string) ([]byte, error) {
	full := append([]string{"-C", workspaceDir, "-c", "core.quotepath=false"}, args...)
	cmd := proc.Command("git", full...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		reason := strings.TrimSpace(stderr.String())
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

// ListDreamCommits returns the commits a Dream run made, newest first. A limit of zero or less
// uses DefaultDreamCommitLimit.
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
		if !strings.HasPrefix(message, dreamCommitPrefix) {
			continue
		}
		commits = append(commits, DreamCommit{SHA: fields[0], Message: message, Date: fields[1]})
		if len(commits) == limit {
			break
		}
	}
	return commits, nil
}

// ShowMemoryCommit reads one commit of the workspace memory history from the repository itself:
// its identity and the tracked memory it changed. An id that names no commit is an error.
func ShowMemoryCommit(workspaceDir, sha string) (MemoryCommitDetail, error) {
	workspaceDir = ExpandPath(workspaceDir)
	notFound := fmt.Errorf("chief: memory commit %q was not found", sha)
	rev := strings.TrimSpace(sha)
	if rev == "" || strings.HasPrefix(rev, "-") {
		return MemoryCommitDetail{}, notFound
	}
	// Resolve to a commit object first, so an unknown or ambiguous id fails before any diff.
	out, err := memoryGit(workspaceDir, "rev-parse", "--verify", "--quiet", rev+"^{commit}")
	if err != nil {
		return MemoryCommitDetail{}, notFound
	}
	commit := strings.TrimSpace(string(out))
	short, err := memoryGitShortSHA(workspaceDir, commit)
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

// RevertDreamCommit restores the tracked memory to the state it had before the Dream commit sha
// and records that as a "revert: undo <sha>" commit. It touches tracked memory paths only, and
// refuses before changing anything when the memory has uncommitted changes, so a revert that
// would conflict leaves the workspace exactly as it was.
func RevertDreamCommit(workspaceDir, sha string) (string, error) {
	workspaceDir = ExpandPath(workspaceDir)
	sha = strings.TrimSpace(sha)
	if sha == "" {
		return "", fmt.Errorf("chief: no memory commit to undo")
	}
	out, err := memoryGit(workspaceDir, "rev-parse", "--verify", "--quiet", sha+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("chief: memory commit %q was not found", sha)
	}
	commit := strings.TrimSpace(string(out))
	short, err := memoryGitShortSHA(workspaceDir, commit)
	if err != nil {
		return "", err
	}
	subject, err := memoryGit(workspaceDir, "log", "-1", "--format=%s", commit)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(strings.TrimSpace(string(subject)), dreamCommitPrefix) {
		return "", fmt.Errorf("chief: commit %s is not a Dream commit", short)
	}
	parentOut, err := memoryGit(workspaceDir, "rev-parse", "--verify", "--quiet", commit+"^")
	if err != nil {
		return "", fmt.Errorf("chief: commit %s has no earlier memory state to restore", short)
	}
	parent := strings.TrimSpace(string(parentOut))

	paths, err := trackedMemoryPaths(workspaceDir)
	if err != nil {
		return "", err
	}
	if len(paths) == 0 {
		return "", fmt.Errorf("chief: the workspace repository tracks no memory")
	}
	status, err := memoryGit(workspaceDir, append([]string{"status", "--porcelain", "--"}, paths...)...)
	if err != nil {
		return "", err
	}
	if len(bytes.TrimSpace(status)) > 0 {
		return "", fmt.Errorf("chief: memory has uncommitted changes; commit or discard them before undoing %s", short)
	}

	restore := append([]string{"restore", "--source=" + parent, "--staged", "--worktree", "--"}, paths...)
	if _, err := memoryGit(workspaceDir, restore...); err != nil {
		// The memory was clean a moment ago, so HEAD is the state to fall back to.
		_, _ = memoryGit(workspaceDir, append([]string{"restore", "--source=HEAD", "--staged", "--worktree", "--"}, paths...)...)
		return "", err
	}
	staged, err := memoryGit(workspaceDir, "diff", "--cached", "--name-only")
	if err != nil {
		return "", err
	}
	if len(bytes.TrimSpace(staged)) == 0 {
		return "", fmt.Errorf("chief: commit %s changed no memory; there is nothing to undo", short)
	}
	return commitMemoryHistory(workspaceDir, dreamRevertPrefix+short)
}
