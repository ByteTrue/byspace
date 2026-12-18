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

Use `byspace chief inbox --json` for pending changes. For a batch in `review`, check the original Agent and Chief timelines and delivery receipts. Leave uncertain actions open. After reconciliation, `byspace chief inbox ack <batch-id>` closes just that batch without replaying it.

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
