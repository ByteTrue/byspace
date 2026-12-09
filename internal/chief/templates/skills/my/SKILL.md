---
name: my
description: Inspect or troubleshoot the agent's runtime state, adjust runtime settings, or keep temporary session notes.
---

<!-- Adapted from nanobot v0.5.0 `nanobot/skills/my/SKILL.md`: nanobot's `my` tool (model_preset, max_iterations, context_window_tokens, workspace_sandbox) is replaced by the `byspace chief` CLI, and its in-memory scratchpad by `memory/scratchpad.md` in this workspace. -->

# My Runtime

Look after your own runtime: see what it is doing, change how it runs, and keep notes for yourself that do not belong in long-term memory.

Use the agent workspace named under `## Workspace` in your workspace context, or the current workspace when no separate root is listed. All paths below are relative to that root.

## How to use

1. **Identify the situation** from the categories below.
2. **Inspect first.** Read the state with a `byspace chief` read command.
3. **If you set**, tell the user what will change before an impactful change, change one thing at a time, and read the setting back afterwards.
4. **For temporary notes**, write them to `memory/scratchpad.md` and nowhere else.

## When to check

**Diagnose before explaining.** When something does not work, check your state first.

| Question                                                            | Command                                          |
| ------------------------------------------------------------------- | ------------------------------------------------ |
| Is the daemon up? Which provider, model and thinking level am I on? | `byspace chief status`                           |
| What settings are in effect?                                        | `byspace chief config get`                       |
| What is one setting?                                                | `byspace chief config get <key>`                 |
| When does Dream run next, what did it last do?                      | `byspace chief dream status`                     |
| Is the heartbeat on, what does it check?                            | `byspace chief heartbeat status`                 |
| Which cron jobs and reminders are scheduled?                        | `byspace chief cron list`                        |
| What is in long-term memory?                                        | `byspace chief memory show`                      |
| Which skills and commands do I have?                                | `byspace chief skills`, `byspace chief commands` |
| Which sessions exist?                                               | `byspace chief session list`                     |

## When to set

**Only set when the benefit is clear and the user is informed.**

| Change                                                  | Command                                                             |
| ------------------------------------------------------- | ------------------------------------------------------------------- |
| One Chief setting                                       | `byspace chief config set <key> <value>`                            |
| Stop the heartbeat                                      | `byspace chief heartbeat pause`                                     |
| Start the heartbeat again                               | `byspace chief heartbeat resume`                                    |
| Add a cron job or a one-off reminder                    | `byspace chief cron add --prompt <text> --cron <expr>`              |
| Remove a cron job                                       | `byspace chief cron delete <id>`                                    |
| Switch a cron job on or off                             | `byspace chief cron enable <id>`, `byspace chief cron disable <id>` |
| Silence a cron job's notifications                      | `byspace chief cron mute <id>`, `byspace chief cron unmute <id>`    |
| Consolidate memory now                                  | `byspace chief dream run`                                           |
| Refresh the workspace context from the memory files     | `byspace chief memory sync`                                         |
| Work in another session                                 | `byspace chief session switch <session_id>`                         |
| Archive the other sessions, or bring archived ones back | `byspace chief session archive`, `byspace chief session unarchive`  |

`config set` takes exactly these keys:

| Key                                                  | What it sets                                                                                                       |
| ---------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------ |
| `model`                                              | the model the sessions run on                                                                                      |
| `thinkingOptionId`                                   | the reasoning effort                                                                                               |
| `modeId`                                             | the permission mode                                                                                                |
| `timezone`, `timezoneMode`                           | the wall clock cron and heartbeat follow (`auto` or `manual`)                                                      |
| `sessionTtlMinutes`                                  | how long a session may sit idle before its checkpoint is archived and its runtime is collected; `0` turns that off |
| `heartbeat.enabled`, `heartbeat.intervalMins`        | the periodic check and its interval                                                                                |
| `dream.enabled`, `dream.intervalHours`, `dream.cron` | memory consolidation and when it runs                                                                              |
| `dream.modelOverride`                                | the model Dream runs on; empty means the session model                                                             |

- **Warn before an impactful change.** Say what will change and why before changing `model`, `thinkingOptionId`, `modeId`, `timezone` or `timezoneMode`: they change how every later turn runs.
- **Change one thing at a time**, then read it back with `byspace chief config get <key>`.
- **A rejected value comes back from the daemon as it is.** Read the message, fix the value and retry; do not work around it.

## The scratchpad

`memory/scratchpad.md` is for notes you need during this session and not afterwards: what you are in the middle of, a value you will use again in a few turns, a reminder to yourself.

- It is never committed to the memory repository, never archived into the journal and never part of the workspace context, so nothing you write there becomes long-term memory.
- It lasts as long as the session does and is shared by the sessions of this runtime; it is not private storage.
- No secrets: no API keys, passwords, tokens or personal data.
- A durable fact, preference or correction belongs in memory instead (see the memory skill).
- Dream leaves it alone.

## Anti-patterns

- **Don't check every turn.** A read costs a tool call. Check when you need the information, not reflexively.
- **Don't change settings nobody asked you to change.**
- **Don't keep durable facts in the scratchpad.** They belong in memory.
- **Don't write secrets anywhere in the workspace.**

## Constraints

- `config set` accepts only the keys in the table above; anything else is refused before it reaches the daemon.
- A setting is stored in the daemon's config and reloaded for the running Chief, so a change lasts until it is changed again.
- Every change goes through the daemon: when the daemon is unreachable nothing is written.
- The scratchpad is never committed, never archived and never in the workspace context.

## Related tools

| Need                             | Use                                              | Persists?                      |
| -------------------------------- | ------------------------------------------------ | ------------------------------ |
| Temporary notes for this session | `memory/scratchpad.md` (this skill)              | For the session; not in memory |
| Long-term facts                  | the memory skill (`memory/MEMORY.md`, `USER.md`) | Yes                            |
| Runtime inspection and settings  | `byspace chief` (this skill)                     | Yes                            |

**Rule of thumb:** Durable facts? Memory. Temporary notes? Scratchpad.
