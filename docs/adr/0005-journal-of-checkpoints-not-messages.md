# The Chief Journal Holds Checkpoints, Not Messages

We now treat `memory/history.jsonl` in the Chief workspace as a checkpoint log: every entry is one archiver-written summary of a conversation, never a raw user or assistant message (`internal/chief/journal.go`, `internal/chief/archiver.go`). Only the runtime writes the journal and its cursors: the archiver hands out each checkpoint's cursor, and Dream advances only its own.

A checkpoint is the answer of a throwaway tool-less Pi agent that was handed the user and assistant text since the last archived position and asked for the facts worth keeping (`internal/server/chief_bridge.go:1567` runs it in a temp directory with no tools). Its position is per provider timeline (`memory/.archive_position.json`), not a journal cursor. The position and the checkpoint move only when the run succeeds, and the answer `(nothing)` writes no entry. Checkpoints are written when the idle window closes (`chief.sessionTtlMinutes`, read alias `idleCompactAfterMinutes`, `0` turns idle archiving off), on `/new`, on `/compact` before the provider compacts, and when a provider compaction completes with reason `threshold` or `overflow` (`internal/server/chief_bridge.go:723`, `:1110`, `:1306`, `internal/server/chief_idle_archive.go:163`). The journal keeps the newest 1000 entries, caps an entry at 64000 characters, and never prunes past the Dream cursor or while a Dream read window is open.

## Considered Options

- **Journal the raw timeline**: rejected because the journal would duplicate the provider session file and grow without bound, and Dream would be handed transcripts instead of facts — a consolidation run would then re-summarize what the model already said.
- **Let the Chief session write its own journal entries**: rejected because a model that writes its own cursor can skip, reorder or duplicate entries, and nothing would notice. The cursors have to be runtime-owned, so `chiefProtectedPaths` blocks writes to the journal, both cursors and the archive position through the generated Pi extension (`internal/server/server.go:3592`).
- **Archive at the end of every turn**: rejected because most turns add nothing durable and each checkpoint costs a provider run.

## Consequences

- The write guard is a Pi extension. A Chief session on a protocol other than `pi-rpc` gets no `ProtectedPaths` enforcement, because `StartProviderSession` fails closed for `DisableTools` and `ToolPolicy` only (`internal/agent/providers/driver.go:565`).
- Dream's prompt names the journal path, a physical line range and the cursor bounds instead of pasting entries, so pruning has to stay out of the read window (`internal/chief/dream.go`).
- A session whose checkpoint could not be written keeps its runtime and is not collected (`internal/server/chief_idle_archive.go:163`).
- `pendingJournalEntries` in the Chief status payload is the number of checkpoints Dream would consume (`internal/server/chief_bridge.go:1911`).
- A collected session can still be archived: the daemon reads the timeline from the session file instead of waking the provider (`internal/server/read_without_resume.go`).
