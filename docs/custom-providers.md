# Custom Provider Configuration

Everything beyond the four built-in providers (Claude Code, Codex, OpenCode, Pi) lives under
`agents.providers` in `$BYSPACE_HOME/config.json` (typically `~/.byspace/config.json`). You can point
a built-in provider at a different API backend, add ACP agents, override the launch binary, disable
a provider, or run several profiles against the same underlying provider.

```json
{
  "version": 1,
  "agents": {
    "providers": {
      "provider-id": {}
    }
  }
}
```

Provider IDs must match `/^[a-z][a-z0-9-]*$/`. Every custom entry needs `extends` (a built-in
provider ID, an opt-in native provider ID such as `omp`/`muse`/`agy`/`antigravity`, another
configured provider ID, or `"acp"`) and a `label`; an entry extending `"acp"` also needs `command`.
Run `byspace reload` after editing — provider changes apply to future launches without restarting
the daemon.

For the contract a provider adapter must keep, see [providers.md](providers.md).

## Table of Contents

- [Extending a built-in provider](#extending-a-built-in-provider)
- [Third-party Anthropic-compatible endpoints](#third-party-anthropic-compatible-endpoints)
- [Codex with a custom OpenAI-compatible endpoint](#codex-with-a-custom-openai-compatible-endpoint)
- [Multiple profiles](#multiple-profiles)
- [Custom binary](#custom-binary)
- [Disabling a provider](#disabling-a-provider)
- [ACP providers](#acp-providers)
- [Models and thinking options](#models-and-thinking-options)
- [Provider override reference](#provider-override-reference)

## Extending a built-in provider

`extends` creates a new entry that inherits a base provider's protocol and launch behavior,
with its own label, environment, and models. Point `env` at a different backend:

```json
{
  "agents": {
    "providers": {
      "my-claude": {
        "extends": "claude",
        "label": "My Claude",
        "description": "Claude with custom API endpoint",
        "env": {
          "ANTHROPIC_API_KEY": "sk-ant-...",
          "ANTHROPIC_BASE_URL": "https://my-proxy.example.com/v1"
        }
      }
    }
  }
}
```

A derived provider inherits the base provider's configured `command` when it omits its own,
layers its `env` over the base environment, and keeps both providers' `disallowedTools` restrictions.
Its label, enabled state, model list, and permission-related options remain independent; disabling
the base provider does not disable a separately configured derived provider.

The provider `env` is the baseline for the agent process; a per-agent env rides on top of it.
Use `unsetEnv` to remove inherited variables before those overlays are applied. An `env` value
can set a removed key again; an empty string remains an empty value, not a deletion. Neither layer
can replace the daemon-assigned BySpace identity. Removed keys stay absent during command lookup,
version checks, catalog discovery, and launch. Windows environment keys are case-insensitive.
A changed launch environment invalidates cached catalogs and prevents quota data from another
environment being shown as the last successful result.

Provider launches preserve your proxy settings and add only `127.0.0.1`, `localhost`, and `::1`
to `NO_PROXY` so local provider RPCs stay local. Existing exclusions and wildcards are retained.
These changes affect child processes, not the daemon environment or host configuration.

Valid `extends` values: the built-in providers `claude`, `codex`, `opencode`, and `pi`; the opt-in
native providers `omp`, `muse`, `agy`, and `antigravity`; another configured provider ID (for
example a configured ACP preset such as `copilot` or `hermes`, so aliases can share its command and
environment); and `"acp"` for a generic ACP agent. The base entry must resolve to a supported
provider with a valid launch; unknown, disabled optional, cyclic, or commandless ACP bases are
rejected.

## Third-party Anthropic-compatible endpoints

Several vendors expose their own models through an Anthropic-compatible API, so Claude Code can
drive them by pointing `ANTHROPIC_BASE_URL` at the vendor and supplying the vendor's key. These are
**not** Anthropic Claude models. They share one shape: `extends: "claude"`, the vendor endpoint and
auth env, an explicit `models` list, and `disallowedTools: ["WebSearch"]`.

| Vendor                                                                                                | `ANTHROPIC_BASE_URL`                                        | Auth env                                                      | Models                                             |
| ----------------------------------------------------------------------------------------------------- | ----------------------------------------------------------- | ------------------------------------------------------------- | -------------------------------------------------- |
| [Z.AI (Zhipu)](https://z.ai)                                                                          | `https://api.z.ai/api/anthropic`                            | `ANTHROPIC_AUTH_TOKEN` (the Z.AI key)                         | `glm-5.1`, `glm-5-turbo`, `glm-4.7`, `glm-4.5-air` |
| [Alibaba Qwen coding plan](https://www.alibabacloud.com/help/en/model-studio/claude-code-coding-plan) | `https://coding-intl.dashscope.aliyuncs.com/apps/anthropic` | `ANTHROPIC_AUTH_TOKEN` (plan key `sk-sp-…`, Singapore region) | `qwen3.5-plus`, `qwen3-coder-next`, `kimi-k2.5`    |

Qwen pay-as-you-go (no subscription) uses `https://dashscope-intl.aliyuncs.com/apps/anthropic` with
`ANTHROPIC_API_KEY` (a standard `sk-…` Model Studio key) instead of `ANTHROPIC_AUTH_TOKEN`.

Worked example (Z.AI):

```json
{
  "agents": {
    "providers": {
      "zai": {
        "extends": "claude",
        "label": "ZAI",
        "env": {
          "ANTHROPIC_AUTH_TOKEN": "<your-zai-api-key>",
          "ANTHROPIC_BASE_URL": "https://api.z.ai/api/anthropic",
          "API_TIMEOUT_MS": "3000000"
        },
        "disallowedTools": ["WebSearch"],
        "models": [
          { "id": "glm-5-turbo", "label": "GLM 5 Turbo", "isDefault": true },
          { "id": "glm-5.1", "label": "GLM 5.1" }
        ]
      }
    }
  }
}
```

`API_TIMEOUT_MS` extends the request timeout — these endpoints can be slower than direct Anthropic.
If you get auth errors after switching, run `/logout` inside Claude Code first.

**Why `disallowedTools: ["WebSearch"]`.** `WebSearch` is an Anthropic-only server-side tool; a
third-party endpoint rejects it. `disallowedTools` reaches Claude Code as `--disallowedTools` deny
rules, which drop the named tools from the model's context. List any tool the endpoint does not
support.

## Codex with a custom OpenAI-compatible endpoint

Codex talks to the OpenAI Responses API. An explicitly configured provider extending `"codex"`
can select a compatible endpoint through its own `env.OPENAI_BASE_URL`. BySpace passes a named
native provider to Codex on start, resume and rewind; it does not rewrite personal Codex config files.
An inherited process environment, the built-in `codex` entry, or an ACP provider does not opt into
this routing.

```json
{
  "agents": {
    "providers": {
      "my-codex": {
        "extends": "codex",
        "label": "My Codex",
        "env": {
          "OPENAI_BASE_URL": "https://gateway.example.com/v1"
        },
        "models": [{ "id": "custom-model", "label": "Custom Model", "isDefault": true }]
      }
    }
  }
}
```

- The endpoint must speak the **Responses API**, not only chat completions. A root URL gains `/v1`;
  an existing `/v1` is retained, and a trailing `/responses` and trailing slashes are removed.
  URLs containing user information, a query or a fragment are rejected without echoing their value.
- Keyless local endpoints need no authentication fields. If the explicit provider environment has a
  nonblank `OPENAI_API_KEY`, native config gets only `env_key: "OPENAI_API_KEY"` and
  `requires_openai_auth: false`. An effective launch environment that removes or blanks the key
  omits those fields. An ambient key alone never enables them. BySpace does not read an account,
  fetch a credential, or copy the key into a thread or Agent record.
- Set `models` explicitly. BySpace does not discover a custom endpoint's model IDs or contact the
  endpoint to verify them. Wrapper arguments, native options and MCP configuration still apply.
- Each entry uses `byspace:<provider-id>` as its native identity. Listing checks the identity returned
  by Codex as well as requesting a native filter, so different entries cannot claim each other's
  threads. Resume reads the saved identity first and refuses an unowned or missing identity.
  Compatible legacy threads using the entry's unprefixed ID retain that ID on resume and rewind;
  Codex built-in IDs such as `openai` and `ollama` are never treated as legacy custom identities.
- To run several endpoints side by side, define entries with different IDs and labels. To override
  only the binary without selecting an endpoint, omit `OPENAI_BASE_URL` and use `command` — see
  [Custom binary](#custom-binary). Those endpoint-free aliases and built-in Codex use the native
  app-server's selected-provider listing scope. Aliases sharing native config can therefore list the
  same sessions, including legacy unprefixed custom provider names: that scope is not proof of
  BySpace ownership. Unlike the pinned reference, BySpace refuses `byspace:` threads without an
  explicit endpoint integration, even if native config selects that namespace.

## Multiple profiles

Create as many entries as you want against the same built-in provider. Each appears as a separate
option in the app with its own credentials and models:

```json
{
  "agents": {
    "providers": {
      "claude-work": {
        "extends": "claude",
        "label": "Claude (Work)",
        "env": { "ANTHROPIC_API_KEY": "sk-ant-work-..." }
      },
      "claude-personal": {
        "extends": "claude",
        "label": "Claude (Personal)",
        "env": { "ANTHROPIC_API_KEY": "sk-ant-personal-..." }
      }
    }
  }
}
```

A "profile" here is a provider alias — not an **Agent profile** (a named bundle of provider, model,
mode, thinking option, and features under `daemon.agentProfiles`). See [glossary.md](glossary.md)
for the three senses of the word. Combine aliases with `models` to pin a model per profile.

## Custom binary

`command` is an array — first element is the binary, the rest are arguments. It fully replaces the
default launch command for that provider, built-in or derived:

```json
{
  "agents": {
    "providers": {
      "claude": { "command": ["/opt/claude-nightly/claude"] },
      "my-codex": {
        "extends": "codex",
        "label": "Codex (Custom Build)",
        "command": ["/home/user/codex-dev/target/release/codex"]
      }
    }
  }
}
```

The binary must exist on the system; BySpace marks the provider unavailable if it cannot resolve it.
A `<PROVIDER>_COMMAND` environment variable overrides the configured binary at launch.

### Offline update checks

Set `daemon.providerUpdateChecks` to `false` in `$BYSPACE_HOME/config.json` to prevent provider
installation checks from contacting release feeds or running a native `update --check` command:

```json
{
  "daemon": {
    "providerUpdateChecks": false
  }
}
```

This host-wide policy applies to automatic checks and the Settings refresh action. Version
inspection still runs the configured CLI's `--version`; an explicit **Update** still runs its
supported native updater. It does not prevent a provider CLI from making its own network requests.
Use controlled local CLIs when a test must be entirely offline. The isolated browser daemon helper
writes this policy before startup, including for real-provider workers, without changing discovery
or the dedicated local updater fixture.

### Pi-compatible forks

A fork that keeps Pi's `--mode rpc` API extends `pi` and replaces the command:

```json
{
  "agents": {
    "providers": {
      "my-pi-fork": {
        "extends": "pi",
        "label": "My Pi Fork",
        "command": ["my-pi-fork"]
      }
    }
  }
}
```

Launching and resuming go through the configured command (`my-pi-fork --mode rpc --session <file>`).
BySpace reads the fork's session list from the fork's own `settings.json` `sessionDir` (project-local
`.pi/settings.json` first, then the global agent dir), falling back to the default sessions directory.
`options.sessionDir` overrides that discovery for listing and import, and `options.rpcTimeoutMs` /
`options.extensionTimeoutMs` apply the fork's RPC and extension-result timeouts.

## Disabling a provider

`enabled: false` hides a provider from the app and CLI. It works for built-in and custom entries;
all built-in providers are enabled by default. Set `enabled: true` or remove the field to re-enable.

```json
{
  "agents": {
    "providers": {
      "codex": { "enabled": false }
    }
  }
}
```

## ACP providers

The [Agent Client Protocol (ACP)](https://agentclientprotocol.com) is an open standard for editors
talking to AI coding agents — think LSP for agents. Any agent that speaks ACP over JSON-RPC 2.0 on
stdio can be added with `extends: "acp"`.

Settings → Agents → Add provider lists ACP presets. Search by name or ID. Adding a preset saves
its configuration and refreshes its runtime models and modes. Browsing leaves your configuration
unchanged. An existing provider with the same ID appears as **Added**, even when disabled.

Two presets use the CLI on the daemon host's `PATH`. Install and sign in there first.

| Preset                                | Host setup                                                                                | Launch                                              |
| ------------------------------------- | ----------------------------------------------------------------------------------------- | --------------------------------------------------- |
| Antigravity (`agy`)                   | [Install Google Antigravity CLI](https://antigravity.google/docs/getting-started?tab=cli) | [agy acp](https://antigravity.google/docs/cli/acp/) |
| Muse Code (`muse-code`, experimental) | [Install Meta Muse Code](https://dev.meta.ai/docs/muse-code)                              | `muse acp` with `MUSE_EXPERIMENTAL_ACP=on`          |

Muse Code's experimental switch comes from the [ACP registry](https://cdn.agentclientprotocol.com/registry/v1/latest/registry.json).
Support depends on your installed build. The preset sets the variable only for Muse Code. If you
configure it manually, include the variable in the provider's `env` as well as the command.

For providers outside the catalog, use **Copy setup prompt** and paste it into an agent on the daemon
host. The prompt contains the absolute path to BySpace's on-demand ACP configuration guide; the agent
reads that file and uses the canonical CLI writer below. BySpace does not install the guide in an
agent skill directory.

### Adding a generic ACP provider

Use the canonical writer with the agent's documented ACP argv. For Antigravity's `agy` CLI:

```bash
byspace provider add acp --id agy --label Antigravity -- agy acp
byspace daemon reload
byspace provider diagnostic agy
byspace provider check agy
```

The writer validates the ID, label, and complete argv, then saves exactly this minimal entry while
preserving sibling configuration:

```json
{
  "agents": {
    "providers": {
      "agy": {
        "extends": "acp",
        "label": "Antigravity",
        "command": ["agy", "acp"]
      }
    }
  }
}
```

An identical rerun is a no-op; a conflicting existing ID is rejected. Add `env`, `params`, or model
overrides separately only when the agent requires them.

The whole `command` argv matters: the first element is the launcher, the rest are passed verbatim.
An ACP flag can be a flag (`gemini --acp`), a subcommand (`agy acp`), or a package runner
(`npx -y @google/gemini-cli --acp`).

When you launch an ACP agent, BySpace spawns the process, sends an `initialize` JSON-RPC request,
and the agent reports its capabilities, modes, and models at runtime. Prompts, streamed responses,
tool calls, and permission requests flow over stdin/stdout. Permission requests surface in BySpace
as confirm prompts for you to answer.

**BySpace tools do not reach an ACP agent automatically.** The daemon forwards configured MCP
servers but does not inject its own MCP server. The ACP onboarding template is read on demand from
`$BYSPACE_HOME/resources/byspace-provider-adapter`; it is not an installed skill.

### Client capabilities

By default an ACP agent runs filesystem operations in its own environment while terminal operations
run through BySpace on the host. `params.clientCapabilities` changes which operations BySpace
handles:

```json
{
  "agents": {
    "providers": {
      "container-agent": {
        "extends": "acp",
        "label": "Container Agent",
        "command": ["container-agent", "acp"],
        "params": {
          "clientCapabilities": {
            "fs": { "readTextFile": true, "writeTextFile": true },
            "terminal": false
          }
        }
      }
    }
  }
}
```

Set `terminal: false` for an agent that manages its own terminal (a container or remote environment)
so command execution stays inside it. When delegating filesystem operations to BySpace
(`fs.readTextFile` / `fs.writeTextFile` true), the agent and BySpace must share equivalent absolute
workspace paths. Overrides are partial — only the flags you name change.

### Diagnostics

`byspace provider diagnostic <id>` reports the configured command, the resolved launcher binary, its
`--version` output, PATH matches, and the daemon's PATH. It resolves the command the way launch does
(a `<PROVIDER>_COMMAND` env var beats the configured binary), so a provider installed where the
daemon cannot see it shows `Resolved path: not found`. For a package-runner command the version
probe keeps the package spec (`npx -y @google/gemini-cli --version`), diagnosing the agent package
rather than just proving `npx` exists.

The diagnostic does **not** start an ACP session — it proves the launcher resolves and reports a
version, not that the agent answers `initialize`. Run `byspace provider check <id>` for the protocol
check: launch, initialization, a temporary session, a real text turn, assistant output, and terminal
completion. Image, native continuation, and model/mode/thinking checks run only when advertised.
Each operation prints `PASS`, `FAIL`, or `SKIP`; any failure makes the command exit non-zero. For agy,
the model check currently reports `FAIL` because agy does not return fresh negotiated-state evidence
after `session/set_model`; the other advertised checks can still pass. The check uses a temporary
directory and does not create BySpace agents or workspaces.

### Examples

Gemini CLI (`--acp` flag) and Hermes (`acp` subcommand):

```json
{
  "agents": {
    "providers": {
      "gemini": { "extends": "acp", "label": "Google Gemini", "command": ["gemini", "--acp"] },
      "hermes": { "extends": "acp", "label": "Hermes", "command": ["hermes", "acp"] }
    }
  }
}
```

Install Gemini CLI with `npm install -g @google/gemini-cli` (it handles its own Google auth). Install
Hermes per its [docs](https://hermes-agent.nousresearch.com/docs/user-guide/features/acp) and
configure credentials in `~/.hermes/`.

## Models and thinking options

`models` replaces the model list outright — a fixed list works even when the provider is not
installed. `additionalModels` merges on top of the runtime-discovered list (or on top of `models`
when both are set): a new `id` is appended, an existing `id` is updated in place, and an addition
marked `isDefault` demotes every other default. Use `additionalModels` to add or relabel a few
entries without redeclaring the whole list:

```json
{
  "agents": {
    "providers": {
      "gemini": {
        "extends": "acp",
        "label": "Google Gemini",
        "command": ["gemini", "--acp"],
        "additionalModels": [
          { "id": "experimental-model", "label": "Experimental", "isDefault": true },
          { "id": "gemini-2.5-pro", "label": "Gemini 2.5 Pro (preferred)" }
        ]
      }
    }
  }
}
```

### Claude settings.json model discovery

The built-in `claude` provider and profiles extending it use the profile's `CLAUDE_CONFIG_DIR` and
`ANTHROPIC_BASE_URL` when set. By default, discovery reads `~/.claude/settings.json` (or
`$CLAUDE_CONFIG_DIR/settings.json`) and appends concrete IDs in picker order: `modelPicker.options`
first, then the top-level `model`, then these `env` keys — `ANTHROPIC_MODEL`,
`ANTHROPIC_SMALL_FAST_MODEL`, `ANTHROPIC_DEFAULT_FABLE_MODEL`, `ANTHROPIC_DEFAULT_OPUS_MODEL`,
`ANTHROPIC_DEFAULT_SONNET_MODEL`, `ANTHROPIC_DEFAULT_HAIKU_MODEL`.

When building the runtime catalog, BySpace asks the configured Claude Code CLI for its startup model
list without sending a prompt or persisting a session. It uses the provider profile's command and
environment, and runs with user settings, hooks disabled, and no tools or MCP servers. Verified-access
models appear only when this list reports them and the model manifest's minimum CLI version allows
them. If discovery fails or times out, the curated catalog remains available and the provider snapshot
reports the error. The initial local settings catalog uses the same verified-access gate until runtime
discovery completes.

When a custom `ANTHROPIC_BASE_URL` and a nonempty `modelPicker.options` are set, BySpace offers the
configured IDs without adding first-party models the gateway may not serve. Slashes belong to the
Claude model ID: a gateway route such as `vendor/model[1m]` reaches Claude Code unchanged. Setting `agents.providers.claude.models`
**replaces** both the first-party list and any settings-discovered entries; use `additionalModels`
to keep them and append curated entries.

## Provider override reference

Every entry under `agents.providers` accepts these fields:

| Field              | Type                      | Required     | Description                                                                                                 |
| ------------------ | ------------------------- | ------------ | ----------------------------------------------------------------------------------------------------------- |
| `extends`          | `string`                  | Yes (custom) | Built-in/opt-in native provider, configured provider ID to inherit, or `"acp"`                              |
| `label`            | `string`                  | Yes (custom) | Display name in the UI                                                                                      |
| `description`      | `string`                  | No           | Short description shown in the UI                                                                           |
| `command`          | `string[]`                | Yes (ACP)    | Launcher argv; first element is the binary, rest passed verbatim                                            |
| `env`              | `Record<string, string>`  | No           | Environment for the agent process (baseline beneath per-agent env)                                          |
| `unsetEnv`         | `string[]`                | No           | Inherited keys removed before provider and per-agent env overlays                                           |
| `options`          | `Record<string, unknown>` | No           | Native option defaults; see [provider-native session options](providers.md#provider-native-session-options) |
| `params`           | `Record<string, unknown>` | No           | Legacy native defaults; ACP host `clientCapabilities` stays here                                            |
| `models`           | `ProviderProfileModel[]`  | No           | Static model list (replaces runtime discovery)                                                              |
| `additionalModels` | `ProviderProfileModel[]`  | No           | Model additions merged with discovery or `models`                                                           |
| `disallowedTools`  | `string[]`                | No           | Tool deny rules for Claude Code (e.g. `["WebSearch"]`)                                                      |
| `enabled`          | `boolean`                 | No           | `false` hides the provider (default `true`)                                                                 |

### Model definition

Each entry in `models` / `additionalModels`:

| Field             | Type               | Required | Description                           |
| ----------------- | ------------------ | -------- | ------------------------------------- |
| `id`              | `string`           | Yes      | Model identifier sent to the provider |
| `label`           | `string`           | Yes      | Display name in the UI                |
| `description`     | `string`           | No       | Short description                     |
| `isDefault`       | `boolean`          | No       | Mark as the default model selection   |
| `thinkingOptions` | `ThinkingOption[]` | No       | Available thinking/reasoning levels   |

### Thinking option

| Field         | Type      | Required | Description                         |
| ------------- | --------- | -------- | ----------------------------------- |
| `id`          | `string`  | Yes      | Thinking option identifier          |
| `label`       | `string`  | Yes      | Display name                        |
| `description` | `string`  | No       | Short description                   |
| `isDefault`   | `boolean` | No       | Mark as the default thinking option |
