---
name: byspace-chief
description: Use for the Chief workspace, personal memory, scheduled reminders, periodic checks, Dream consolidation and `byspace chief` commands.
---

# BySpace Chief (ByChief)

Chief runs as your personal AI assistant in `$BYSPACE_HOME/chief`, connected simultaneously to the BySpace Web UI and Telegram.

## Workspace layout

- `AGENTS.md` — Workspace instructions. Change the source documents to update the generated context.
- `IDENTITY.md` — Assistant name and role
- `TOOLS.md` — Verified local tool experience
- `PROACTIVITY.md` — When to reach out, quiet hours and exceptions
- `SOUL.md` — Chief's persona, values, and behavioral principles
- `USER.md` — User profile, communication preferences, and habits
- `HEARTBEAT.md` — Periodic tasks checked at the configured interval
- `memory/daily/YYYY-MM-DD.md` — Decisions and corrections by archive date. Use the session-history skill for exact quotes.
- `memory/MEMORY.md` — Compact long-term memory index (< 100 lines)
- `memory/wiki/` — Detailed structured knowledge pages (`memory/wiki/index.md`, `memory/wiki/<topic>.md`)
- `memory/history.jsonl` — Conversation checkpoints written by the archiver, read by Dream consolidation
- `.agents/skills/` — Built-in and custom skills inside the Chief workspace

## Delegated work

Use `byspace chief inbox --json` for pending changes. For a batch in `review`, check the original Agent and Chief timelines and delivery receipts. Leave uncertain actions open. After reconciliation, `byspace chief inbox ack <batch-id>` closes just that batch without replaying it.

## `byspace chief` CLI reference

```bash
# Status
byspace chief status [--json]

# Scheduled Reminders (Cron)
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
byspace chief memory status
byspace chief memory sync
```
