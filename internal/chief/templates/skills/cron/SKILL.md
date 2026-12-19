---
name: cron
description: Schedule reminders and recurring tasks using the byspace chief cron CLI. Use when the user asks to be reminded at a specific time or wants a recurring scheduled task.
---

# Cron — Scheduled Reminders & Tasks

When a user asks to be reminded at a specific time ("remind me in 10 minutes", "at 3pm", "tomorrow at 9am", "every weekday at 9am"), run the `byspace chief cron` command using your shell execution tool.

## Usage

1. **One-time reminder** (`--at` accepts `RFC3339` with an explicit offset like `2026-05-01T15:00:00+08:00`, or `YYYY-MM-DD HH:MM` without a zone):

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

4. **Edit a task in place**:

   ```bash
   byspace chief cron edit <id> --cron "0 21 * * 0" --prompt "Updated prompt" --desc "Updated description"
   byspace chief cron edit <id> --at "2026-05-02 11:30" --session main
   byspace chief cron edit <id> --mute=false
   ```

   Use `edit` to change a job's schedule (`--cron`, `--at`, or `--after`), `--prompt`, `--desc`, `--session`, or `--mute` instead of deleting and recreating it. The job ID and history stay intact. `--help` prints the cron usage.

5. **Delete / Mute / Unmute a task**:
   ```bash
   byspace chief cron del <id>
   byspace chief cron mute <id>
   byspace chief cron unmute <id>
   ```

## When a scheduled reminder fires

A message beginning with `⏰ Scheduled reminder` is an automatic cron trigger. Handle its task and reply directly in this session; BySpace delivers the reply. Do not create another cron job for the same task unless the user asks to reschedule.

## Target session

By default a reminder is bound to the `main` session, so when it fires the prompt runs in the main Chief chat and the reply appears there. If the user is talking to you in another session (for example a Telegram chat), pass `--session <that session key>` so the result returns to that conversation instead. `byspace chief cron list` shows each job's target session and any last error.

## Timezone

A time or cron expression without an explicit zone runs in the Chief timezone: the host timezone the daemon detects by default, or the timezone pinned in Chief settings. Pass an explicit offset (`2026-05-01T15:00:00+08:00`) or an explicit `CRON_TZ=` prefix when the schedule must run in a specific zone.

## Important Rules

- Never promise a reminder unless the `byspace chief cron add` command succeeded; include the returned job ID in your confirmation. When editing, confirm the updated job ID after `byspace chief cron edit` succeeds.
- Do not just write reminders to `MEMORY.md` — that will not trigger a scheduled notification.
- For periodic monitoring without a fixed clock schedule, edit `HEARTBEAT.md` under `## Active Tasks` instead.
