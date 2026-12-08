package chief

import (
	"errors"
	"fmt"
	"strings"
)

// DreamRestoreResult is what a memory restore produced.
type DreamRestoreResult struct {
	// Detail describes the Dream commit that was undone.
	Detail MemoryCommitDetail
	// Commit is the new "revert: undo <sha>" commit.
	Commit string
	// SyncErr is set when the workspace context could not be re-synced after the revert.
	SyncErr error
}

// RestoreDreamCommit undoes the memory changes of the Dream commit sha and re-syncs the workspace
// context, all under the workspace memory lock: it is refused while a Dream run or another
// restore is in flight. A refusal leaves the memory exactly as it was.
func RestoreDreamCommit(workspaceDir, sha string) (DreamRestoreResult, error) {
	workspaceDir = ExpandPath(workspaceDir)
	release, err := AcquireDreamLock(workspaceDir)
	if err != nil {
		return DreamRestoreResult{}, err
	}
	defer release()

	detail, err := ShowMemoryCommit(workspaceDir, sha)
	if err != nil {
		return DreamRestoreResult{}, err
	}
	revertSHA, err := revertDreamCommit(workspaceDir, sha)
	if err != nil {
		return DreamRestoreResult{Detail: detail}, err
	}
	result := DreamRestoreResult{Detail: detail, Commit: revertSHA}
	if _, syncErr := SyncWorkspaceContext(workspaceDir); syncErr != nil {
		result.SyncErr = syncErr
	}
	return result, nil
}

// DreamRestoreRefused reports whether err is a refusal: the memory was left untouched, and the
// reason is something the user can act on rather than a git failure.
func DreamRestoreRefused(err error) bool {
	return errors.Is(err, ErrMemoryCommitNotFound) ||
		errors.Is(err, ErrNotDreamCommit) ||
		errors.Is(err, ErrMemoryDirty) ||
		errors.Is(err, ErrNothingToUndo) ||
		errors.Is(err, ErrDreamBusy)
}

// DreamHistoryText is the Dream commit log, newest first.
func DreamHistoryText(commits []DreamCommit) string {
	if len(commits) == 0 {
		return "No Dream commits yet.\n"
	}
	var b strings.Builder
	b.WriteString("Dream commits (newest first):\n")
	for _, commit := range commits {
		fmt.Fprintf(&b, "  %s  %s  %s\n", commit.SHA, commit.Date, commit.Subject())
	}
	return b.String()
}

// DreamHistoryFailureText reports that the Dream commit log could not be read.
func DreamHistoryFailureText(err error) string {
	return fmt.Sprintf("Could not read the Dream history: %s.\n", dreamReason(err))
}

// DreamCommitSummary is the memory diff of a commit, or a line saying there was none.
func DreamCommitSummary(detail MemoryCommitDetail) string {
	if strings.TrimSpace(detail.Summary) == "" {
		return "No tracked memory changed in this commit."
	}
	return detail.Summary
}

// DreamCommitText is one memory commit with the memory it changed.
func DreamCommitText(detail MemoryCommitDetail) string {
	return fmt.Sprintf("%s  %s\n%s\n\n%s\n", detail.SHA, detail.Date, detail.Subject(), DreamCommitSummary(detail))
}

// DreamCommitMissingText reports an id that names no memory commit.
func DreamCommitMissingText(id string) string {
	return fmt.Sprintf("No memory commit matches %s.\n", strings.TrimSpace(id))
}

// DreamCommitFailureText reports why a memory commit could not be shown. An unknown id is the
// only case that says so; every other failure is reported as a failure with its reason.
func DreamCommitFailureText(id string, err error) string {
	if errors.Is(err, ErrMemoryCommitNotFound) {
		return DreamCommitMissingText(id)
	}
	return fmt.Sprintf("Could not read memory commit %s: %s.\n", strings.TrimSpace(id), dreamReason(err))
}

// DreamRestoreGuideText lists recent Dream commits and how to undo one, for a restore without an id.
func DreamRestoreGuideText(commits []DreamCommit, command string) string {
	return DreamHistoryText(commits) + fmt.Sprintf("Use `%s` to undo one.\n", command)
}

// DreamRestoreText is the reply for a memory restore that was recorded. notes name what is still
// outstanding after the revert; with none, the restore is complete.
func DreamRestoreText(result DreamRestoreResult, notes []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Undid %s (%s).\n", result.Detail.SHA, result.Detail.Subject())
	fmt.Fprintf(&b, "Reverted memory:\n%s\n", DreamCommitSummary(result.Detail))
	fmt.Fprintf(&b, "\nNew commit %s (revert: undo %s).\n", result.Commit, result.Detail.SHA)
	if len(notes) == 0 {
		b.WriteString("Memory re-synced and Chief sessions reloaded.\n")
		return b.String()
	}
	b.WriteString("Note: " + strings.Join(notes, "; ") + "\n")
	return b.String()
}

// DreamRestoreFailureText is the reply for a restore that did not happen. An unknown id is the
// only case that says so; every other failure is reported as a failure with its reason.
func DreamRestoreFailureText(id string, err error) string {
	if errors.Is(err, ErrMemoryCommitNotFound) {
		return DreamCommitMissingText(id)
	}
	return fmt.Sprintf("Could not undo %s: %s\n", strings.TrimSpace(id), dreamReason(err))
}

// DreamContextSyncFailureText is the note for a workspace context that could not be re-synced.
func DreamContextSyncFailureText(err error) string {
	return fmt.Sprintf("the workspace context could not be re-synced (%s)", dreamReason(err))
}

// DreamReloadPendingText is the note for Chief sessions that have not reloaded yet.
func DreamReloadPendingText(pending []string) string {
	return "these Chief sessions have not reloaded yet: " + strings.Join(pending, ", ")
}

// DreamReloadUnreachableText is the note for a daemon that could not be asked to reload.
func DreamReloadUnreachableText(err error) string {
	return fmt.Sprintf("the daemon was not reachable to reload Chief sessions (%s); run `byspace chief reload` once it is running", err)
}

// DreamPromptText is the Dream prompt in use and where an override would live.
func DreamPromptText(info DreamPromptInfo) string {
	if info.Override {
		return fmt.Sprintf("Dream prompt: workspace override\nPath: %s\n\n%s\n", info.Path, info.Prompt)
	}
	return fmt.Sprintf("Dream prompt: bundled default\nOverride path (not in use): %s\n\n%s\n", info.Path, info.Prompt)
}

// DreamPromptInitText is the reply for writing the bundled Dream prompt as the override.
func DreamPromptInitText(path string, created bool) string {
	if created {
		return fmt.Sprintf("Wrote the bundled Dream prompt to %s.\n", path)
	}
	return fmt.Sprintf("%s already has a prompt; left it unchanged.\n", path)
}

// DreamPromptInitFailureText is the reply for an override file that could not be written.
func DreamPromptInitFailureText(path string, err error) string {
	return fmt.Sprintf("Could not write %s: %s.\n", path, dreamReason(err))
}

// dreamReason is an error without the package prefix, as it reads in a reply.
func dreamReason(err error) string {
	return strings.TrimPrefix(err.Error(), "chief: ")
}
