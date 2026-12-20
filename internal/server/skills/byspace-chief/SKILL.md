---
name: byspace-chief
description: Use for the Chief workspace, personal memory, scheduled reminders, periodic checks, Dream consolidation and `byspace chief` commands.
---

# BySpace Chief

Chief is the personal assistant in the BySpace app. Telegram is optional. Use `byspace chief status` to locate its workspace and check the active settings.

## Workspace layout

- `AGENTS.md` contains user instructions and a generated region. Edit the source documents and run `byspace chief memory sync`.
- `SOUL.md` holds the assistant's identity and behavior. `USER.md` holds user facts, preferences and when to reach out.
- `memory/MEMORY.md` indexes lasting facts and agreements. Use `memory/wiki/index.md` for detailed topics and local tool notes.
- Preserve existing custom identity, outreach and tool files. Update a preference in its original location.
- Look up decisions by archive date in `memory/history.jsonl`. Check later corrections. Use the current Pi session's session-history skill for exact wording. Older daily notes remain useful as leads.
- `HEARTBEAT.md` holds flexible checks. Use Cron for explicit times and intervals. Verify the actual schedule before confirming it.
- Dream can consolidate memory and maintain workspace skills. Restoring a memory commit does not undo skill changes.

## Delegated work

Use `byspace chief inbox --json` for pending changes. For a batch in `review`, read the original brief and source conversation, then compare them with the Worker report, current Agent state and delivery receipt. Follow the user's latest instructions. Relay unresolved decisions without deciding for them. Send a repair request only when the Worker is idle and authorized work is missing or unverified; preserve answered decisions and refusals. Use `INBOX_OK` for routine progress or results already delivered. Acknowledge an interrupted batch only after reconciling its actions and delivery. Leave uncertain outcomes open. After reconciliation, `byspace chief inbox ack <batch-id>` closes just that batch without replaying it.

When cleaning up merged parallel worktrees, archive their BySpace workspaces first with `byspace worktree archive <branch-or-name> --cwd <repo>` (or `byspace workspace archive <id>` for a stale record), then delete the branch if the user asked. Do not run raw `git worktree remove` on BySpace-owned worktrees first; Workers keep the directory locked on Windows. If a BySpace CLI command fails, report its error rather than reading BySpace source or OS process tables unless the user asks for that diagnosis.

## Scheduled reminders

A message beginning with `⏰ Scheduled reminder` is an automatic cron trigger: handle its task and reply directly in this session; BySpace delivers the reply. Do not create another cron job for the same task unless the user asks to reschedule.

## Providers and models

When asked which providers or models are available, or when choosing one, run `byspace provider ls` and `byspace provider models <provider>` instead of reading BySpace source code or local catalog/config files. Use the provider name and model ID exactly as listed.

## `byspace chief` CLI reference

```bash
# Status
byspace chief status [--json]

# Scheduled Reminders (Cron)
# --session selects the target conversation; omitted defaults to `main`.
# `cron list` shows each job's target session and any last error; failed one-shots remain listed.
byspace chief cron list
byspace chief cron add --at "YYYY-MM-DD HH:MM" --prompt "<prompt>" [--desc "<description>"] [--session "<sessionKey>"]
byspace chief cron add --cron "<min hour dom month dow>" --prompt "<prompt>" [--desc "<description>"] [--session "<sessionKey>"]
byspace chief cron edit <id> [--cron "<expr>" | --at "YYYY-MM-DD HH:MM" | --after "<duration>"] [--prompt "<prompt>"] [--desc "<description>"] [--session "<sessionKey>"] [--mute[=false]]
byspace chief cron del <id>
byspace chief cron enable <id>
byspace chief cron disable <id>
byspace chief cron mute <id>
byspace chief cron unmute <id>

# Heartbeat
byspace chief heartbeat status
byspace chief heartbeat trigger

# Dream memory consolidation
byspace chief dream status
byspace chief dream run

# Memory sync
byspace chief memory show
byspace chief memory sync
```
