package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/ByteTrue/byspace/internal/chief"
)

// chiefDreamRestoreLimit bounds the history a restore without a sha prints.
const chiefDreamRestoreLimit = 10

// chiefDreamRestoreResult is the --json shape of a restore: which commit was undone, the commit
// that recorded the undo, the memory it brought back, and whether the daemon reloaded.
type chiefDreamRestoreResult struct {
	Reverted string                   `json:"reverted"`
	Commit   string                   `json:"commit"`
	Files    []chief.MemoryFileChange `json:"files"`
	Reloaded bool                     `json:"reloaded"`
	Hint     string                   `json:"hint,omitempty"`
}

// chiefDreamPromptInitResult is the --json shape of a prompt init.
type chiefDreamPromptInitResult struct {
	Created bool   `json:"created"`
	Path    string `json:"path"`
}

// runChiefDreamLogCmd lists the recent Dream commits, or shows the one commit the argument names.
// An unknown id is a message, not an error: there is nothing to fix.
func runChiefDreamLogCmd(wsDir string, args []string, asJSON bool, stdout io.Writer) error {
	_, _ = chief.EnsureWorkspace(wsDir)
	if len(args) == 0 {
		commits, err := chief.ListDreamCommits(wsDir, chief.DefaultDreamCommitLimit)
		if err != nil {
			return err
		}
		if asJSON {
			if commits == nil {
				commits = []chief.DreamCommit{}
			}
			return writeJSON(stdout, commits)
		}
		if len(commits) == 0 {
			fmt.Fprintln(stdout, "No Dream commits yet.")
			return nil
		}
		printDreamCommitList(stdout, commits)
		return nil
	}
	detail, err := chief.ShowMemoryCommit(wsDir, args[0])
	if err != nil {
		fmt.Fprintf(stdout, "No memory commit matches %s.\n", args[0])
		return nil
	}
	if asJSON {
		return writeJSON(stdout, detail)
	}
	fmt.Fprintf(stdout, "%s  %s\n%s\n\n%s\n", detail.SHA, detail.Date, detail.Subject(), dreamCommitSummary(detail))
	return nil
}

// runChiefDreamRestoreCmd undoes the memory changes of one Dream commit on the workspace files,
// then puts the restored memory back to work: the context region is re-synced here and the daemon
// is asked to reload the sessions that hold a runtime. A daemon that cannot be reached is not a
// failed restore — the memory is already back on disk, so it only leaves a hint. Every refusal is
// a message, not an error.
func runChiefDreamRestoreCmd(wsDir, addr string, args []string, asJSON bool, stdout io.Writer) error {
	_, _ = chief.EnsureWorkspace(wsDir)
	if len(args) == 0 {
		commits, err := chief.ListDreamCommits(wsDir, chiefDreamRestoreLimit)
		if err != nil {
			return err
		}
		if len(commits) == 0 {
			fmt.Fprintln(stdout, "No Dream commits yet.")
			return nil
		}
		printDreamCommitList(stdout, commits)
		fmt.Fprintln(stdout, "Use `byspace chief dream restore <sha>` to undo one.")
		return nil
	}
	// Read what the commit changed before undoing it: afterwards the diff is gone.
	detail, err := chief.ShowMemoryCommit(wsDir, args[0])
	if err != nil {
		fmt.Fprintf(stdout, "No memory commit matches %s.\n", args[0])
		return nil
	}
	revertSHA, err := chief.RevertDreamCommit(wsDir, args[0])
	if err != nil {
		fmt.Fprintf(stdout, "Could not undo %s: %s\n", detail.SHA, strings.TrimPrefix(err.Error(), "chief: "))
		return nil
	}

	_, syncErr := chief.SyncWorkspaceContext(wsDir)
	reloadErr := doChiefTriggerCLI(addr, "reload", false, false, io.Discard)

	var notes []string
	if syncErr != nil {
		notes = append(notes, "the workspace context could not be re-synced ("+syncErr.Error()+")")
	}
	if reloadErr != nil {
		notes = append(notes, "the daemon was not reachable to reload Chief sessions ("+reloadErr.Error()+
			"); run `byspace chief reload` once it is running")
	}
	hint := strings.Join(notes, "; ")

	if asJSON {
		files := detail.Files
		if files == nil {
			files = []chief.MemoryFileChange{}
		}
		return writeJSON(stdout, chiefDreamRestoreResult{
			Reverted: detail.SHA,
			Commit:   revertSHA,
			Files:    files,
			Reloaded: reloadErr == nil,
			Hint:     hint,
		})
	}
	fmt.Fprintf(stdout, "Undid %s (%s).\nReverted memory:\n%s\n\nNew commit %s (revert: undo %s).\n",
		detail.SHA, detail.Subject(), dreamCommitSummary(detail), revertSHA, detail.SHA)
	if hint == "" {
		fmt.Fprintln(stdout, "Workspace context re-synced; Chief sessions reloaded.")
		return nil
	}
	fmt.Fprintln(stdout, "Note: "+hint)
	return nil
}

// runChiefDreamPromptCmd shows the prompt a Dream run would use and where it comes from, or writes
// the bundled prompt into the workspace when the override file has no content yet. Any other
// argument is a usage mistake.
func runChiefDreamPromptCmd(wsDir string, args []string, asJSON bool, stdout io.Writer) error {
	_, _ = chief.EnsureWorkspace(wsDir)
	if len(args) == 0 {
		state := chief.DreamPromptState(wsDir)
		if asJSON {
			return writeJSON(stdout, state)
		}
		if state.Override {
			fmt.Fprintf(stdout, "Dream prompt: workspace override\nPath: %s\n\n", state.Path)
		} else {
			fmt.Fprintf(stdout, "Dream prompt: bundled default\nOverride path (not in use): %s\n\n", state.Path)
		}
		fmt.Fprintln(stdout, state.Prompt)
		return nil
	}
	if args[0] != "init" {
		return errors.New("usage: byspace chief dream prompt [init]")
	}
	path := chief.DreamPromptOverridePath(wsDir)
	created, err := chief.InitializeDreamPromptOverride(wsDir)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(stdout, chiefDreamPromptInitResult{Created: created, Path: path})
	}
	if !created {
		fmt.Fprintf(stdout, "%s already has a prompt; left it unchanged.\n", path)
		return nil
	}
	fmt.Fprintf(stdout, "Wrote the bundled Dream prompt to %s.\n", path)
	return nil
}

// printDreamCommitList writes one line per commit: short sha, date, subject.
func printDreamCommitList(stdout io.Writer, commits []chief.DreamCommit) {
	fmt.Fprintln(stdout, "Dream commits (newest first):")
	for _, commit := range commits {
		fmt.Fprintf(stdout, "  %s  %s  %s\n", commit.SHA, commit.Date, commit.Subject())
	}
}

// dreamCommitSummary renders what a commit changed, and says so when it changed no tracked memory.
func dreamCommitSummary(detail chief.MemoryCommitDetail) string {
	if strings.TrimSpace(detail.Summary) == "" {
		return "No tracked memory changed in this commit."
	}
	return detail.Summary
}
