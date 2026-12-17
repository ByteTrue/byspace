# Chief Context Comes from a Generated Region in the Workspace AGENTS.md

We now give the Chief agent its standing instructions from one file: the region between `<!-- BYCHIEF:CONTEXT:START -->` and `<!-- BYCHIEF:CONTEXT:END -->` in the Chief workspace's `AGENTS.md`, rewritten by `chief.SyncWorkspaceContext` (`internal/chief/workspace.go`). BySpace passes no `SystemPrompt` to a Chief session — `buildChiefAgentRecordWithModel` sets provider, model, mode and thinking only (`internal/server/chief_bridge.go`) — and composes no standing context around a turn. The session's cwd is the Chief workspace (`internal/server/chief_bridge.go`), so the provider reads that `AGENTS.md` as its project instructions. A user turn goes to the provider as the message text, plus a note naming the workspace paths of saved attachments when the message carried files (`internal/server/chief_bridge.go`). An automatic turn sends its own whole prompt: the heartbeat preamble followed by `HEARTBEAT.md` (`internal/chief/heartbeat.go`), or a cron reminder. None of these is an addition to the session's instructions, and no prompt text is delivered through a hook.

The region opens with the bundled identity block, including the runtime, platform policy, workspace layout, reply format and untrusted-content rule. `buildContextRegion` then includes `IDENTITY.md`, `SOUL.md`, `USER.md`, `PROACTIVITY.md` and `TOOLS.md` in that order, followed by the bundled tool contract, `memory/MEMORY.md` and the workspace skills summary. Empty files and files that match their templates after trimming stay out. `SOUL.md` supplies the default voice and standing rules, so it always appears when nonempty.

The [Chief workspace](../data-model.md#chief-workspace) also holds evidence that Chief reads on demand. Daily notes summarize decisions by archive date. A one-time exception applies only to that occurrence. The `session-history` skill checks the original Pi transcript for exact wording and later corrections. Daily notes, Wiki pages, the scratchpad, the Journal, its cursors and the transcript stay outside the region. `HEARTBEAT.md` reaches the model through the heartbeat prompt.

## Considered Options

- **Pass a `SystemPrompt` on the Chief agent record**: rejected because the prompt would live in daemon memory and in a config field the user cannot read next to the memory it describes. A CLI memory sync, a Dream run and the daemon would each need their own way to update it, and the three would drift.
- **Inject a per-turn context block or hook into every prompt**: rejected because a Chief turn's prompt would stop being the user's message. The injected text would be invisible in the transcript and repeated on every turn, and a stale block would contradict the workspace files it was derived from.
- **Generate a second instruction file beside `AGENTS.md`**: rejected because providers differ in which project-instruction files they load; `AGENTS.md` is the one the Chief session already reads from its cwd.

## Consequences

- The region is a reload contract: a session that already started keeps the `AGENTS.md` it was launched with, so a changed region reaches the model only when the runtime restarts or is collected ([ADR-0006](0006-idle-runtime-cleanup-for-chief-sessions.md)).
- The daemon is not told who rewrote the region. It compares `chief.ContextRegion` with the region it last saw and treats any difference as a change (`internal/server/chief_context_collect.go`).
- `byspace chief memory sync` runs without a daemon (`internal/cli/chief.go`); the end of the next Chief turn notices the new bytes.
- A host-wide `daemon.appendSystemPrompt` still reaches a Chief session through `systemPromptFor` (`internal/server/agentlaunch.go`). The constraint covers what BySpace itself composes for Chief, not that config field.
- The `[Archived Context Summary]` instruction in `agent/consolidator_archive.md` does not supply a checkpoint to the archiver. The archiver receives the conversation since the last saved position ([ADR-0005](0005-journal-of-checkpoints-not-messages.md)).
