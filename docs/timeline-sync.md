# Timeline sync

Agent chat delivery has two paths:

1. **Live stream** — `agent_stream` WebSocket messages for immediacy. These may be delta-shaped lifecycle updates.
2. **Authoritative history** — `fetch_agent_timeline_request` for correctness. This always returns full projected timeline items, never lifecycle deltas.

The daemon keeps canonical rows only for its runtime. Provider history is the durable transcript
authority and repopulates those rows when an agent resumes.

The invariants are:

> A continuously subscribed client applies every committed row in order. Opening or resuming an
> agent establishes the daemon's current tail in one bounded request, with older history reachable
> through backward pagination.

Tool output is bounded before it enters either delivery path. Canonical shell tool output is sliced
to 64 KiB, and the same bounded item is used for runtime timeline rows and live stream events.
Provider history hydration applies the same rule so reopening an agent cannot restore an oversized
tool payload.

## Presence is not delivery

`connection_heartbeat` reports presence:

- app visibility
- focused agent
- focused terminal
- last activity time

Heartbeat is used for notification routing. It must not be used as a correctness gate for `agent_stream` delivery. A stale mobile focus heartbeat may affect whether the user gets notified; it must not make timeline rows disappear from the live stream.

## Gap recovery is paged but complete

Large unbounded timeline responses can exceed relay frame limits, so catch-up uses bounded pages. Bounded does not mean partial.

Page limits are projected-item targets. A tool call lifecycle is one projected item even if it spans many source sequence numbers, and assistant/reasoning chunks are merged before counting. The response carries `seqStart`, `seqEnd`, `sourceSeqRanges`, and `collapsed` so clients can advance sequence cursors without rendering delta rows.

Page cursors describe continuous source coverage. Concurrent tools can finish in reverse order,
so the last displayed item can end inside the next page. For example, a tool that spans 8–11 can
precede one spanning 9–10. A page fetched before 9 ends at 8 even though it includes the complete
first tool. Forward pages keep overlapping calls together up to twice the target (at least eight
rows). Beyond that budget, new calls appear in display order on the page covering their start.
A call that crosses the cursor appears again only on the page covering its last update. Merge it
by call ID. This keeps even reverse-order completions from filling every intervening page. Tied
positions or out-of-order starts can exceed the budget when no sequence cursor can split the first
group without losing rows or changing display order.
Using the last item's end as the cursor can strand a backward page or skip a forward update.

When live delivery detects a sequence gap, the app fetches `direction: "after"`. If the daemon
responds with `hasNewer: true`, the app immediately fetches the next page from `endCursor`. Gap
recovery requires `hasNewer: false`. A gap observed during that request can postdate its snapshot,
so the client checks again from the applied cursor before declaring the timeline current.

Initialization timeouts guard lack of catch-up progress, not the full multi-page sync. A successful page that queues the next `after` page refreshes the watchdog.

Opening or resuming an agent fetches one bounded latest tail page. Older history remains
user-driven by scrolling upward.

A failed catch-up or subscription reconcile retries on its own, doubling from 1s to a 30s ceiling.
A fixed 1s retry turned a persistent daemon-side refusal — a Codex thread that already has an active
writer, say — into a request and a log line every second on an idle app. The delay resets on success,
reconnect, delivery-mode change, and visibility change, so recovery is still immediate once the
condition clears. Republishing the same visibility set is a no-op and never bypasses backoff.

Background retries are silent. The retry the user presses in the sync-error callout is a fallible
user action and owns its pending state: `retrying` is a status the sync model publishes, not a React
boolean, so the button reports in-flight and the callout returns to `error` when the attempt fails.

Reaching the history-start threshold loads one older page and preserves the visible content anchor.
Cursor progress does not trigger another page. The user must leave and return to the threshold unless
the anchored page still leaves the viewport at history start, as with short or compacted content; in
that case pagination continues as one loading operation until the page fills the viewport or history
is exhausted.

## Durable item anchors

Provider message IDs are not guaranteed for every displayed item. BySpace-generated system errors are one example. Rendered item indices are not durable either because pagination and projection can merge source rows.

Actions that address a point in chat history, such as Fork, use the daemon timeline `epoch` plus the projected item's `seqEnd`. The app carries that position on the rendered assistant item for both live and fetched history. When adjacent projected chunks merge, the merged item retains the newer chunk's position.

The daemon validates that the epoch is current and the exact source sequence still exists before slicing rows. It slices before projection so later lifecycle updates cannot leak into the selected context.

## Resume behavior

Opening, reconnecting, or revisiting after a selective-delivery coverage gap fetches the latest tail
page.
Focus alone does not mutate timeline state; the tail response is compared with the local
authoritative range first.

- The same epoch and `window.maxSeq` is an exact display no-op. The app advances synchronization
  bookkeeping without replacing timeline arrays, preserving an upward-scrolled viewport.
- When the page overlaps or is adjacent to the local end cursor, only projected items newer than
  that cursor are applied. Already-covered rows are not replayed.
- A true middle gap, epoch change, or rewind atomically replaces stale canonical history with the
  latest tail. The replacement reconciles positioned live rows beyond its coverage and unresolved
  local submissions; it never retains two discontiguous canonical ranges.

The installed tail carries `hasOlder`, so history skipped by a replacement remains reachable through
ordinary backward pagination. A backward page is accepted only when it is adjacent to the current
history start; a response requested from a pre-replacement range is stale and is discarded.

## Client replica lifetime

The session projection remains host-scoped for as long as the host is registered. The viewed-timeline
owner wraps cached preparation, network catch-up, accepted timeline application, and persistence
behind one interface. React supplies transport and projection operations without selecting a cache
path or issuing a separate persistence notification.

Removing the host from the registry is the destructive boundary: it stops the runtime and clears the
session and host-scoped setup state together.

The timeline owner asks durable replica storage for an agent when that agent becomes visible. An
accepted row paints immediately before subscription acknowledgement or timeline fetch. The stored
range describes those exact items: `startSeq` drives older pagination and `endSeq` drives forward
catch-up. The owner requests `after endSeq`, and requests `before startSeq` when the user loads older
history. Code outside the owner does not distinguish cached and network timelines.

When a canonical range is restored, resume starts with `after(endSeq)` and follows each `hasNewer=true`
page with `after(endCursor)` until `hasNewer=false`. Cursor-less bootstrap and explicit replacement or
reprojection paths use one bounded latest `tail` page.

If the canonical window exceeds the cache item limit, contains a discontiguous retained range, has a
live head, or includes presentation data the cache cannot encode losslessly, persistence drops the
range and keeps a display-only tail. Never slice items while retaining the pre-slice range; that
falsely certifies discarded source rows. A display-only row paints without granting synchronization
authority, so the owner uses the ordinary bounded `tail` bootstrap.

Live rows received between cache paint and catch-up stay in the separate live head and reconcile with
the authoritative range through the existing forward-page path. The cache does not persist sync
generation or unreconciled local submissions.

Every daemon-derived live item carries its timeline epoch and sequence position. Bootstrap
replacement keeps only positioned rows newer than the page it installs, while unresolved local
user presentations identify themselves by carrying an optimistic message id with no timeline
position. This prevents a page from duplicating rows it already covers without coupling display
continuity to the shorter-lived submission registry. Unreconciled local presentations are not
persisted in the durable replica cache.

## Selective delivery

Each socket subscribes to every agent visible in any pane plus the most recently viewed hidden
agents, up to five subscribed agents. Visible agents always win: if more than five are visible,
they all remain subscribed and no hidden agent does. Switching and app backgrounding preserve
this connection-scoped hot set, so returning to an agent still covered by it needs no catch-up.
Losing window keyboard focus does not make a selected pane invisible. Disconnecting clears hidden
hot agents. Reconnect restores the currently visible set before authoritative catch-up. Socket
changes must reach the subscription owner even when the UI stays online across two renders. Revisiting
an evicted retained timeline displays its cached state immediately while authoritative catch-up
advances it to the current tail.

Visibility is published, not inferred from the workspace layout. The workspace screen registers its
panes; a surface outside that layout registers itself via `useVisibleAgentTimeline`. An unregistered agent is neither subscribed nor caught up, and the agent
screen state machine blocks first paint on that catch-up — so a chat rendered from one spins forever.

This policy is owned by `viewed-timeline-sync.ts`; downstream reducers consume the selected
subscription set.

## Projected pages reconcile with live presentation

A projected page is canonical state, not a sequence of live deltas. One projected item can overlap
rows already received live—for example, a tool call retained at its original display position while
its completion advances `seqEnd`, followed by a merged assistant message. The app uses
`sourceSeqRanges` to replace overlapping assistant and reasoning projections before applying the
remaining page through the existing stream reducer. It must not append full projected text to a
live prefix.

The composer keeps the automatic queue in the browser tab's session storage, scoped by Host and
Agent. A separate local recovery record per message stores the text and attachment references
until the message is sent, dismissed or the Host is removed. A new tab only restores these as
manual review items. Image bytes stay in IndexedDB. Browser storage restrictions can prevent
recovery; another device cannot drain this browser's queue.

An existing Agent's send, manual retry and automatic queue drain carry the same message ID through
local storage, the optimistic row, and the daemon. Before interrupting or prompting, the daemon
reserves the ID in an atomic receipt file keyed by Agent and message ID. An accepted duplicate with matching content
returns success without calling the provider. Conflicting content and pending submissions cannot
start a turn. A provider rejection releases the reservation. Acceptance records dispatch, not
successful completion of the turn. Receipts persist until the Agent is deleted. Existing per-Agent
receipt arrays remain readable. IDs that expired under the previous retention limit cannot be recovered.

After a lost acknowledgement, the composer calls `agent.message.get_delivery.request` on recovery.
An accepted receipt clears the retry item. Unknown or pending results never trigger an automatic
send. If the daemon exits during provider dispatch, a pending receipt can outlive the process;
check the conversation before composing a new message. A new Agent's initial prompt is handled
by Agent creation, outside this receipt protocol.

Every path that sends a message to an agent — composer send, queued send-now, and the host
runtime's automatic queue drain — goes through
`dispatchComposerAgentMessage` with a submission writer. There is no second transport for the same
product action: calling `connection.sendAgentMessage` directly skips the submitted row and the pending
footer, and permanently drops attachments because the daemon does not echo them back.

A submitted prompt is one `UserMessageItem` row. That row is the authoritative local presentation:
its stable identity, text, timestamp, images, and attachments do not change when the provider
acknowledges it. Submission lifecycle is a separate record keyed by agent, not another row shape.
The transaction registry records two independent settlement facts: canonical acknowledgement and RPC
settlement. Canonical acknowledgement retires optimistic activity immediately. When both facts are
known, whichever arrives second deletes the record. A canonical acknowledgement that arrives first
prevents a later transport error from rolling back a prompt already observed.

The daemon's accepted response waits for the correlated run start and guarantees that the canonical
submitted row has been recorded. It publishes the accepted turn's liveness before that row, so the
client applies authoritative activity before canonical acknowledgement retires optimistic activity.
Timeline render batching does not delay lifecycle application. Directory status never settles a
submission. Overlapping sends settle independently rather than collapsing to one newest pending
message.

Every accepted prompt carrying a message id is recorded and streamed as a canonical
`user_message` that echoes it in `optimisticMessageId`. This includes daemon-handled commands that
do not allocate a foreground turn; their submitted row is recorded before handler output. The app
tracks submission transactions for every host.

Turn activity has one client-side replica. Lifecycle events can attach `turnId`, and agent snapshots can
expose `activeTurn: { turnId, startedAt } | null`. An identified terminal cannot close a different
identified turn; a terminal without a turnId (providers that do not emit one) can close the current turn. Snapshots, stream events,
cancellation requests, and every visible surface update the same per-agent record. The snapshot covers
both user-started foreground turns and autonomous provider turns;
foreground control ownership remains a separate daemon concern. Cancellation request identity is stored
with that record rather than in a React component, so an old request cannot clear a newer one. Submissions
remain a separate pre-turn registry and retire on canonical acknowledgement.

Canonical turns and visible responses are different boundaries. System-injected prompts are absent from
the BySpace timeline, so one visible response can span several canonical turns without a user message
between them. Layout and copy group that response together; lifecycle, timing, tool sequences, and exact
fork positions retain the canonical `turnId` boundaries.

Snapshot normalization produces one activity shape. An explicit `activeTurn` wins; when it is absent,
a running status opens an anonymous turn and an idle status closes it. The app does not combine
anonymous lifecycle events, timestamps, timeline rows, and resume coverage to infer a second running
state. Disconnect preserves the last replicated turn until cache or network hydration
advances it; replica removal remains the destructive close boundary. Elapsed time comes only from turn
liveness, never from submission records or whichever timeline rows happen to be mounted.

The daemon records one canonical submitted user row at acceptance. That row carries the
submission's id in both `messageId` and `optimisticMessageId`, and it is the row the live stream
delivers. A correlated provider echo carries the submission's id in `optimisticMessageId` and the
provider's native id in `messageId`; the daemon does not dispatch it as another timeline event, and
a timeline fetch keeps the echo, so the row a rewind targets is the provider's. Rewind resolves
either identity at the provider boundary. Daemon-handled prompts follow the same identity rule.

Canonical user rows reconcile with a local submission through `optimisticMessageId`, and through
`messageId` only when neither side carries one. An unmatched canonical row may arrive before its
local submission at the draft-create handoff. Generic reducers and consumers do not infer message
identity from text or timestamps.

Ordinary bootstrap, same-epoch reset, and catch-up replacement preserve unmatched locally submitted
rows because a provider may never echo them. A known epoch change or rewind replaces history and
drops acknowledged local rows omitted by the new canonical epoch; every transaction not yet
acknowledged by the provider, and no other local row, crosses that destructive boundary. A cold
reset without an existing epoch is destructive because the client has no continuity anchor.

Tail rows are positioned history, so an unmatched local presentation is appended after the
canonical replacement rather than ordered by timestamps from different machines. The head is a
live overlay: cursorless items stay there during continuity replacement until canonical positions
arrive, while a destructive replacement retains only active submission transactions.

Canonical replacement owns both timeline lanes. A matching local row keeps its presentation ID and
payload while taking the canonical row's ordered position. If a live assistant head is the
canonical assistant prefix, it stays in the head lane. No row may be returned in both lanes.

## Relevant code

- Server live stream forwarding: `broadcastSessionMsg` and `broadcastSessionMsgContext` in `internal/server/server.go`
- App sync planning: `web/src/timeline/timeline-sync-plan.ts`
- App viewed-agent synchronization: `web/src/timeline/viewed-timeline-sync.ts`
- App stream/timeline reducer: `web/src/timeline/session-stream-reducers.ts`
- Session wiring: `web/src/contexts/session-context.tsx`
