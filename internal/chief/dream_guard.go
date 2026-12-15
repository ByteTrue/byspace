package chief

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// dreamWritableDirs and dreamWritableFiles are everything a Dream run may change: the workspace
// skills, the memory wiki, the long-term memory, SOUL and the user profile. Anything else in the
// workspace is put back after the run.
var (
	dreamWritableDirs  = []string{".agents/skills", "memory/wiki"}
	dreamWritableFiles = []string{"memory/MEMORY.md", "SOUL.md", "USER.md"}
	dreamWritablePaths = append(append([]string{}, dreamWritableFiles...), dreamWritableDirs...)
)

// DreamWritablePaths returns the workspace-relative paths a Dream run may write.
func DreamWritablePaths() []string {
	return slices.Clone(dreamWritablePaths)
}

// DreamWritableFiles returns the workspace-relative files a Dream run may write, and nothing
// under them: the long-term memory, SOUL and the user profile.
func DreamWritableFiles() []string {
	return slices.Clone(dreamWritableFiles)
}

// DreamWritableDirs returns the workspace-relative directories a Dream run may write into:
// everything under the workspace skills and under the memory wiki.
func DreamWritableDirs() []string {
	return slices.Clone(dreamWritableDirs)
}

// dreamWriteAllowed reports whether a workspace-relative path is inside the Dream write scope.
func dreamWriteAllowed(rel string) bool {
	for _, allowed := range dreamWritablePaths {
		if rel == allowed || strings.HasPrefix(rel, allowed+"/") {
			return true
		}
	}
	return false
}

// workspaceRelPath is a workspace path in the slash form every scope check uses.
func workspaceRelPath(workspaceDir, path string) string {
	rel, err := filepath.Rel(workspaceDir, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}

// workspaceSnapshot is a copy of everything in the workspace a Dream run must not change.
type workspaceSnapshot struct {
	files  map[string]workspaceFile
	dirs   map[string]struct{}
	others map[string]workspaceOther
	git    workspaceGitState
	// archivePositionWrites is the daemon's own write count for the archive position file.
	archivePositionWrites int64
}

type workspaceFile struct {
	data []byte
	mode fs.FileMode
}

type workspaceOther struct {
	mode   fs.FileMode
	target string
}

type workspaceGitState struct {
	present    bool
	head       string
	headRef    string
	refs       map[string]string
	indexPath  string
	index      []byte
	indexMode  fs.FileMode
	indexExist bool
}

// takeWorkspaceSnapshot copies the complete workspace outside .git. The writable paths are
// included because a failed run must be able to put back a partial memory update too.
func takeWorkspaceSnapshot(workspaceDir string) (*workspaceSnapshot, error) {
	workspaceDir = ExpandPath(workspaceDir)
	snapshot := &workspaceSnapshot{
		files:                 map[string]workspaceFile{},
		dirs:                  map[string]struct{}{},
		others:                map[string]workspaceOther{},
		archivePositionWrites: archivePositionWrites.Load(),
	}
	git, err := takeWorkspaceGitState(workspaceDir)
	if err != nil {
		return nil, err
	}
	snapshot.git = git
	err = filepath.WalkDir(workspaceDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := workspaceRelPath(workspaceDir, path)
		if rel == "." {
			return nil
		}
		if rel == ".git" || strings.HasPrefix(rel, ".git/") {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			snapshot.dirs[rel] = struct{}{}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			// A writable symlink can make an apparently scoped write escape the workspace.
			// Reject it before the provider runs rather than trying to undo an unknown target.
			if dreamWriteMayTraverse(rel) {
				return fmt.Errorf("chief: Dream workspace contains a symlink in its write scope: %s", rel)
			}
			target, readErr := os.Readlink(path)
			if readErr != nil {
				return readErr
			}
			snapshot.others[rel] = workspaceOther{mode: entry.Type(), target: target}
			return nil
		}
		if !entry.Type().IsRegular() {
			snapshot.others[rel] = workspaceOther{mode: entry.Type()}
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return infoErr
		}
		snapshot.files[rel] = workspaceFile{data: data, mode: info.Mode().Perm()}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return snapshot, nil
}

func dreamWriteMayTraverse(rel string) bool {
	for _, allowed := range dreamWritablePaths {
		if allowed == rel || strings.HasPrefix(allowed, rel+"/") || strings.HasPrefix(rel, allowed+"/") {
			return true
		}
	}
	return false
}

func takeWorkspaceGitState(workspaceDir string) (workspaceGitState, error) {
	var state workspaceGitState
	gitPath := filepath.Join(workspaceDir, ".git")
	if _, err := os.Lstat(gitPath); os.IsNotExist(err) {
		return state, nil
	} else if err != nil {
		return state, err
	} else if info, err := os.Lstat(gitPath); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return state, fmt.Errorf("chief: .git is a symlink")
	}
	state.present = true
	gitDirRaw, err := memoryGit(workspaceDir, "rev-parse", "--git-dir")
	if err != nil {
		return state, err
	}
	gitDir := strings.TrimSpace(string(gitDirRaw))
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(workspaceDir, gitDir)
	}
	gitDir, err = filepath.Abs(gitDir)
	if err != nil || !pathInside(workspaceDir, gitDir) {
		return state, fmt.Errorf("chief: git directory escapes the Dream workspace")
	}
	indexRaw, err := memoryGit(workspaceDir, "rev-parse", "--git-path", "index")
	if err != nil {
		return state, err
	}
	indexPath := strings.TrimSpace(string(indexRaw))
	if !filepath.IsAbs(indexPath) {
		indexPath = filepath.Join(workspaceDir, indexPath)
	}
	indexPath, err = filepath.Abs(indexPath)
	if err != nil || !pathInside(workspaceDir, indexPath) {
		return state, fmt.Errorf("chief: git index escapes the Dream workspace")
	}
	state.indexPath = indexPath
	if info, statErr := os.Lstat(indexPath); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return state, fmt.Errorf("chief: git index is not a regular file")
		}
		state.index, err = os.ReadFile(indexPath)
		if err != nil {
			return state, err
		}
		state.indexMode = info.Mode().Perm()
		state.indexExist = true
	} else if !os.IsNotExist(statErr) {
		return state, statErr
	}
	if out, refErr := memoryGit(workspaceDir, "symbolic-ref", "--quiet", "HEAD"); refErr == nil {
		state.headRef = strings.TrimSpace(string(out))
	}
	state.head = repositoryHead(workspaceDir)
	state.refs = map[string]string{}
	if out, refErr := memoryGit(workspaceDir, "for-each-ref", "--format=%(refname)%00%(objectname)"); refErr == nil {
		parts := strings.Split(strings.TrimRight(string(out), "\x00\n"), "\x00")
		for i := 0; i+1 < len(parts); i += 2 {
			if parts[i] == "" {
				continue
			}
			state.refs[parts[i]] = parts[i+1]
		}
	}
	return state, nil
}

func pathInside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// repositoryHead is the commit the memory repository points at, or "" when it has none.
func repositoryHead(workspaceDir string) string {
	out, err := memoryGit(workspaceDir, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// restoreHistory puts the repository's refs and index back without touching the worktree. This
// matters when the user had staged edits before Dream started: a mixed reset must not discard them.
func (s *workspaceSnapshot) restoreHistory(workspaceDir string) (bool, error) {
	if !s.git.present {
		return false, nil
	}
	currentHead := repositoryHead(workspaceDir)
	changed := currentHead != s.git.head
	if !changed {
		currentRefs := gitRefs(workspaceDir)
		changed = !sameGitRefs(currentRefs, s.git.refs)
	}
	if !changed {
		changed = !sameGitIndex(s.git.indexPath, s.git.index, s.git.indexExist)
	}
	if !changed {
		return false, nil
	}
	if s.git.head == "" {
		if _, err := memoryGit(workspaceDir, "update-ref", "-d", "HEAD"); err != nil {
			return true, err
		}
		if _, err := memoryGit(workspaceDir, "read-tree", "--empty"); err != nil {
			return true, err
		}
	} else if _, err := memoryGit(workspaceDir, "reset", "--mixed", s.git.head); err != nil {
		return true, err
	}
	if s.git.headRef == "" {
		_, _ = memoryGit(workspaceDir, "symbolic-ref", "--delete", "HEAD")
	} else if _, err := memoryGit(workspaceDir, "symbolic-ref", "HEAD", s.git.headRef); err != nil {
		return true, err
	}
	currentRefs := gitRefs(workspaceDir)
	for ref := range currentRefs {
		if _, existed := s.git.refs[ref]; !existed {
			if _, err := memoryGit(workspaceDir, "update-ref", "-d", ref); err != nil {
				return true, err
			}
		}
	}
	for ref, sha := range s.git.refs {
		if currentRefs[ref] != sha {
			if _, err := memoryGit(workspaceDir, "update-ref", ref, sha); err != nil {
				return true, err
			}
		}
	}
	if err := restoreGitIndex(s.git); err != nil {
		return true, err
	}
	return true, nil
}

func gitRefs(workspaceDir string) map[string]string {
	refs := map[string]string{}
	out, err := memoryGit(workspaceDir, "for-each-ref", "--format=%(refname)%00%(objectname)")
	if err != nil {
		return refs
	}
	parts := strings.Split(strings.TrimRight(string(out), "\x00\n"), "\x00")
	for i := 0; i+1 < len(parts); i += 2 {
		if parts[i] != "" {
			refs[parts[i]] = parts[i+1]
		}
	}
	return refs
}

func sameGitRefs(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for ref, sha := range a {
		if b[ref] != sha {
			return false
		}
	}
	return true
}

func sameGitIndex(path string, before []byte, existed bool) bool {
	data, err := os.ReadFile(path)
	if !existed {
		return os.IsNotExist(err)
	}
	return err == nil && bytes.Equal(data, before)
}

func restoreGitIndex(state workspaceGitState) error {
	if state.indexPath == "" {
		return nil
	}
	if !state.indexExist {
		if err := os.Remove(state.indexPath); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if info, err := os.Lstat(state.indexPath); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if err := os.Remove(state.indexPath); err != nil {
			return err
		}
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.WriteFile(state.indexPath, state.index, state.indexMode)
}

// restore puts the workspace back the way the snapshot found it. On a successful run only the
// writable memory paths are kept; on a failed run every path is restored (apart from the session
// scratchpad, which is deliberately owned by the live session).
func (s *workspaceSnapshot) restore(workspaceDir string, rollback bool) ([]string, []string, error) {
	keep := map[string]bool{}
	for _, rel := range runtimeOwnedPaths(workspaceDir) {
		// Runtime-owned files belong to the daemon and live sessions, not to Dream. Preserve
		// valid concurrent appends/advances even when Dream itself fails.
		keep[rel] = s.runtimeOwnedIntact(workspaceDir, rel)
	}

	var reverted []string
	var failures []error
	var leftAlone []string
	for _, rel := range sessionNotePaths(workspaceDir) {
		if keep[rel] && s.changedDuringRun(workspaceDir, rel) {
			leftAlone = append(leftAlone, rel)
		}
	}

	moved, err := s.restoreHistory(workspaceDir)
	if err != nil {
		failures = append(failures, err)
	}
	if moved {
		reverted = append(reverted, ".git/HEAD")
	}

	var dirs []string
	walkErr := filepath.WalkDir(workspaceDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := workspaceRelPath(workspaceDir, path)
		if rel == "." {
			return nil
		}
		if rel == ".git" || strings.HasPrefix(rel, ".git/") {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		isAllowed := dreamWriteAllowed(rel) && !rollback
		if isAllowed && !snapshotKindMatches(s, rel, entry) {
			isAllowed = false
		}
		if entry.Type()&os.ModeSymlink != 0 && dreamWriteMayTraverse(rel) {
			isAllowed = false
		}
		if isAllowed {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		_, wasFile := s.files[rel]
		_, wasOther := s.others[rel]
		_, wasDir := s.dirs[rel]
		if entry.IsDir() {
			if wasDir {
				return nil
			}
			if wasFile || wasOther {
				if removeErr := removeWorkspacePath(path); removeErr != nil {
					failures = append(failures, removeErr)
					return nil
				}
				reverted = append(reverted, rel)
				return nil
			}
			dirs = append(dirs, rel)
			return nil
		}
		if keep[rel] || wasFile || wasOther || wasDir {
			// A type replacement (for example a writable directory replaced by a symlink)
			// is not the original state and must be removed before it can be rebuilt.
			if entry.Type()&os.ModeSymlink == 0 && ((wasFile && entry.Type().IsRegular()) || (wasOther && !entry.Type().IsRegular()) || (wasDir && entry.IsDir())) {
				if wasOther && s.others[rel].target != "" {
					target, readErr := os.Readlink(path)
					if readErr == nil && target == s.others[rel].target {
						return nil
					}
				} else {
					return nil
				}
			}
			if wasFile || wasOther || wasDir {
				if removeErr := removeWorkspacePath(path); removeErr != nil {
					failures = append(failures, removeErr)
					return nil
				}
				reverted = append(reverted, rel)
			}
			return nil
		}
		if err := removeWorkspacePath(path); err != nil {
			failures = append(failures, err)
			return nil
		}
		reverted = append(reverted, rel)
		return nil
	})
	if walkErr != nil {
		failures = append(failures, walkErr)
	}

	for rel, file := range s.files {
		if keep[rel] || (!rollback && dreamWriteAllowed(rel)) {
			continue
		}
		path := filepath.Join(workspaceDir, filepath.FromSlash(rel))
		current, readErr := readRegularWorkspaceFile(path)
		if readErr != nil && !os.IsNotExist(readErr) {
			failures = append(failures, readErr)
			continue
		}
		if readErr == nil && bytes.Equal(current, file.data) {
			info, statErr := os.Stat(path)
			if statErr == nil && info.Mode().Perm() == file.mode {
				continue
			}
			if statErr == nil {
				if chmodErr := os.Chmod(path, file.mode); chmodErr != nil {
					failures = append(failures, chmodErr)
					continue
				}
				reverted = append(reverted, rel)
				continue
			}
		}
		if err := removeWorkspacePath(path); err != nil && !os.IsNotExist(err) {
			failures = append(failures, err)
			continue
		}
		if err := makeWorkspaceParent(workspaceDir, rel); err != nil {
			failures = append(failures, err)
			continue
		}
		if err := os.WriteFile(path, file.data, file.mode); err != nil {
			failures = append(failures, err)
			continue
		}
		reverted = append(reverted, rel)
	}

	for rel, other := range s.others {
		if !rollback && dreamWriteAllowed(rel) {
			continue
		}
		if other.target == "" {
			continue
		}
		path := filepath.Join(workspaceDir, filepath.FromSlash(rel))
		if _, err := os.Lstat(path); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			failures = append(failures, err)
			continue
		}
		if err := makeWorkspaceParent(workspaceDir, rel); err != nil {
			failures = append(failures, err)
			continue
		}
		if err := os.Symlink(other.target, path); err != nil {
			failures = append(failures, err)
			continue
		}
		reverted = append(reverted, rel)
	}

	// Restore deleted directories from parents to children, and remove newly-created ones in the
	// opposite order. Remove only the link itself if a provider replaced a directory by a link.
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, rel := range dirs {
		if _, existed := s.dirs[rel]; existed {
			continue
		}
		if err := removeWorkspacePath(filepath.Join(workspaceDir, filepath.FromSlash(rel))); err != nil && !os.IsNotExist(err) {
			failures = append(failures, err)
		}
	}
	var missingDirs []string
	for rel := range s.dirs {
		if _, err := os.Lstat(filepath.Join(workspaceDir, filepath.FromSlash(rel))); os.IsNotExist(err) {
			missingDirs = append(missingDirs, rel)
		}
	}
	sort.Slice(missingDirs, func(i, j int) bool { return len(missingDirs[i]) < len(missingDirs[j]) })
	for _, rel := range missingDirs {
		if err := makeWorkspaceParent(workspaceDir, rel); err != nil {
			failures = append(failures, err)
			continue
		}
		if err := os.Mkdir(filepath.Join(workspaceDir, filepath.FromSlash(rel)), 0o755); err != nil && !os.IsExist(err) {
			failures = append(failures, err)
		}
	}

	sort.Strings(reverted)
	sort.Strings(leftAlone)
	return reverted, leftAlone, errors.Join(failures...)
}

func snapshotKindMatches(snapshot *workspaceSnapshot, rel string, entry fs.DirEntry) bool {
	if _, ok := snapshot.files[rel]; ok {
		return entry.Type().IsRegular()
	}
	if other, ok := snapshot.others[rel]; ok {
		if other.target != "" {
			return entry.Type()&os.ModeSymlink != 0
		}
		return !entry.Type().IsRegular() && entry.Type()&os.ModeSymlink == 0
	}
	if _, ok := snapshot.dirs[rel]; ok {
		return entry.IsDir()
	}
	return true
}

func removeWorkspacePath(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
		return os.RemoveAll(path)
	}
	return os.Remove(path)
}

func readRegularWorkspaceFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("chief: cannot read non-regular restore path %s", path)
	}
	return os.ReadFile(path)
}

func makeWorkspaceParent(workspaceDir, rel string) error {
	parts := strings.Split(filepath.ToSlash(filepath.Dir(rel)), "/")
	current := workspaceDir
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, filepath.FromSlash(part))
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			if err := os.Mkdir(current, 0o755); err != nil && !os.IsExist(err) {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if err := os.Remove(current); err != nil {
				return err
			}
			if err := os.Mkdir(current, 0o755); err != nil {
				return err
			}
			continue
		}
		if !info.IsDir() {
			return fmt.Errorf("chief: restore parent is not a directory: %s", current)
		}
	}
	return nil
}

// runtimeOwnedPaths are the workspace files another session writes while a Dream run is in
// flight: the journal, its cursor, the archive position and the session scratchpad.
func runtimeOwnedPaths(workspaceDir string) []string {
	return []string{
		workspaceRelPath(workspaceDir, JournalPath(workspaceDir)),
		workspaceRelPath(workspaceDir, CursorPath(workspaceDir)),
		workspaceRelPath(workspaceDir, ArchivePositionPath(workspaceDir)),
		workspaceRelPath(workspaceDir, ScratchpadPath(workspaceDir)),
	}
}

// sessionNotePaths are the runtime-owned files whose changes the Dream result names as left
// alone: the scratchpad the sessions keep temporary notes in.
func sessionNotePaths(workspaceDir string) []string {
	return []string{workspaceRelPath(workspaceDir, ScratchpadPath(workspaceDir))}
}

// changedDuringRun reports whether a file is there when the snapshot did not find it, or no
// longer holds what the snapshot copied.
func (s *workspaceSnapshot) changedDuringRun(workspaceDir, rel string) bool {
	current, err := os.ReadFile(filepath.Join(workspaceDir, filepath.FromSlash(rel)))
	if err != nil {
		return false
	}
	before, existed := s.files[rel]
	return !existed || !bytes.Equal(current, before.data)
}

// runtimeOwnedIntact reports whether a runtime-owned file still holds only its owner's work: a
// journal that only grew, a cursor that only moved forward, an archive position the daemon's
// archiver rewrote, a scratchpad the sessions are still writing. Anything else is the Dream run's
// change and is put back.
func (s *workspaceSnapshot) runtimeOwnedIntact(workspaceDir, rel string) bool {
	current, err := os.ReadFile(filepath.Join(workspaceDir, filepath.FromSlash(rel)))
	if err != nil {
		return false
	}
	before, existed := s.files[rel]
	switch rel {
	case workspaceRelPath(workspaceDir, ScratchpadPath(workspaceDir)):
		// A Pi Dream run cannot write the scratchpad at all; on any other provider whatever is
		// there is the sessions' own notes and stays. A scratchpad the run deleted is not
		// readable here, so it is put back.
		return true
	case workspaceRelPath(workspaceDir, JournalPath(workspaceDir)):
		return !existed || bytes.HasPrefix(current, before.data)
	case workspaceRelPath(workspaceDir, CursorPath(workspaceDir)):
		now, err := strconv.Atoi(strings.TrimSpace(string(current)))
		if err != nil {
			return false
		}
		if !existed {
			return true
		}
		was, err := strconv.Atoi(strings.TrimSpace(string(before.data)))
		return err == nil && now >= was
	case workspaceRelPath(workspaceDir, ArchivePositionPath(workspaceDir)):
		if s.archivePositionWrites != archivePositionWrites.Load() {
			// The daemon's archiver rewrote it while the run was in flight; that work stays.
			return true
		}
		return existed && bytes.Equal(current, before.data)
	}
	return false
}
