---
name: byspace-chief
description: Reference for ByChief personal AI assistant workspace ($BYSPACE_HOME/chief), two-layer memory system, scheduled reminders (cron), periodic heartbeat tasks, Dream memory consolidation, and `byspace chief` CLI workflows.
---

# BySpace Chief (ByChief)

Chief runs as your personal AI assistant in `$BYSPACE_HOME/chief`, connected simultaneously to the BySpace Web UI and Telegram.

## Workspace layout

- `AGENTS.md` — Workspace instructions with auto-synced `SOUL.md`, `USER.md`, and `memory/MEMORY.md` context block
- `SOUL.md` — Chief's persona, values, and behavioral principles
- `USER.md` — User profile, communication preferences, and habits
- `HEARTBEAT.md` — Periodic tasks checked automatically every 30 minutes
- `memory/MEMORY.md` — Compact long-term memory index (< 100 lines)
- `memory/wiki/` — Detailed structured knowledge pages (`memory/wiki/index.md`, `memory/wiki/<topic>.md`)
- `memory/history.jsonl` — Conversation checkpoints written by the archiver, read by Dream consolidation
- `.agents/skills/` — Built-in and custom skills inside the Chief workspace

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
