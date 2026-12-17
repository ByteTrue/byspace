---
name: delegate-development
description: Start project work, continue or take over an Agent, check progress, change scope, stop or verify delivery.
---

Use the inherited BySpace CLI identity and Host. If blocked, report the obstacle.

## Choose the target

Match the Project root, Workspace and existing Agent with `byspace project ls --json`, `byspace workspace ls --json` and `byspace ls --json` as needed. Resolve ambiguity with the user before creating anything.

## Dispatch

For a new Agent, check `byspace agent profile ls --json` and `byspace agent profile show --json PROFILE_ID`. Match the requested Agent profile or choose by its notes. Use `--profile PROFILE_ID` alone for launch settings. For a direct model choice use `--provider PROVIDER --model MODEL` instead.

Pass only the user's goal, target, constraints, relevant project instructions and acceptance checks. Ask the Agent to follow the target's AGENTS.md and report changes, test results and remaining risks.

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
- Before delivery, verify the actual diff and tests against the latest requirements. Return gaps to the same Agent. Merge or release only with separate authorization.
