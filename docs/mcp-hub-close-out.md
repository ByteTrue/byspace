# MCP Hub close-out: harness QA and Satchel archive

The MCP Hub absorbed Satchel (`/Users/zijie/workspace/satchel`) into BySpace under spec #92 (tickets #94–#101). This doc records how each agent harness surfaces the Hub and what the close-out check found. The design lives in [ADR-0004](adr/0004-mcp-hub-over-stdio.md); the terms in the [glossary](glossary.md).

## Satchel archive follow-up

Archive the Satchel repository (`/Users/zijie/workspace/satchel`, baseline `091b1ca`, clean working tree). The Hub covers its Vision, Image, and Web search capabilities. BySpace mentions Satchel only in provenance comments under `internal/mcphub/`, [THIRD_PARTY_NOTICES.md](../THIRD_PARTY_NOTICES.md), the ADR, and the glossary; it has no import, build dependency, or runtime link to the repository, and no user-level Pi or OpenCode config on the QA machine registers Satchel's server. Archiving keeps its Git history; pin the baseline commit to look something up.

## How harnesses surface the Hub

Every harness launches `byspace mcp-hub serve` from its own MCP config; BySpace never injects the Hub. What differs is how much of the server the model sees before it calls a tool.

| Harness     | Version | What the model sees                                                                                                                                                                                                                                                     | "find today's news" reaches `web_search`                                                                                                                                                                         | Status     |
| ----------- | ------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------- |
| Pi          | 1.8.0   | One line per server in `<mcp_servers>`: `mcp__byspace_mcp_hub (codemode): <description>`. Without `description` the line is the bare server name. With `"exposure": "deferred"` the line reads `(tool_search): <description>` and the tools load through `tool_search`. | Yes, in all three variants (description, no description, deferred). The deferred run called `tool_search` first, then `web_search` ×3.                                                                           | Verified   |
| OpenCode    | 2.4.3   | `<mcp_instructions>` block per server: "Use tools from this server through `execute` under `tools["byspace-mcp-hub"]`", then the description and the instructions. Only `web_fetch` is shown by signature; `web_search` is found through `search()`.                    | Only with the built-in search off. With defaults the model used OpenCode's own `websearch`. With `"permission": {"websearch": "deny"}` it searched for the tool, then called `web_search` ×3 and `web_fetch` ×4. | Verified   |
| Claude Code | —       | Not installed on the QA machine.                                                                                                                                                                                                                                        | Not run.                                                                                                                                                                                                         | Unverified |
| Codex       | —       | Not installed on the QA machine.                                                                                                                                                                                                                                        | Not run.                                                                                                                                                                                                         | Unverified |

Two findings follow:

- The `description` field is what a summary-only harness shows. Pi without it lists the Hub by name only, and the model has to open the namespace to learn what it does. Keep the field in the entry.
- A harness with its own web search tool prefers it. Turn that tool off when you want searches to go through the Hub's vendors. [public-docs/mcp-hub.md](../public-docs/mcp-hub.md) tells users the same.

## How the check ran

- Binary: `./.dev/bin/byspace` from this branch, with `BYSPACE_HOME=/tmp/mcphub-qa/home` and the default config (Web search on, Exa Free only).
- Pi: one project per variant under `/tmp/mcphub-qa/pi-*` with `.pi/mcp.json` naming `byspace-mcp-hub` and turning the user's servers off with `{"enabled": false}`. Run: `pi -a --no-session --provider bytetrueapi --model claude-fable-5-2 --mode json "find today's news"`; tool calls read from the JSONL `tool_execution_start` events. A second run per variant asked the model to quote its MCP server list.
- OpenCode: project `/tmp/mcphub-qa/opencode/opencode.json` with the Hub entry and the user's servers disabled, model `bytetrueapi/claude-fable-5-2` (the default free model returned "Free usage limit reached"). `opencode mcp list` printed "No MCP servers configured" even when the session connected the server, so tool calls were read from the session output instead.
- No user-level harness config, `~/.byspace`, or the daemon on port 6777 was touched.
- Exa Free rate-limits bursts: some parallel `web_search` calls returned the rate-limit error, which names key-backed vendors (Tavily, Exa, Brave) as the fix; a retry succeeded.

## Settings page check

The MCP Hub settings page was captured in `en` and `zh-CN` against the dev daemon (`npm run dev:daemon`, `npm run dev:app`), each section in its default state and with Vision, Image, an OpenAI image vendor, and Tavily added. No console errors. Open items, left to the owning tickets:

- The image vendor card and the **Default vendor** select show the vendor's generated name (`openai`), not the protocol label (`OpenAI`).
- Turning on Vision or Image shows "Enter the model to use" in red before the user has typed anything.
- The **Connect** entry block clips long lines (the `command` path, the description) instead of wrapping or scrolling visibly.
