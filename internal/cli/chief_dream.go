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

// chiefDreamRestoreLimitCommand is how the CLI tells the user to undo one commit.
const chiefDreamRestoreCommand = "byspace chief dream restore <sha>"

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
// It reads the workspace and never creates one. An unknown id is a message, not an error: there
// is nothing to fix. Any other git failure is an error with its reason.
func runChiefDreamLogCmd(wsDir string, args []string, asJSON bool, stdout io.Writer) error {
	if len(args) == 0 {
		commits, err := chief.ListDreamCommits(wsDir, chief.DefaultDreamCommitLimit)
		if err != nil {
			return errors.New(chief.DreamHistoryFailureText(err))
		}
		if asJSON {
			if commits == nil {
				commits = []chief.DreamCommit{}
			}
			return writeJSON(stdout, commits)
		}
		fmt.Fprint(stdout, chief.DreamHistoryText(commits))
		return nil
	}
	detail, err := chief.ShowMemoryCommit(wsDir, args[0])
	if err != nil {
		if errors.Is(err, chief.ErrMemoryCommitNotFound) {
			fmt.Fprint(stdout, chief.DreamCommitMissingText(args[0]))
			return nil
		}
		return errors.New(chief.DreamCommitFailureText(args[0], err))
	}
	if asJSON {
		return writeJSON(stdout, detail)
	}
	fmt.Fprint(stdout, chief.DreamCommitText(detail))
	return nil
}

// runChiefDreamRestoreCmd undoes the memory changes of one Dream commit on the workspace files,
// then puts the restored memory back to work: the context region is re-synced and the daemon is
// asked to reload the sessions that hold a runtime. A daemon that cannot be reached is not a
// failed restore — the memory is already back on disk, so it only leaves a note. Every refusal is
// a message, not an error; any other git failure is an error with its reason.
func runChiefDreamRestoreCmd(wsDir, addr string, args []string, asJSON bool, stdout io.Writer) error {
	if len(args) == 0 {
		commits, err := chief.ListDreamCommits(wsDir, chiefDreamRestoreLimit)
		if err != nil {
			return errors.New(chief.DreamHistoryFailureText(err))
		}
		fmt.Fprint(stdout, chief.DreamRestoreGuideText(commits, chiefDreamRestoreCommand))
		return nil
	}

	result, err := chief.RestoreDreamCommit(wsDir, args[0])
	if err != nil {
		id := strings.TrimSpace(args[0])
		if result.Detail.SHA != "" {
			id = result.Detail.SHA
		}
		text := chief.DreamRestoreFailureText(id, err)
		if chief.DreamRestoreRefused(err) {
			fmt.Fprint(stdout, text)
			return nil
		}
		return errors.New(text)
	}

	var notes []string
	if result.SyncErr != nil {
		notes = append(notes, chief.DreamContextSyncFailureText(result.SyncErr))
	}
	reloaded, reloadNote := reloadChiefSessionsFromCLI(addr)
	if reloadNote != "" {
		notes = append(notes, reloadNote)
	}

	if asJSON {
		files := result.Detail.Files
		if files == nil {
			files = []chief.MemoryFileChange{}
		}
		return writeJSON(stdout, chiefDreamRestoreResult{
			Reverted: result.Detail.SHA,
			Commit:   result.Commit,
			Files:    files,
			Reloaded: reloaded,
			Hint:     strings.Join(notes, "; "),
		})
	}
	fmt.Fprint(stdout, chief.DreamRestoreText(result, notes))
	return nil
}

// reloadChiefSessionsFromCLI asks the daemon to reload the Chief sessions and reports whether it
// did, plus a note when it did not: the daemon could not be reached, or it answered with what is
// still outstanding.
func reloadChiefSessionsFromCLI(addr string) (bool, string) {
	resp, err := doChiefRPC(addr, chiefWriteTimeout, map[string]any{
		"type":      "chief.trigger.request",
		"requestId": "cli_chief_trigger_reload",
		"action":    "reload",
		"force":     false,
	}, "chief.trigger.response")
	if err != nil {
		return false, chief.DreamReloadUnreachableText(err)
	}
	if errMsg := stringField(resp, "error"); errMsg != "" {
		return false, errMsg
	}
	return true, ""
}

// runChiefDreamPromptCmd shows the prompt a Dream run would use and where it comes from, or writes
// the bundled prompt into the workspace when the override file has no content yet. It reads the
// workspace and never creates one. Any other argument is a usage mistake.
func runChiefDreamPromptCmd(wsDir string, args []string, asJSON bool, stdout io.Writer) error {
	if len(args) == 0 {
		state := chief.DreamPromptState(wsDir)
		if asJSON {
			return writeJSON(stdout, state)
		}
		fmt.Fprint(stdout, chief.DreamPromptText(state))
		return nil
	}
	if args[0] != "init" {
		return errors.New("usage: byspace chief dream prompt [init]")
	}
	path := chief.DreamPromptOverridePath(wsDir)
	created, err := chief.InitializeDreamPromptOverride(wsDir)
	if err != nil {
		return errors.New(chief.DreamPromptInitFailureText(path, err))
	}
	if asJSON {
		return writeJSON(stdout, chiefDreamPromptInitResult{Created: created, Path: path})
	}
	fmt.Fprint(stdout, chief.DreamPromptInitText(path, created))
	return nil
}
