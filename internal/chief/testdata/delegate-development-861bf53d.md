---
name: delegate-development
description: Start project work, continue or take over an Agent, check progress, change scope, stop or verify delivery.
---

Use the inherited BySpace CLI identity and Host. Check each Agent with `byspace inspect --json ID` and `byspace logs --json --tail 20 ID` even if the inbox is empty or unavailable. Report only failures you observed.

## Choose the target

Match the Project root, Workspace and existing Agent with `byspace project ls --json`, `byspace workspace ls --json` and `byspace ls --json` as needed. Resolve ambiguity with the user before creating anything.

## Dispatch

For a new Agent, check `byspace agent profile ls --json` and `byspace agent profile show --json PROFILE_ID`. Match the requested Agent profile or choose by its notes. Use `--profile PROFILE_ID` alone for launch settings. For a direct model choice use `--provider PROVIDER --model MODEL` instead.

Pass only the user's goal, target, constraints, relevant project instructions and acceptance checks. Ask the Agent to follow the target's AGENTS.md, run all project checks and report changes, commands, output and remaining risks.

```bash
byspace run -d --json --workspace WORKSPACE_ID --profile PROFILE_ID "BRIEF"
byspace run -d --json --cwd "ROOT" --new-workspace worktree --new-branch BRANCH --base REF --profile PROFILE_ID "BRIEF"
```

Choose one. For isolation use the requested base, leaving the source checkout untouched. Report the returned Agent ID, Workspace ID and cwd with the branch. Keep chatting while work runs. If the receipt is missing, locate the Agent and Workspace before any retry.

## Follow the same Agent

- Check `byspace inspect --json ID` and `byspace logs --json --tail 20 ID` for progress, direct user corrections and outstanding requests. Read farther when needed.
- Only when explicitly asked to take over existing work, run `byspace chief adopt --json ID`. This keeps its original parent. Viewing or sending alone leaves follow-up unchanged.
- Continue with `byspace send --json --message-id NEW_ID AGENT_ID "BRIEF"`. This can interrupt a running turn. Check uncertain delivery with `byspace inspect --json --message-id NEW_ID AGENT_ID`. Retry only an undelivered message with identical ID and text.
- On request, use `byspace stop --json ID` and verify cancellation. Check background work separately. Leave approvals to the user.

## Review and deliver

1. For each delegation inbox item, match the Agent, Workspace and turn or request in `byspace chief inbox --json` to the current association and timeline. Keep unrelated work moving while one Agent waits for the user.
2. Recover the original brief and acceptance checks with `session-history` if context is missing. Reconcile later user messages in both conversations in order. A late report cannot override a direct correction. Check for an answer before asking the user and ask only for unresolved decisions or approval.
3. Compare the actual branch and changes (including untracked files) with the requested base and latest scope. Read the Agent’s recorded test commands and output for the latest changes. Never run project checks yourself. Use `byspace send` to have the same Agent repair gaps and run any missing or stale checks, then review the new evidence.
4. Before reporting, recheck for newer instructions and prior delivery. Report a verified result once in the originating conversation. Identify the Agent and branch, what changed, test evidence, limitations and remaining risks. Merge or release only with separate authorization.
