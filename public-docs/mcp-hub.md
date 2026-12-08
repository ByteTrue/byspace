---
title: MCP Hub
description: Give your agents web search, image understanding, and image and video generation through one MCP server that BySpace runs and you configure in settings.
nav: MCP Hub
order: 43
category: Configuration
---

# MCP Hub

The MCP Hub is a set of tools your host offers to agents as one MCP server, `byspace-mcp-hub`. It has three capabilities:

| Capability     | Tools                                                   | What the agent can do                                                       |
| -------------- | ------------------------------------------------------- | --------------------------------------------------------------------------- |
| **Web search** | `web_search`, `web_fetch`                               | Search the web for news, releases, and documentation, and read pages by URL |
| **Vision**     | `analyze_image`                                         | Read screenshots, error dialogs, charts, and photos through a vision model  |
| **Image**      | `generate_image`, `generate_video`, `generation_result` | Make and edit images, and make short videos                                 |

You set the Hub up once per host, then add it to each agent's own MCP configuration. BySpace never adds it to the agents it launches for you.

## Turn on capabilities

Open **Settings → your host → MCP Hub**. Each capability has its own section with a switch. Out of the box, **Web search** is on with the vendors that need no key, tried in this order: **Exa Free**, **You.com**, **Bing**. **Vision** and **Image** are off.

Vendor, model, and key changes apply on the agent's next tool call. Turning a capability on or off changes which tools the Hub offers, so it applies in each agent's next session.

API keys and custom header values are write-only: once saved, the field shows **Saved. Type to replace it.** and never shows the value again. Use **Clear** to remove one. The Hub keeps them in `mcp-hub.json` under your BySpace home, readable only by your user.

### Web search

Add vendors under **Vendors** and drag them into the order you want them tried. When a vendor fails or is rate-limited, the search falls through to the next one.

| Vendor                                                                                  | Needs                                                      |
| --------------------------------------------------------------------------------------- | ---------------------------------------------------------- |
| Exa Free, Bing                                                                          | Nothing                                                    |
| You.com                                                                                 | Nothing for 100 searches a day; an API key lifts the limit |
| SearXNG                                                                                 | Base URL of your instance                                  |
| Bocha, Tavily, Exa, Brave, Jina, Firecrawl, DeepSeek, Volcengine, Tencent WSA, TinyFish | API key                                                    |

The free vendors rate-limit busy users, and Bing can block automated searches. If searches keep failing, add a key-backed vendor such as Tavily, Exa, or Brave and drag it where you want it in the chain.

**Web fetch proxy** sets an HTTP proxy that `web_fetch` uses to reach pages.

### Vision

Choose the **Protocol** your vision model speaks (OpenAI Chat Completions, OpenAI Responses, Anthropic Messages, or Google Generative AI), then its **Model** and **API key**. Leave **Base URL** empty to use the protocol's default endpoint, or point it at a compatible gateway.

### Image

Add one or more **Image vendors** by protocol (OpenAI, Google Gemini, Alibaba Cloud DashScope, Volcengine Ark, or OpenRouter), each with its own **API key** and optional **Base URL**. Then pick the **Default vendor**, **Model**, and **Resolution** that `generate_image` uses.

**Video vendor** turns on `generate_video` through OpenAI Videos or Volcengine Ark. Leave it at **None** to offer images only.

**Image folder** and **Video folder** are where files land when the agent doesn't name a path. They must be absolute paths.

Vision, each image vendor, and the video vendor have an **Advanced → Custom headers** list for gateways that need extra headers.

## Connect an agent

The **Connect** section at the bottom of the page shows the MCP server entry for this host. Connect each agent one of two ways:

- **Copy MCP server entry** and add it to the agent's MCP configuration yourself.
- **Copy setup prompt** and paste it into the agent. The agent registers the entry in its own configuration format, preferring user-level config so the Hub works in every project, then reloads and checks the tools.

The entry runs the `byspace` binary itself. When `~/.local/bin/byspace` links to the running app, the entry uses that link so it survives app updates:

```json
{
  "mcpServers": {
    "byspace-mcp-hub": {
      "command": "/Users/you/.local/bin/byspace",
      "args": ["mcp-hub", "serve"],
      "description": "Web search: news, current events, latest releases, documentation, and anything after your training cutoff; read web pages by URL."
    }
  }
}
```

The `description` lists the capabilities that are on, so an agent that shows MCP servers as one-line summaries knows when to reach for the Hub. Keep it if your agent's config accepts the field. After you turn a capability on or off, copy the entry into your agents again so the description matches.

An agent with its own web search tool may use it instead of the Hub. Turn the built-in tool off to send searches through your Hub vendors; in OpenCode, set `"permission": { "websearch": "deny" }`.

If your host runs with a non-default `BYSPACE_HOME`, the entry also carries it in `env`, so the Hub reads the same settings.

You can print the same entry from a terminal with `byspace mcp-hub config`. See the [CLI reference](/docs/cli#mcp-hub).

## Relative paths follow the agent

Your agent starts the Hub as its own child process, in the agent's working directory. Relative paths in tool calls resolve against that directory:

- `analyze_image` with `screenshots/error.png` reads the file from the agent's project.
- `generate_image` or `generate_video` with `path: "assets/"` saves into the agent's project. Without `path`, files go to the **Image folder** or **Video folder**.

Paths starting with `~/` and `file://` URLs work too. Generated files never overwrite an existing file; the Hub numbers the new one instead.
