---
name: cron
description: Schedule reminders and recurring tasks using the byspace chief cron CLI. Use when the user asks to be reminded at a specific time or wants a recurring scheduled task.
---

# Cron — Scheduled Reminders & Tasks

When a user asks to be reminded at a specific time ("remind me in 10 minutes", "at 3pm", "tomorrow at 9am", "every weekday at 9am"), run the `byspace chief cron` command using your shell execution tool.

## Usage

1. **One-time reminder** (`--at` accepts `RFC3339` like `2026-05-01T15:00:00+08:00` or local `YYYY-MM-DD HH:MM`):

   ```bash
   byspace chief cron add --at "2026-05-01 15:00" --prompt "Remind the user to drink water" --desc "Drink water reminder"
   ```

   To compute a relative time (e.g. "in 10 minutes"), check current time with `date` and pass the target timestamp to `--at`.

2. **Recurring scheduled task** (`--cron` accepts standard 5-field cron `min hour dom month dow`):

   ```bash
   byspace chief cron add --cron "0 9 * * 1-5" --prompt "Check today's priorities and send a morning summary" --desc "Weekday morning briefing"
   ```

3. **List scheduled tasks**:

   ```bash
   byspace chief cron list
   ```

4. **Delete / Mute / Unmute a task**:
   ```bash
   byspace chief cron del <id>
   byspace chief cron mute <id>
   byspace chief cron unmute <id>
   ```

## Important Rules

- Do not just write reminders to `MEMORY.md` — that will not trigger a scheduled notification.
- For periodic monitoring without a fixed clock schedule, edit `HEARTBEAT.md` under `## Active Tasks` instead.
