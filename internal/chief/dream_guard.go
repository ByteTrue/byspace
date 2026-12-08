package chief

import (
	"bytes"
	"errors"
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
	others map[string]struct{}
	// head is the commit the memory repository pointed at; a run does not get to make history.
	head string
	// archivePositionWrites is the daemon's own write count for the archive position file.
	archivePositionWrites int64
}

type workspaceFile struct {
	data []byte
	mode fs.FileMode
}

// takeWorkspaceSnapshot copies every file outside the Dream write scope, and remembers which
// directories were there.
func takeWorkspaceSnapshot(workspaceDir string) (*workspaceSnapshot, error) {
	snapshot := &workspaceSnapshot{
		files:                 map[string]workspaceFile{},
		dirs:                  map[string]struct{}{},
		others:                map[string]struct{}{},
		head:                  repositoryHead(workspaceDir),
		archivePositionWrites: archivePositionWrites.Load(),
	}
	err := filepath.WalkDir(workspaceDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := workspaceRelPath(workspaceDir, path)
		if rel == "." {
			return nil
		}
		if rel == ".git" || strings.HasPrefix(rel, ".git/") || dreamWriteAllowed(rel) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			snapshot.dirs[rel] = struct{}{}
			return nil
		}
		if !entry.Type().IsRegular() {
			snapshot.others[rel] = struct{}{}
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		snapshot.files[rel] = workspaceFile{data: data, mode: info.Mode().Perm()}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return snapshot, nil
}

// repositoryHead is the commit the memory repository points at, or "" when it has none.
func repositoryHead(workspaceDir string) string {
	out, err := memoryGit(workspaceDir, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// restoreHistory puts the repository back on the commit the snapshot found, leaving the working
// tree alone. It reports whether the history had moved.
func (s *workspaceSnapshot) restoreHistory(workspaceDir string) (bool, error) {
	if repositoryHead(workspaceDir) == s.head {
		return false, nil
	}
	if s.head == "" {
		// The repository had no commit, so the run made the first one.
		if _, err := memoryGit(workspaceDir, "update-ref", "-d", "HEAD"); err != nil {
			return true, err
		}
		_, err := memoryGit(workspaceDir, "read-tree", "--empty")
		return true, err
	}
	_, err := memoryGit(workspaceDir, "reset", "--mixed", s.head)
	return true, err
}

// restore puts the workspace back the way the snapshot found it and returns the paths it had to
// put back, sorted, and the session notes it left alone, sorted. Files another session owns at
// runtime keep that session's work.
func (s *workspaceSnapshot) restore(workspaceDir string) ([]string, []string, error) {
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
		if rel == ".git" || strings.HasPrefix(rel, ".git/") || dreamWriteAllowed(rel) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			dirs = append(dirs, rel)
			return nil
		}
		if !entry.Type().IsRegular() {
			if _, tracked := s.others[rel]; !tracked {
				if err := os.Remove(path); err != nil {
					failures = append(failures, err)
					return nil
				}
				reverted = append(reverted, rel)
			}
			return nil
		}
		if _, tracked := s.files[rel]; tracked || keep[rel] {
			return nil
		}
		if err := os.Remove(path); err != nil {
			failures = append(failures, err)
			return nil
		}
		reverted = append(reverted, rel)
		return nil
	})
	if walkErr != nil {
		failures = append(failures, walkErr)
	}

	// What the run changed or deleted comes back.
	for rel, file := range s.files {
		if keep[rel] {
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
			if statErr != nil || info.Mode().Perm() == file.mode {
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
		if err := os.WriteFile(path, file.data, file.mode); err != nil {
			failures = append(failures, err)
			continue
		}
		reverted = append(reverted, rel)
	}

	// Directories the run created go away once they are empty again.
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, rel := range dirs {
		if _, existed := s.dirs[rel]; existed {
			continue
		}
		_ = os.Remove(filepath.Join(workspaceDir, filepath.FromSlash(rel)))
	}

	sort.Strings(reverted)
	sort.Strings(leftAlone)
	return reverted, leftAlone, errors.Join(failures...)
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
