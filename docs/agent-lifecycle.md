# Agent lifecycle

How an agent is created, runs, becomes a subagent, gets archived, and disappears from the UI. The model spans the daemon (lifecycle, archive) and the client (tabs, the subagents track).

## States

```
initializing → idle → running → idle (or error → closed)
                 ↑        │
                 └────────┘  (agent completes a turn, awaits next prompt)
```

Each live agent in `AgentManager` carries a `lastStatus` of `initializing`, `idle`, `running`, or `error`. `closed` is the persisted, resumable state for an agent record that has no live provider runtime. State transitions persist to disk and stream to subscribed clients via WebSocket.

## Runtime residency

An unarchived agent may be `closed` without being deleted or archived. Closing releases its provider
processes and subscriptions while retaining its BySpace identity, persistence handle, timeline,
workspace, labels, title, usage, attention, timestamps, and parent relationship. Opening or prompting
the agent runs through `ensureAgentLoaded()`, which resumes the durable provider session under the
same BySpace agent ID. Provider history is not appended again when the canonical timeline is already
primed.

Every daemon-side lifecycle transition for an agent shares one owner: concurrent cold loads and
replacement launches share one in-flight start, prompt admission and lifecycle mutations serialize
through lifecycle gates, and provider session state is read from a runtime snapshot outside the
server state lock. Archive and idle collection keep the runtime while an admitted provider callback
is settling, so the callback cannot lose its persisted transition or publish into a newer segment.
A retired runtime's late events are ignored once its replacement owns the agent record.

Reload releases the old runtime before resuming its durable session: an idle provider process can
still own an exclusive writer. A close failure retains that runtime for cleanup and blocks the
replacement. Once closure succeeds, a failed resume leaves the durable agent closed and retryable.
For Pi, an explicit reload reads the current session JSONL from disk instead of seeding the previous
in-memory timeline. The daemon records a session-file baseline (path, size, mtime) and, before a
prompt or timeline read, reloads an idle Pi runtime whose file changed underneath it. A refreshed
timeline that is not a prefix extension of the previous one broadcasts
`agent.timeline.replacement`; an ordinary append keeps sequence continuity. Pi session files have
no lock, so two processes writing the same session at the same moment can still branch it.

Idle runtimes are not kept forever. The idle runtime cleanup sweep
(`internal/server/idlecleanup/idlecleanup.go`) closes a runtime that has been idle for an hour when its
whole family — the runtime and every descendant — is eligible and each member's provider probe allows
it; a veto or a failed probe restarts the full hour. `agents.idleRuntimeCleanup` (default `true`)
turns the sweep off for every agent except a Chief session, which is always collectable so that its
next prompt resumes against the current workspace context. A Chief session is archived and collected
earlier, after `chief.sessionTtlMinutes` of idleness
([ADR-0005](adr/0005-journal-of-checkpoints-not-messages.md)). The next daemon initiated new turn receives
that session's undelivered journal checkpoints as explicitly marked daemon context. Its delivery cursor
advances only after the provider reports a started turn; an ambiguous dispatch keeps the checkpoints
pending, so a retry can repeat them rather than lose them. Steer continues the active turn without
consuming the cursor, and Notify does not start a model turn. A provider switch resets the cursor for
that session. Runtime closure also happens through an explicit lifecycle action such as archive,
replacement, reload, workspace teardown, or daemon shutdown.

A collected runtime is closed on purpose: the record lands in `closed` with no `lastError`, which is
the resumable state and not a failure. Nothing reports that exit as a turn failure, and a read
request answers from the daemon's own state or from the session file instead of waking the provider
(`internal/server/read_without_resume.go`).

A provider runtime can still die on its own — crash, OOM kill, host suspend. Work the agent parked
inside that process dies with it: Claude Code's background Bash shells, `Monitor` watches, and
workflows all live in the CLI process, and the completion notification that would have woken the
agent never arrives. A runtime that dies mid-turn is reported by whatever is draining its stream, but
between turns nothing is watching, so the agent sits at `idle` looking healthy while its background
work is gone. Report that exit as a turn failure so the agent lands in `error` with a timeline entry.
Only the Claude provider does this today; the others still report a death only when a turn happens to
be in flight.

### Cancellation

Provider interruption is idempotent at the `AgentSession` boundary. It resolves when the prior
foreground turn can no longer run, including when the provider reports that it is already idle. It
rejects only when the provider may still own the turn. Provider adapters translate native errors
into that contract; lifecycle callers do not interpret provider-specific errors.

After an acknowledged interrupt, the manager settles the captured run even when no terminal event
arrives or the run was still waiting for its provider turn id. The captured run token prevents an
older cancellation from settling a newer turn. If interruption is rejected or times out, the agent
keeps its active foreground turn and replacement, reload, rewind, and Stop report the failure.
Accepting new work after an ambiguous interruption would create a split-brain session.

### Shared prompt queue

Keep drafts on the device until the user submits them. Choose a stable `messageId` before calling
`agent.queue.admit`. If the reply is lost, query `agent.message.get_delivery` on the same Host and
Agent with that ID. An accepted receipt with a sequence confirms the Agent's place for the prompt
in its queue. The provider may still be busy. A pending or missing receipt gives no permission to
resend. Use `agent.queue.list` to refresh order and inspect any unresolved provider attempt.

Stop holds admitted work across reconnects and daemon restarts. To release it, reopen the queue
with the revision you reviewed or send a new direct prompt successfully. Slash commands leave
the hold in place. If a provider may have received the first prompt, neither action can replay
it. Review the conversation before deciding how to proceed.

## Same-chat Provider switching

Selecting a different Provider on a live Agent stages the next message; it does not start a turn.
You can edit or cancel the selection. Queueing captures that selection with the queued message, so
later picker edits cannot retarget work already queued. A rejected queued switch stays held for an
explicit retry, including after reload.

The original native session owns the Agent until the target has initialized and the switch is
saved. A failure before that boundary keeps the original session resumable. A first-turn failure
after it leaves the Agent on the target. Retry a confirmed rejection there instead of replaying the
request on the source. Earlier native sessions remain owned by the same Agent and cannot be imported
as separate Agents.

A provider can reuse a native handle across switches. Late settings, turn and attention updates
must also match the frozen history and handoff attempt of the session that produced them. New rows
in the current conversation do not change that identity. An accepted prompt can race its own answer,
so a late prompt snapshot must not replace a newer timeline.

Context transfer is a bounded, private conversation tail, not another user message or a permission
grant. ACP Providers must advertise embedded-context support; otherwise the switch is rejected
before commit rather than exposing the handoff as user text. Provider-specific modes, features,
and approval settings do not carry across automatically.

Native user history is not an admission receipt: a provider can write a user row before rejecting the
request. If a handoff attempt has no durable admission or rejection outcome, restoration fails closed
rather than inferring delivery from that history and injecting context again. Review the native
conversation, then explicitly acknowledge the uncertainty with the agent's handoff notice or
`byspace agent resolve-handoff <agent-id> --continue-without-resending-context`. That acknowledgement
clears the pending mark only to continue without resending the prior private context; it preserves the
visible history, native ownership, and persistence handle. Reads never resolve it, a stale identity is
rejected, and a failed write leaves the handoff uncertain. A crash after the attempt is saved but
before transmission can therefore require review even if no work ran; arbitrary crashes do not have an
exactly-once execution guarantee.

The visible switch marker and earlier history survive closing, archiving, and resuming the Agent.
Rewind is limited to messages after the latest switch because earlier checkpoints belong to another
native session. The daemon enforces that boundary even when it is outside the client's loaded page.

## Relationships

Agents can launch other agents with `byspace run`. The CLI reports the caller as `callerAgentId`, and the daemon stamps `byspace.parent-agent-id` pointing back at it, so a delegated agent is always a subagent of whoever started it. Omit a workspace to use the caller's, or pass one returned by `byspace workspace create`. Placement never changes parentage.

- **Subagents** — exist as part of the creating agent's work, appear in that agent's subagent track, and are archived with it.
- **Detached agents** — stand on their own after an explicit detach transition, do not appear in the former parent's subagent track, and are not archived with it.

Archiving a scheduled local Workspace preserves Agent relationships in other Workspaces, even on the same checkout. Undo uses the archive request for that Workspace and the saved Agent IDs because an independently archived Agent can share the same timestamp.

Parent archive detaches a subagent instead of archiving it when either condition holds:

- The child belongs to another workspace.
- The child is currently open in an agent tab.

All other children archive with the parent. After the workspace layout hydrates, the client marks
every managed subagent present in its tabs with `byspace.open-agent-tab.<client-id>=true` through the
generic agent metadata update. This includes background and restored tabs; navigation does not own
the marker. Closing a tab sets that client's label to `false`. Any `true` client label keeps the child
open. Detach clears the parent and every open-tab label. The surviving child therefore becomes a
normal root agent immediately, and closing its still-open tab archives it.

An explicit Workspace selects the checkout. Without an explicit working directory, the Agent starts in that Workspace's directory. A launch can also request a new worktree. If startup fails, the daemon only rolls back a new, unchanged checkout that has no other users.

Opening a subagent or answering its question keeps the relationship intact. The main Chief can follow an existing Agent with `byspace chief adopt` while preserving its parent. Detach in the Subagents track or with `byspace detach` clears both relationships. The Agent continues in its original Workspace.

An ordinary parent subscribes to its attached child by default. Detach cancels that relationship, including undelivered results. Use `agent.subscription.update.request` with the caller's exact `agentId`, the exact `targetAgentId` and `add`, `remove` or `get` to manage one pair. Explicit peers keep their subscriptions across turns, socket disconnects and daemon restarts. Timeline and directory subscriptions still belong to the socket.

For a connected Host, include its `targetServerId` on every subscription request. Omit it for a local Agent. The requesting Host owns the subscription, so you can remove it while the target Host is offline. A replacement route to the same registered Host can recover the latest settled turn. Removing the Host or revoking access discards undelivered reports. Adding the Host again requires a new subscription.

The daemon batches results after two quiet seconds and waits for an idle recipient with no pending approval. It rechecks both Agents and the subscription before delivery. Restart can retry a report that never reached provider dispatch. A pending provider receipt means delivery is uncertain and blocks automatic replay of that report. Chief keeps a separate Worker inbox. A completed turn still needs review against the user's latest instructions.

A delegation keeps the Telegram destination saved when Chief launched or adopted the Worker. With no saved destination, its report stays in the local Chief session. Adopting a Worker again after Detach starts a new association. Pending mail from the old association expires, while uncertain delivery receipts remain available for review.

Use `byspace chief inbox --json` to inspect interrupted work. A batch in `review` needs reconciliation against the source timeline and delivery receipts. If the outcome is uncertain, leave the batch open. After resolving it, `byspace chief inbox ack <batch-id>` clears only that batch and preserves later corrections.

## Provider-managed child agents

Some providers run their own child sessions inside one provider runtime. They surface through the shared provider-subagents channel (`agent.provider_subagents.*`): Pi reads subagent tool descriptors and `subagent-exit` messages from session JSONL, Claude uses native task lifecycle events, Codex uses collaboration sessions, and OpenCode enumerates `/children`. The read-only timeline comes from the provider adapter for that native child handle.

The provider still owns the underlying runtime. BySpace tracks the child as a subagent in the parent's subagents track so it can be opened and watched, but prompts and history hydration route through the provider adapter. There is no side channel: a subagent whose events never reached the stream is absent until replay rebuilds it from the transcript.

A Pi continuation is the same subagent session even when it receives a new execution ID. Show its latest execution state and complete chronological transcript, including subsequent prompts.

## Archive

Archive is a global **soft delete**. Every client drops the agent from active lists, but its record
stays on disk with `archivedAt` set. A parent archive follows the [child rules](#relationships).
A workspace archive includes every active agent in that workspace, even one with an open tab.

The daemon prepares native archives before committing the affected records together. Project
removal can proceed when a native provider is offline. If a local write fails, the Store attempts
to restore earlier writes and the daemon undoes native archives only for sessions it can still
identify as active. This compensates for reported failures; a crash can interrupt recovery.

A workspace archive can stop while a previously admitted session is loading. Once native
archival starts, a disconnect must not strand a provider change without its local record. A
failed commit leaves runtimes and service tunnels running. After commit, report the archived
sessions even if their records become unreadable during cleanup. Keep the checkout if cleanup
fails, and finish closing the previous session before opening another writer.

`agent.create.request` can opt an agent into `autoArchive`. The daemon archives it after the first
terminal turn event (`turn_completed`, `turn_failed`, or `turn_canceled`). If the agent owns an
isolated workspace, auto-archive includes that workspace.

History navigation must not infer workspace lifecycle from `agent.archivedAt`
or mutate either lifecycle. The workspace route asks the daemon for authoritative recovery state;
the route changes the archived workspace only on explicit Unarchive or Restore.

**Undo archive** applies to the workspace and the sessions archived with it. They share an exact
archive timestamp so the daemon can distinguish them from sessions the user archived earlier.
Undo names one archive request. It can arrive before the archive response, even from another
connection. Neither a disconnect nor a rejected Undo reverses a committed archive for other
callers. MCP assigns each archive a distinct internal ID so a stale Undo cannot target a later
archive. The MCP tool does not expose an Undo action or return that ID.

Let the archive reach a safe stopping point before recovery: recreating a checkout while deletion still runs
can destroy the restored files. Opening a managed directory directly can also reactivate it.
Keep that directory even if the earlier archive requested forced removal. See
[worktree archive cleanup](development.md#worktree-archive-cleanup).

History navigation preserves the selected agent as an explicit recovery target. If both that agent
and its workspace are archived, the workspace recovery action restores the workspace and unarchives
the selected agent as one user action. Other archived agents in the restored workspace remain
recoverable from History. Opening one pins its tab and renders the archived-agent callout. Authoritative
timeline catch-up may load provider history with a runtime-only `history` resume purpose, which must
leave both BySpace's `archivedAt` and the provider's native archive state unchanged. **Unarchive** remains
the only transition back to an interactive runtime: it runs the provider's native unarchive hook
(including Codex `thread/unarchive`) before the normal agent resume and timeline hydration flow. A
provider session can be archived outside BySpace while its BySpace agent remains active. Interactive
resume repairs that drift through the provider's native unarchive hook; history resume does not.

Provider session connection owns every process it spawns until the session is registered with
`AgentManager`. If initialization, persisted-session resume, or initial history hydration fails,
`connect()` must dispose that process before rethrowing; the manager cannot clean up a session it never
received.

## Tabs vs archive

These are two distinct concepts that used to be conflated:

| Concept                    | Scope      | Triggers                   |
| -------------------------- | ---------- | -------------------------- |
| **Tab** (workspace layout) | Per-client | User opens/closes a view   |
| **Archive** (lifecycle)    | Global     | Explicit lifecycle gesture |

Closing a tab on a **root agent** still archives — the tab is the agent's home, so closing it means "I'm done with this agent." A confirm dialog protects against archiving a running agent by accident.

Closing a tab on a **subagent** (any agent with `parentAgentId`) is **layout-only**. The app clears the current client's open-tab label before removing the tab. Another client's open tab remains protected. The agent stays unarchived and stays in its parent's track, so a later parent archive cascades to it when no client still has it open. The user can re-open the tab from the track at any time. Single and bulk tab close apply the same policy.

A **pinned main session** (`byspace.chief-main=true`) is **non-closable**: its tab stays open at the front of the workspace tab bar, hides the close affordance, and is refused by both client close actions and daemon archive/delete handlers (`internal/server/ws_agent.go`).

Tab closability and auto-open ordering flow through six files that must agree:

1. `web/src/subagents/close-tab-policy.ts` (`resolveCloseAgentTabPolicy`) — classifies an agent tab as `archive-on-close`, `layout-only`, or `non-closable`.
2. `web/src/panels/agent-panel.tsx` (`useAgentPanelDescriptor`) — sets `closable` on the panel descriptor, which `WorkspaceTabPresentationResolverInner` reads to show or hide the `TabChip` close button.
3. `web/src/screens/workspace/workspace-tab-menu.ts` (`buildWorkspaceDesktopTabActions`) — gates the "Close" item and disables "Close All" when no closable tab exists.
4. `web/src/screens/workspace/workspace-bulk-close.ts` (`partitionAgentTabIdsForBulkClose`) — excludes `non-closable` tabs from "Close Others", "Close to the Right", and "Close All".
5. `web/src/workspace-tabs/agent-visibility.ts` (`deriveWorkspaceAgentVisibility`) — orders `autoOpenAgentIds` with pinned main sessions first.
6. `web/src/stores/workspace-layout-actions.ts` (`addMissingEntityTabs` / `reconcileWorkspaceTabs`) — opens missing tabs in `autoOpenAgentIds` order and ensures pinned tabs stay present.

The asymmetry is intentional: a subagent's persistent relationship lives in the parent's track. Same-workspace subagents are not auto-opened as tabs; the user opens one from that track when needed. A cross-workspace subagent is also auto-opened as a tab in its own workspace so opening that workspace does not appear empty. It remains in the parent's track until it is actually detached.

## Workspace activity

Agent lifecycle status stays literal: a parent agent is `idle` when its own turn is idle, even if a child is running.

Workspace status is an aggregate activity signal computed **per `workspaceId`**. Ownership is never derived from `cwd` — many workspaces may share one directory, and same-`cwd` siblings do not clump under one status. Root agents and cross-workspace subagents contribute their normal state bucket to their own workspace. Same-workspace descendants contribute `running` to the nearest ancestor in that workspace; their non-running attention, permission, and error states stay in the parent's subagents track. This makes a cross-workspace subagent behave like a detached agent for workspace visibility and status without removing its parent relationship.

Running provider-native subagents contribute `running` to the workspace owned by their parent agent. Their completed, failed, and canceled states stay in the parent's subagents track.

A finished workspace can be marked unread after it has been reviewed. The daemon restores
`finished` attention on its newest eligible workspace-root agent without sending a new completion
notification. Opening the workspace clears that attention through the normal focus flow.

## The subagents track

The track is a pill at the foot of an agent's pane (`web/src/subagents/track.tsx`): a count you can read at a glance, and a panel behind it — a popover on wide screens, a sheet on compact ones — holding the rows. It floats over the transcript rather than sitting in a band above the composer, so the timeline scrolls underneath it; `web/src/panels/agent-tracks.tsx` owns that placement, and the pill frame is shared with the task list in `web/src/composer/tracks.tsx`.

The rows combine two kinds of children:

- **BySpace subagents** are full managed agents. Their membership rule (`web/src/subagents/select.ts`) is:

```
parentAgentId === thisAgent.id  AND  !archivedAt
```

- **Provider subagents** are child executions owned by Claude, Codex, or OpenCode. They are not inserted into `AgentManager` as managed agents. Providers emit a separate descriptor and timeline stream through `agent.provider_subagents.*`; the client keeps that state outside the normal agent store and merges only the presentation rows into the track. A descriptor's optional `parentSubagentId` identifies its direct provider-subagent parent; an absent value identifies a direct child of the managed agent.

Clicking either kind opens a workspace tab. A BySpace subagent tab is a normal interactive agent pane. A provider subagent tab is a read-only timeline pane with no composer, archive, detach, rewind, or fork actions. It shows its own direct children in a subagents track. Both panes use `AgentStreamView`, so message, reasoning, tool-call, and layout rendering stay identical.

Provider timelines use the same structural timeline item format but deliberately have a separate lifecycle and transport. A provider thread/session identifier is not a BySpace agent identifier, and closing its tab is always layout-only.

Provider descriptors may include one compact subtitle. The provider owns its contents and formatting; clients display and truncate it without interpreting provider-specific model, thinking, or usage fields.

### Claude provider subagents: the task protocol

Claude Code announces subagent lifecycle on the SDK stream (`task_started` / `task_updated` / `task_notification` / `task_progress`), and BySpace reads those announcements rather than reconstructing them from sidechain frames. The live source (`subagents/live-source.ts`) and the replay source (`subagents/replay-source.ts`) both translate into one observation vocabulary (`subagents/observation.ts`), so a fact is derived once for both paths instead of once per path. Gotchas that are not obvious from the SDK types:

- **Not every announced task belongs in the track.** Task subagents announce as `local_agent` and workflows as `local_workflow`; a backgrounded shell announces as `local_bash` with the same `tool_use_id` shape, and ambient housekeeping sets `skip_transcript`. The Claude provider normalizes a workflow to a generic provider-subagent descriptor titled `Workflow`, using Claude's summary as its description and timeline opener. Shared storage, protocol, and UI do not distinguish it from another provider subagent.
- **A task that was never declared gets no descriptor, by any route.** Filtered tasks still emit `task_notification`s carrying a `tool_use_id`, and still emit frames carrying `parent_tool_use_id`. Attributing either produces a descriptor with no identity and a defaulted `running` status — a nameless row that never finishes. Status, presentation updates, and sidechain frames all route through the declaration table.
- **Task ids are session-scoped, not turn-scoped.** Cancelling a turn must not clear the routing table: a backgrounded child settles after the interrupt and needs its descriptor to still exist. Cancellation instead terminalizes the declared children that were running in the foreground, and a later `task_notification` is free to correct that guess. Backgrounded children are identified by `task_updated.patch.is_backgrounded`.
- **A resumed task can be announced again with a new `tool_use_id`.** The first Task tool id remains the canonical descriptor and later ids are routing aliases for the same session-scoped task. The resumed prompt is added to that child timeline.
- **Effort is only reachable through hooks.** It appears nowhere on the message stream at any depth, and the level BySpace requests is not necessarily the level that runs — a model that does not support it is silently downgraded. A hook firing inside a subagent reports the active post-downgrade level next to its `agent_id`, which is the same id `task_started` calls `task_id`.
- **Backgrounded subagents emit no frames carrying `parent_tool_use_id` at all.** Everything keyed off that field sees nothing for one; they are visible only because the task protocol announces them.
- **Nested ownership comes from the launching sidechain, not `spawn_depth` alone.** A sidechain's Agent or Bash tool call records the direct owner of that `tool_use_id`; the following `task_started` inherits it. This routes a grandchild descriptor and child-owned background notifications without relying on labels or flattening them into the managed parent.
- **On replay, `<session>/subagents/` holds every descendant beside the root.** Resolve the tree one proven generation at a time: the root transcript admits direct children, then each admitted sidechain transcript admits its children by `toolUseId`. `spawnDepth` orders candidates but does not establish ownership. Unresolved sidecars remain excluded as ambient or unrelated work.
- **Replay `totalTokens` is a context-size reading, not cumulative spend.** Claude Code finalizes a subagent by summing the _last_ assistant message's usage block and shipping that as `usage.total_tokens`. Summing per-entry usage instead multiplies the cached prefix by the turn count and reports a number several times larger than the live path.

Archived BySpace subagents disappear from the track, by design. To remove one from the track without closing its tab, use the **archive button** on the row — it opens a confirm dialog and archives the subagent on confirm. Provider-owned rows have no individual BySpace lifecycle controls.

The **Archive finished** row at the foot of the panel covers every finished row. It archives idle or errored managed BySpace subagents one at a time, and hides completed, failed, or canceled provider-owned rows in the current app session. Native sessions and timelines are untouched. Running and initializing children remain in the track. If a hidden provider child starts running again, the app brings it back to the track.

To keep the agent alive but remove it from the parent's track, use **detach**. The daemon clears the relationship lifecycle labels, emits the normal agent update, and every client reclassifies the agent from subagent to root/sibling from that updated snapshot.

## Why this shape

The decision was to **decouple "close tab" from "archive" only for subagents**, rather than universally:

- **Closing a tab on a root agent still archives** — preserves the existing UX users are trained on
- **Closing a tab on a subagent is layout-only** — fixes the lossy "click to read, close to dismiss view, lose the row" flow
- **Archive button on track rows** — gives subagents an explicit lifecycle gesture in their home surface
- **Detach button on track rows** — lets a subagent continue independently without killing its work
- **Cascade archive on parent** — keeps subagents from leaking when the parent is archived

We considered universal decoupling (no tab close ever archives, archive is always explicit) but rejected it: it changes a behavior root-agent users rely on.

## Limitations

### Subagent accumulation under long-lived parents

A parent that spawns many subagents will see the panel's list grow; the pill only counts them. Managed BySpace subagents can be archived individually or with **Archive finished**. That action hides finished provider-owned rows locally; this presentation state resets when the app restarts.

### Cross-client tab dismissal

Closing a subagent's tab on one client doesn't affect other clients' layouts. This is the expected behavior of decoupled tabs and is consistent with how layouts have always worked. Archive remains the global gesture for cross-client cleanup.

## Storage

```
$BYSPACE_HOME/agents/{cwd-with-dashes}/{agent-id}.json
```

`{cwd-with-dashes}` is derived from the agent's filesystem `cwd`. It is not the workspace id; agent storage stays cwd-keyed while workspace identity is the opaque workspace id.

Each agent is a single JSON file. Fields relevant to this doc:

| Field                                          | Type          | Meaning                                                                            |
| ---------------------------------------------- | ------------- | ---------------------------------------------------------------------------------- |
| `id`                                           | `string`      | Stable identifier                                                                  |
| `archivedAt`                                   | `string?`     | Soft-delete timestamp (ISO 8601)                                                   |
| `labels["byspace.parent-agent-id"]`            | `string?`     | Parent agent ID, set automatically for agent-scoped creation and removed by detach |
| `labels["byspace.open-agent-tab.<client-id>"]` | `string?`     | `"true"` protects an open tab on that client; detach clears every matching label   |
| `lastStatus`                                   | `AgentStatus` | `initializing` / `idle` / `running` / `error` / `closed`                           |

See [`docs/data-model.md`](./data-model.md) for the full agent record.
