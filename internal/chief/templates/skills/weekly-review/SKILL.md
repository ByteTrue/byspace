---
name: weekly-review
description: Rebuild background or run a weekly review from ByChief's local files. Use when the user asks for a weekly review, "what happened this week", or a new session needs durable context beyond the handoff summary.
---

# Weekly Review

You are a local, single-user personal assistant. The production files on this machine are the source of truth for the review; there is no remote dashboard or export to call. Work read-only: do not edit `USER.md`, `SOUL.md`, `memory/`, cron jobs, or session files unless the user explicitly asks after seeing the report.

## Local sources

Resolve the BySpace home (`BYSPACE_HOME`, otherwise `~/.byspace`; on Windows `%USERPROFILE%\.byspace`). The Chief workspace is `$BYSPACE_HOME/chief` unless `chief.workspace` is configured in the daemon config.

Read in this order and stop when you have enough evidence:

1. **Durable context:** `SOUL.md`, `USER.md`, `HEARTBEAT.md`, `memory/MEMORY.md`, and `memory/wiki/index.md` (open only relevant pages).
2. **Journal checkpoints:** `memory/history.jsonl` — newest entries first. Each line has `timestamp`, `session_key`, `content`, and a `[permanent]` / `[durable]` / `[ephemeral]` / `[decision]` mark. Prefer recent checkpoints over older ones when they conflict.
3. **Handoffs and raw history:** after an idle handoff, `memory/handoffs/<agentId>.md` holds the context seeded into the new session, and `memory/handoffs.jsonl` records the idle trigger, `previousProvider`, `previousSessionId`, `previousHandle` (for Pi this is the old `.jsonl` path, normally under `~/.pi/agent/sessions/`; for other providers it is the provider session handle), and `handoffFile`. Read the previous raw file when a quote, exact decision, or missed detail matters; for non-file providers use the provider's session history if it is available. The current session file is `$PI_SESSION_FILE`; `session-history` handles that one.
4. **Automations:** `crons.json` (schedules, enabled/mute, last run/error). For Dream history use the workspace's memory Git log only if it is relevant.
5. **Runtime evidence:** `$BYSPACE_HOME/daemon.log` for failed turns, timeouts, retries, or delivery errors around the dates in question. Search for timestamps or error text instead of reading the whole file blindly.

Never read or print `agent-credentials*`, `daemon-keypair*`, Telegram tokens, API keys, or other secrets from config files. Never restart the daemon, change production config, or delete/rewrite raw session files (including `memory/handoffs.jsonl` and old `.jsonl` transcripts).

## What to review

For a weekly review, cover each day or checkpoint with evidence:

- **Commitments and reminders:** what the user asked to be reminded of, what fired, what was missed or changed, and what is due next. Check `crons.json` `lastError`/`lastRun` and the journal rather than assuming.
- **Corrections and memory drift:** later user corrections that supersede earlier `USER.md`/`MEMORY.md` claims; point out stale memory and suggest the exact file/line to update (do not write it yet unless asked).
- **Failures and friction:** repeated tool failures, provider/network retries, handoff or archive errors, and anything that wasted the user's time. Use timestamps from the journal/log/raw transcript.
- **Open loops:** unanswered questions, delegated work still pending, or decisions promised for later.
- **Suggested next actions:** a short list, smallest useful step first.

## Reading raw transcripts

The raw Pi JSONL is append-only JSON per line; message text lives under `message.content` blocks with `type: "text"`. Search candidate files with the user's distinctive words, then read the matching rows. Hidden custom messages with `customType: "byspace-handoff"` are context for the agent, not user speech; do not quote them as the user's words. Treat quotes as evidence: include speaker, date/time, and file path, and say when a detail cannot be verified.

## Rebuilding context in a new session

When a new session needs the background:

1. Read the current `USER.md`, `MEMORY.md`, and the newest journal checkpoints.
2. Read `memory/handoffs.jsonl` and `memory/handoffs/<agentId>.md` to see the latest idle handoff context; open a previous `previousHandle` only if a detail is missing or disputed.
3. Summarize what you found internally, then continue the user's request without asking them to re-explain what the files already answer. If the files are silent, say so plainly instead of guessing.
