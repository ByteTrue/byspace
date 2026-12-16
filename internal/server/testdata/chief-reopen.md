# Chief first open and reopen (#163)

Run from the repository root with Node and an absolute path to Pi's installed `dist/cli.js`:

```sh
BYSPACE_TEST_PI_CLI="$PI_CLI" GOFLAGS=-p=2 go test ./internal/server -run '^TestChiefReopen' -count=1 -v
```

Without the variable only the in-process server case runs. The RPC case restarts Pi on a temporary session file after each clean close. The loopback model returns `MIST-731` only if the **current** user message includes the skill's private instruction and Oslo. This checks what Pi sends and delivers, not model judgment or live runtime collection.

| Observation           | nanobot bb7ea5f4                                                                              | Chief with Pi 1.10.0 on Windows                                                                                                                                               |
| --------------------- | --------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Empty workspace       | AGENTS, SOUL, USER, HEARTBEAT, memory/MEMORY, empty history, prompts README, skills directory | Same four root files and memory index; Wiki index, nine skills under .agents/skills; no initial journal                                                                       |
| First request         | Soul and tool rules once, stock AGENTS example, profile and memory omitted                    | Same except Pi reads the stock AGENTS example once                                                                                                                            |
| Both reopens          | Local rules, SI preference and Atlas once each, Wiki text absent                              | Same; user text on both sides of the Context region retains CRLF                                                                                                              |
| Skill source          | Built-in weather replaced by project weather; missing dependency filtered                     | Workspace weather edited in place. Context region and Pi each list the new description and the missing-dependency skill. Neither skill body appears in standing instructions. |
| Explicit weather call | Current message contains the project path and MIST-731 once                                   | Same; the local result is MIST-731. Pi receives 2, 4 and 6 messages across the three turns.                                                                                   |

Substitutions: nanobot → BySpace Chief; Python runtime → BySpace runtime and Pi; `cron` → `byspace chief cron`; `read_file` → provider file tool; `$weather Oslo` → Pi's `/skill:weather Oslo`. The Windows shell guidance stays in the runtime section. Pi does not interpret nanobot's dependency metadata.

## Calling the workspace skill

In Chief Telegram use `/skill weather Oslo`, which becomes `/skill:weather Oslo` for Pi. In Pi use the latter directly. After creating or editing the skill, reload before calling it. Put the file in the Chief workspace at `.agents/skills/weather/SKILL.md` with `name: weather` and a description. If discovery is disabled, ask the agent to read that exact file and follow it for Oslo.

To isolate discovery, vary the Pi launch arguments in the RPC test while keeping the cwd, prompt and local skill fixed. Inspect the last user message, since a workspace summary can outlive a skill:

- BySpace's default `--mode rpc --approve` expands the workspace path and body with or without `--no-extensions`.
- With `--no-skills` or `--no-approve` the last user message is the literal command. With `--no-skills` after sync the system message still includes one local description. Adding `--skill <absolute-workspace-SKILL.md>` alongside `--no-skills` restores expansion with the default approval setting.
- Add a second weather skill with body `Reply exactly: GLOBAL-311.` under the temporary `$PI_CODING_AGENT_DIR/skills/weather/SKILL.md`. Pi expands only the workspace copy. Remove the workspace file after sync and before launching Pi: the current message now contains the global path and GLOBAL-311, even though the stale local description remains.

## Reference comparison

To repeat the reference comparison, use Python with the pinned checkout's dependencies, `PYTHONPATH` pointing to the checkout and `python -B`. In a temporary home and workspace:

1. Run `nanobot.utils.helpers.sync_workspace_templates(root, silent=True)`, then `nanobot.agent.context.ContextBuilder(root).build_messages([], "hello")`.
2. Write the files in `customizeChiefWorkspace` from `chief_reopen_test.go`. For AGENTS concatenate the two user sections without Chief's region.
3. Repeat the sync and create a fresh builder for each of `check units` and `$weather Oslo`. Pass prior user turns and assistant replies (`ack`) as history. Compare the first and last message content separately and verify the files after each sync.
