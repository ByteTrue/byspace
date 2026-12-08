# Idle Runtime Cleanup Is the Reload Path for Chief Sessions

We now close a provider runtime that has been idle for an hour when its family allows it, instead of keeping it resident (`internal/server/idlecleanup/idlecleanup.go`, `internal/server/idle_runtime_cleanup.go`). For Chief sessions this is the reload mechanism of the context region: a collected runtime resumes against the current `AGENTS.md` on the next prompt ([ADR-0004](0004-chief-context-region-in-agents-md.md)).

The sweep runs every minute. A candidate is a loaded runtime with a session id; its family is that runtime plus every descendant. Collection needs every family member eligible and its provider probe answering yes within 10 seconds. A veto or a failed probe stamps the family protected and restarts the full hour, a candidate without a probe is never collected, and a failed close re-registers the runtime. `Collect(agentID)` runs the same gates without the idle period. The daemon calls it after an idle archive and at the end of a turn whose context region changed (`internal/server/chief_context_collect.go:70`).

Chief sessions are always collectable: that exempts them from the host switch `agents.idleRuntimeCleanup` (default `true`) and from nothing else. The eligibility vetoes cover a running turn, a `running` status, admitted prompts, pending permissions, a running subagent, usage polling, an in-flight load, a lifecycle mutation, an archived record and a closing server. A provider probe exists only for a Pi-backed session that implements `CanStopRuntime`.

## Considered Options

- **Keep idle runtimes resident and rely on `/reload`**: rejected because the context region changes without the daemon being told — a CLI memory sync, a Dream run, an idle archive — so a session would keep answering from a stale `AGENTS.md` until someone typed `/reload`.
- **Restart the session in place when the region changes**: rejected because an in-place restart interrupts a live provider process; closing and resuming on the next prompt keeps the durable provider session.
- **Collect every provider's runtime after an hour**: rejected because only a provider that can answer a safety probe may be closed. A protocol without one keeps its runtime and protects its family.
- **Report the collected runtime's exit as a turn failure**: rejected because the exit is deliberate. A failure would land the agent in `error` and ask for attention nobody needs to give.

## Consequences

- The runtime leaves the agent map before the provider is closed, so the provider's exit is silent. On success the record's `lastStatus` becomes `closed` with no `lastError` — the resumable state, not a failure (`internal/server/idle_runtime_cleanup.go:326`).
- A read request answers from what the daemon holds or from the session file on disk rather than resuming a collected runtime (`internal/server/read_without_resume.go`).
- A vetoed collection after a region change leaves the flag in place; the end of the next completed turn tries again.
- Turning `agents.idleRuntimeCleanup` off stops collection for every other agent. Chief sessions are still collected after an hour of idleness, and right after their idle archive.
