# Delegating with BySpace

Use the current Host and the identity supplied by BySpace. The skill grants no extra
permissions. If the CLI or target is unavailable, report the specific failure.

## Choose the Agent and workspace

Before launching a Git task, resolve the requested starting ref in the source
checkout with `git -C "SOURCE" rev-parse BASE`. Record the full commit ID with the
brief, even if the ref is HEAD. For a shared checkout, also record the initial
status and diff so existing edits are not attributed to the Worker. If you take
over a running task, recover its starting commit from the launch record or ask
for evidence. A moving ref is not a substitute for a missing baseline.

```bash
byspace project ls --json
byspace workspace ls --json
byspace ls --json
byspace agent profile ls --json
byspace agent profile show --json PROFILE_ID
```

When launching by provider instead of a profile, list the available providers and the
models they offer before inspecting source or local configuration:

```bash
byspace provider ls
byspace provider models PROVIDER
```

Match the project root and `projectId`, then workspace `id` and `workspaceDirectory`.
Check Agents by `workspaceId`, `cwd` and title. If one already owns the work, inspect
and continue there. Ask if the target is ambiguous.

For new work, use the requested Agent profile or choose by its notes. Confirm a unique
ID or exact name. A profile supplies all launch settings, including creation-only
instructions. Alternatively replace `--profile PROFILE_ID` with
`--provider PROVIDER --model MODEL` or `--provider PROVIDER/MODEL`. Keep any slashes
in the model ID.

Send only the context needed: goal, scope, constraints, base, acceptance checks and
evidence to return. Leave private memory out. Ask the Agent to follow project instructions.
For review, identify the changes, request findings with evidence and keep edits with
the implementer. A new worktree won't contain uncommitted edits.

## Launch once

Use the existing workspace for a review of local edits. Omit `--cwd` to use its directory;
an explicit `--cwd` overrides it.

```bash
byspace run -d --json --workspace WORKSPACE_ID --profile PROFILE_ID "BRIEF"
```

For an isolated branch, specify the intended starting ref. Without `--base` the new
worktree starts at the source checkout's HEAD, which may be on a different branch.

```bash
byspace run -d --json --cwd "ROOT" --new-workspace worktree --new-branch BRANCH --base REF --profile PROFILE_ID "BRIEF"
```

Check exit status. Profile lookups and background JSON launches return an `error` string
on stdout on failure. Save `agentId`, `workspaceId` and `cwd`; verify the actual branch and
base there. A receipt proves creation only. If missing, locate the work before retrying.

Placement and `-d` (background execution) preserve the subagent relationship. Omit `-d`
for an answer in this turn. Only Codex and OpenCode support `--output-schema` (JSON
Schema object or `@file`); other providers reject the launch.

For ordinary Agents, the daemon notifies a loaded parent of completion, errors or
permission requests once the parent is idle with no pending approvals. Do other work
instead of polling. If the runtime has been collected, these notifications won't wake
the parent. When you reopen the session, check the subagent’s history by ID.

## Check the latest instructions

```bash
byspace inspect --json ID
byspace logs --json --tail 20 ID
```

Before following up or asking the user, inspect again. Read `pendingPermissions` for live
requests and `recentInputs` for up to 24 direct messages and responses. Read farther in
logs for missing text, the original brief, corrections, answers and results in time
order. Apply the latest scope. A resolved request may have been denied; never repeat it.

Leave approvals and confirmations to the user. For a pending technical question from
your subagent, verify the request ID and answer only from evidence:
`byspace permit allow ID REQUEST_ID "ANSWER AND SOURCE"`. For structured answers pass
`--input` with the question's answer keys before the IDs. An `actorAgentId` identifies
an Agent answer.

## Continue and verify

A send can interrupt an active turn. Send corrections or repair requests to the same
Agent. Choose a fresh message ID for each follow-up and keep it. Add `--wait` to send
and wait in one command.

```bash
byspace send --json --message-id NEW_ID ID "BRIEF"
byspace inspect --json --message-id NEW_ID ID
byspace wait --json --message-id NEW_ID --timeout 30000 ID
```

After a disconnect inspect the original message ID. Accepted means dispatched.
For pending or unknown delivery, check the timeline. Retry only confirmed non-delivery
with the same ID and text. An unknown outcome proves neither success nor failure.

Wait by message ID or `--turn-id` from inspect. Exit 0 means the foreground turn
completed. Check `state` on other exits. A timeout leaves work running. On request,
`byspace stop --json ID` interrupts work; verify cancellation of the original turn and
check background tasks separately. Only an explicit request to end follow-up calls
for `byspace detach --json ID`; this leaves the Agent in place.

Before delivery, use the Worker's actual checkout and the recorded starting
commit. Run these reads separately. Substitute the full commit ID for START_SHA,
not the current HEAD or branch name, so committed changes are included:

```bash
git -C "CHECKOUT" branch --show-current
git -C "CHECKOUT" status --porcelain=v1 --untracked-files=all
git -C "CHECKOUT" diff START_SHA --
```

Read untracked additions separately. If a combined command fails, retry each
read on its own. Check the latest test command and output in the Worker logs.
Return gaps to the implementer and verify again. Recheck newer messages,
blockers and earlier deliveries. Report the Agent, branch, changes, evidence,
limitations and remaining decisions once. When the deliverable is a locally served web app,
verify the server responds before presenting its URL as ready. If it is not running,
say so explicitly and give the exact start command; only present the URL as ready after
starting and verifying it. Obtain separate authorization to merge or release.
