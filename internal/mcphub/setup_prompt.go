package mcphub

import "strings"

// SetupPrompts are the setup prompt in each UI locale, keyed by locale.
type SetupPrompts struct {
	En   string `json:"en"`
	ZhCN string `json:"zh-CN"`
}

// SetupPromptsFor builds the message a user pastes into an agent so it registers the Hub in its
// own harness. The prompt is harness-agnostic: the agent translates the entry into its own MCP
// configuration format, keeps the description only where its harness supports one, and checks
// the tools after a reload. It never asks the agent to edit instruction files.
func SetupPromptsFor(entryJSON string) SetupPrompts {
	// Go raw strings can't hold backticks, so the templates spell the code fence {fence}.
	fill := strings.NewReplacer("{entry}", entryJSON, "{fence}", "```")
	return SetupPrompts{En: fill.Replace(setupPromptEn), ZhCN: fill.Replace(setupPromptZhCN)}
}

const setupPromptEn = `Register the BySpace MCP Hub as an MCP server in your harness. This is its server entry in the common mcpServers JSON format:

{fence}json
{entry}
{fence}

1. Add the entry to your harness's MCP server configuration, in the format your harness uses. Prefer the user-level (global) configuration so the Hub is available in every project, unless I say otherwise. Keep the server name byspace-mcp-hub, the command, the args, and env (when present) exactly as given.
2. Keep the description field if your harness supports a server description; drop it if your harness would reject it.
3. Reload or restart MCP servers the way your harness requires, then verify that the byspace-mcp-hub tools are listed and tell me which ones you see.

Do not edit any instruction files such as AGENTS.md or CLAUDE.md, and change nothing else.`

const setupPromptZhCN = `请把 BySpace MCP Hub 注册为你所在 harness 的 MCP 服务器。下面是它的服务器条目，采用通用的 mcpServers JSON 格式：

{fence}json
{entry}
{fence}

1. 按你的 harness 使用的格式，把这个条目加入它的 MCP 服务器配置。除非我另有说明，优先写入用户级（全局）配置，让 MCP Hub 在所有项目中可用。服务器名 byspace-mcp-hub、command、args 以及 env（如果有）都必须原样保留。
2. 如果你的 harness 支持服务器描述，保留 description 字段；如果它会因此拒绝配置，就删掉 description。
3. 按你的 harness 的方式重新加载或重启 MCP 服务器，然后确认 byspace-mcp-hub 的工具已经列出，并告诉我你看到了哪些工具。

不要编辑任何指令文件（例如 AGENTS.md 或 CLAUDE.md），也不要改动其他任何内容。`
