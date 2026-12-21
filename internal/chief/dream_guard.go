package chief

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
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

// workspaceSnapshot includes uncommitted edits that cannot be restored from Git.
type workspaceSnapshot struct {
	files  map[string]workspaceFile
	dirs   map[string]struct{}
	others map[string]workspaceOther
	git    workspaceGitState
	// archivePositionWrites is the daemon's own write count for the archive position file.
	archivePositionWrites int64
	// checkpointDeliveryWrites counts daemon writes to the per-session delivery cursors.
	checkpointDeliveryWrites uint64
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
	head, branch string
	index        *workspaceFile
}

// takeWorkspaceSnapshot copies the complete workspace outside .git. The writable paths are
// included because a failed run must be able to put back a partial memory update too.
func takeWorkspaceSnapshot(workspaceDir string) (*workspaceSnapshot, error) {
	workspaceDir = ExpandPath(workspaceDir)
	snapshot := &workspaceSnapshot{
		files:                    map[string]workspaceFile{},
		dirs:                     map[string]struct{}{},
		others:                   map[string]workspaceOther{},
		archivePositionWrites:    archivePositionWrites.Load(),
		checkpointDeliveryWrites: checkpointDeliveryWriteCount(workspaceDir),
	}
	git, err := takeWorkspaceGitState(workspaceDir)
	if err != nil {
		return nil, err
	}
	snapshot.git = git
	journalMu.Lock()
	defer journalMu.Unlock()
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

// Only the checked-out memory branch and index belong to Dream, not tags or other branches.
func takeWorkspaceGitState(dir string) (workspaceGitState, error) {
	var state workspaceGitState
	gitDir := filepath.Join(dir, ".git")
	info, err := os.Lstat(gitDir)
	if err != nil {
		return state, err
	}
	if !info.IsDir() {
		return state, errors.New("chief: expected a workspace-local memory repository")
	}
	branch, _, err := memoryGitRun(dir, nil, "symbolic-ref", "--quiet", "HEAD")
	if err == nil {
		state.branch = strings.TrimSpace(string(branch))
	} else if !gitExitCode(err, 1) {
		return state, err
	}
	head, _, err := memoryGitRun(dir, nil, "rev-parse", "--verify", "--quiet", "HEAD")
	if err == nil {
		state.head = strings.TrimSpace(string(head))
	} else if state.branch == "" || !gitExitCode(err, 1) {
		return state, err
	}
	path := filepath.Join(gitDir, "index")
	info, err = os.Lstat(path)
	if os.IsNotExist(err) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	if !info.Mode().IsRegular() {
		return state, errors.New("chief: git index is not a regular file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return state, err
	}
	state.index = &workspaceFile{data: data, mode: info.Mode().Perm()}
	return state, nil
}

func gitExitCode(err error, code int) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == code
}

// Restore HEAD without resetting the working tree or discarding pre-existing staged edits.
func (s *workspaceSnapshot) restoreHistory(dir string) (bool, error) {
	current, err := takeWorkspaceGitState(dir)
	if err != nil {
		return false, err
	}
	before := s.git
	moved := current.head != before.head || current.branch != before.branch
	if current.branch != before.branch && before.branch != "" {
		if _, err := memoryGit(dir, "symbolic-ref", "HEAD", before.branch); err != nil {
			return false, err
		}
	}
	if moved {
		args := []string{"update-ref", "HEAD", before.head}
		if before.head == "" {
			args = []string{"update-ref", "-d", "HEAD"}
		} else if before.branch == "" {
			args = []string{"update-ref", "--no-deref", "HEAD", before.head}
		}
		if _, err := memoryGit(dir, args...); err != nil {
			return false, err
		}
	}
	path := filepath.Join(dir, ".git", "index")
	if before.index == nil {
		if current.index == nil {
			return moved, nil
		}
		return moved, os.Remove(path)
	}
	if current.index != nil && bytes.Equal(current.index.data, before.index.data) && current.index.mode == before.index.mode {
		return moved, nil
	}
	return moved, AtomicWriteFile(path, before.index.data, before.index.mode)
}

// restore puts the workspace back the way the snapshot found it and returns the paths it had to
// put back, sorted, and the session notes it left alone, sorted. Files another session owns at
// runtime keep that session's work.
func (s *workspaceSnapshot) restore(workspaceDir string, rollback bool) ([]string, []string, error) {
	journalMu.Lock()
	defer journalMu.Unlock()
	keep := map[string]bool{}
	for _, rel := range runtimeOwnedPaths(workspaceDir) {
		keep[rel] = s.runtimeOwnedIntact(workspaceDir, rel)
	}

	var reverted []string
	var failures []error

	// Session notes that changed while the run was in flight are the sessions' work: they stay,
	// and the caller is told which ones so it can say so.
	var leftAlone []string
	for _, rel := range sessionNotePaths(workspaceDir) {
		if keep[rel] && s.changedDuringRun(workspaceDir, rel) {
			leftAlone = append(leftAlone, rel)
		}
	}

	// History the run made on its own goes back to the commit the snapshot found.
	moved, err := s.restoreHistory(workspaceDir)
	if err != nil {
		failures = append(failures, err)
	}
	if moved {
		reverted = append(reverted, ".git/HEAD")
	}

	// What the run created goes away.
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
		if !rollback && dreamWriteAllowed(rel) {
			_, file := s.files[rel]
			_, dir := s.dirs[rel]
			if (!entry.IsDir() && !entry.Type().IsRegular()) || (file && entry.IsDir()) || (dir && !entry.IsDir()) {
				return fmt.Errorf("chief: invalid Dream output at %s", rel)
			}
			return nil
		}
		if entry.IsDir() {
			dirs = append(dirs, rel)
			return nil
		}
		if other, tracked := s.others[rel]; tracked && other.mode == entry.Type() {
			if other.target == "" {
				return nil
			}
			if target, err := os.Readlink(path); err == nil && target == other.target {
				return nil
			}
		}
		if _, tracked := s.files[rel]; entry.Type().IsRegular() && (tracked || keep[rel]) {
			return nil
		}
		if err := os.Remove(path); err != nil {
			return err
		}
		reverted = append(reverted, rel)
		return nil
	})
	if walkErr != nil {
		return reverted, leftAlone, errors.Join(append(failures, walkErr)...)
	}
	for _, rel := range slices.Backward(dirs) {
		if _, existed := s.dirs[rel]; !existed {
			if err := os.Remove(filepath.Join(workspaceDir, filepath.FromSlash(rel))); err != nil {
				failures = append(failures, err)
			}
		}
	}
	for rel := range s.dirs {
		if !rollback && dreamWriteAllowed(rel) {
			continue
		}
		if err := os.MkdirAll(filepath.Join(workspaceDir, filepath.FromSlash(rel)), 0755); err != nil {
			failures = append(failures, err)
		}
	}

	// What the run changed or deleted comes back.
	for rel, file := range s.files {
		if keep[rel] || (!rollback && dreamWriteAllowed(rel)) {
			continue
		}
		path := filepath.Join(workspaceDir, filepath.FromSlash(rel))
		current, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			failures = append(failures, err)
			continue
		}
		missing := errors.Is(err, os.ErrNotExist)
		if !missing && bytes.Equal(current, file.data) {
			info, statErr := os.Stat(path)
			if statErr != nil {
				failures = append(failures, statErr)
				continue
			}
			if info.Mode().Perm() == file.mode {
				continue
			}
			if err := os.Chmod(path, file.mode); err != nil {
				failures = append(failures, err)
				continue
			}
			reverted = append(reverted, rel)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			failures = append(failures, err)
			continue
		}
		if err := AtomicWriteFile(path, file.data, file.mode); err != nil {
			failures = append(failures, err)
			continue
		}
		reverted = append(reverted, rel)
	}

	for rel, other := range s.others {
		path := filepath.Join(workspaceDir, filepath.FromSlash(rel))
		if _, err := os.Lstat(path); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			failures = append(failures, err)
			continue
		}
		if other.target == "" {
			failures = append(failures, fmt.Errorf("chief: cannot restore special file %s", rel))
			continue
		}
		if err := os.Symlink(other.target, path); err != nil {
			failures = append(failures, err)
			continue
		}
		reverted = append(reverted, rel)
	}
	sort.Strings(reverted)
	sort.Strings(leftAlone)
	return reverted, leftAlone, errors.Join(failures...)
}

// runtimeOwnedPaths are the workspace files another session writes while a Dream run is in
// flight: the journal, its cursors, the archive position, delivery position and session scratchpad.
func runtimeOwnedPaths(workspaceDir string) []string {
	return []string{
		workspaceRelPath(workspaceDir, JournalPath(workspaceDir)),
		workspaceRelPath(workspaceDir, CursorPath(workspaceDir)),
		workspaceRelPath(workspaceDir, ArchivePositionPath(workspaceDir)),
		workspaceRelPath(workspaceDir, CheckpointDeliveryPath(workspaceDir)),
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
// journal that only grew, a cursor that only moved forward, archive and delivery positions the
// daemon rewrote, and a scratchpad the sessions are still writing. Anything else is the Dream run's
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
	case workspaceRelPath(workspaceDir, CheckpointDeliveryPath(workspaceDir)):
		if s.checkpointDeliveryWrites != checkpointDeliveryWriteCount(workspaceDir) {
			return true
		}
		return existed && bytes.Equal(current, before.data)
	}
	return false
}
