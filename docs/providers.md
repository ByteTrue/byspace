# Providers

BySpace launches coding agents through a small set of built-in providers and a generic ACP host for
everything else. This doc covers how providers are wired, what the daemon can send each one, and the
contracts an adapter must keep. To configure your own provider, see [custom-providers.md](custom-providers.md).

## Built-in providers and the ACP host

Four providers are built in, each with a native adapter under `internal/agent/providers/`:

| Provider   | Protocol        | Adapter              | Launch                                    |
| ---------- | --------------- | -------------------- | ----------------------------------------- |
| `claude`   | `claude-stream` | `claude.go`          | `claude -p --output-format stream-json …` |
| `codex`    | `codex-rpc`     | `codex.go`           | `codex app-server`                        |
| `opencode` | `opencode-http` | `opencode.go`        | `opencode serve`                          |
| `pi`       | `pi-rpc`        | `internal/agent/pi/` | `pi --mode rpc --approve`                 |

Oh My Pi (`omp`) and Muse Code (`muse`) are opt-in native provider choices, not defaults. OMP uses
native JSONL RPC; Muse uses native MSP.

Every other agent — GitHub Copilot, Cursor, Kimi, Kiro, Trae, and any ACP-compatible binary — connects
through the generic ACP host (`acp.go`), not a built-in adapter. Optional local presets can still have
provider-specific presentation and controls; FX, Hermes, Hoplite and Mistral Vibe remain opt-in and do
not change the four defaults. There are two ways in:

- **Copy setup prompt** (Settings → Agents → Add provider): copies a prompt whose absolute guide
  path points into `$BYSPACE_HOME/resources/byspace-provider-adapter`. An agent reads that guide
  on demand and uses the canonical CLI writer; BySpace does not install it as a skill.
- **Canonical CLI**: `byspace provider add acp --id <id> --label <label> -- <argv...>` writes the
  minimal entry, and `byspace provider check <id>` verifies the negotiated protocol. Advanced manual
  fields remain available. See [custom-providers.md](custom-providers.md#adding-a-generic-acp-provider).

`GetProviderSpec` (`internal/agent/providers/driver.go`) resolves a provider id: a built-in returns its
`ProviderSpec`; anything else falls through to a generic ACP spec (`Protocol: "acp"`,
`DefaultArgs: ["--acp"]`). A custom provider's `command` overrides the binary and args. The dev-only
`mock` provider registers only when `BYSPACE_NODE_ENV=development`, so the end-to-end specs have
something that streams deterministically without a model; a packaged install never lists it.

The built-in list is mirrored in `web/src/protocol/provider-manifest.ts`
(`AGENT_PROVIDER_DEFINITIONS`) for UI scaffolding (labels, mode icons, color tiers). The runtime values
the agent process reports are the source of truth; the manifest is not a capability gate.

Agent reads never launch a provider to fill missing capabilities. Native aliases use their configured
adapter; an explicit `extends: "acp"` replaces native support even when the ID is `claude` or `opencode`.
Negotiated features stay unavailable until observed. A saved session observation preserves explicit
negative flags and its mode inventory through unload, archive and browser-cache restore. It belongs
to that provider configuration, effective launch environment, launcher metadata and daemon version,
not to every session of the same provider. Changing them invalidates it; a resumed session replaces
it with its newly negotiated contract after its native persistence identity has been verified.

## What the daemon can send each provider

Each provider has its own channel for the settings the app exposes, and a channel that does not exist
fails silently: the record changes, the UI shows the new value, and the provider keeps its default.
This table is the inventory. When adding a provider, fill a row; when adding a setting, fill a column.

|          | Model                             | Mode                                          | Thinking                    | System prompt                                                                                | Output schema               | Fast                       |
| -------- | --------------------------------- | --------------------------------------------- | --------------------------- | -------------------------------------------------------------------------------------------- | --------------------------- | -------------------------- |
| Claude   | `--model`                         | `--permission-mode`                           | `--effort` (low..max only)  | `--append-system-prompt`                                                                     | refused                     | `--settings` fastMode      |
| Codex    | `thread/start` + `turn/start`     | `turn/start` `approvalPolicy`/`sandboxPolicy` | `turn/start` `effort`       | `collaborationMode` settings; `turn/start` `developerInstructions` when no mode is available | `turn/start` `outputSchema` | `turn/start` `serviceTier` |
| Pi       | `--model`                         | — (no mode list)                              | `--thinking`                | generated extension                                                                          | refused                     | —                          |
| OMP      | native `set_model`                | launch approval flags                         | native `set_thinking_level` | `--append-system-prompt`                                                                     | refused                     | native `set_fast_mode`     |
| Muse     | MSP `session/setModel`            | MSP approval mode                             | `reasoningEffort`           | turn input                                                                                   | refused                     | none                       |
| OpenCode | v1 message / v2 session model     | v1 message / v2 session agent                 | model-specific variant      | v2 session instruction entry (`byspace`); v1 not sent                                        | message `format`            | —                          |
| ACP      | `session/set_config_option` model | `session/set_config_option` mode              | `thought_level`             | not sent                                                                                     | refused                     | —                          |

Usage: every provider reports token accounting, which feeds the composer's context ring. Claude's
"used" is the whole prompt (fresh input plus both cache buckets), OpenCode's is the sum of every bucket
in the step, Codex reports the last request directly, and ACP returns it once per turn on the prompt
result. Account quota is separate; see [Host account usage](#host-account-usage).

Provider and per-agent environments follow the [inheritance rules](custom-providers.md#extending-a-built-in-provider).
OpenCode v2 shares a server for Agents with the same resolved process configuration. It sends a separate
non-secret shell environment through the native session API: BySpace identity and host coordinates,
plus an allowlist of shell paths, temporary directories and locale variables. Agent credentials,
report tokens and arbitrary environment values never enter native session state. Arbitrary provider
environment still configures an owned server process, not the session's shell. External servers refuse
process overrides rather than silently ignoring them.

"refused" means the daemon fails the request instead of running the turn without it: a caller that
asked for a JSON object and got prose would parse garbage.

Claude changes mode through its `set_permission_mode` control. OMP approval modes are launch-only
and are not offered as live controls. Codex and OpenCode v1 apply mode on the next turn; Codex Plan
selects a native collaboration mode whose system prompt travels in
`collaborationMode.settings.developer_instructions`. OpenCode v2 switches the native session's agent
and model before acknowledging a change, and ACP applies modes through its native config option.
Claude and Pi can switch models and supported thinking levels through their control channels. Wait
for the provider to accept the change before saving it: a Claude gateway can reject a model during
validation.

## Host account usage

Settings → Host → Providers lists quota sources separately from installed agent providers. A source
can be registered without an authorized reader. `unsupported` means no reader exists; `missing` means
a supported source has no configured launch, native observation, or enabled API integration. Neither means zero usage.

Listing and reconnecting never launch quota commands or read API key files. Refresh names one source; OMP and
Antigravity run only after that explicit request. Muse refresh reads only matching, already attached
MSP sessions; it neither launches a helper nor resumes an idle Agent. Antigravity must remain manual-only: `agy -p /usage`
refreshes quota on Google's backend, which publishes no safe polling interval. The app's visibility
switch hides an individual source/account report on this device; it does not authorize polling.
Quota reads and explicit refreshes use different [daemon permissions](permissions.md#permissions).
The Antigravity source accepts the configured `agy` or `antigravity` key. Configured aliases extending
`agy`, `antigravity`, `omp`, or `muse` retain their own source and launch scope.

Cache entries stay inside one daemon and one configured launch/environment. OMP reports with native
account metadata remain separate, including on failure. Claude and Codex observations remain scoped to their
reporting agent and native process: matching plans or quotas are not an account identity. A Codex
account-change notification and a replacement native session clear previous observations. Muse and Antigravity expose no account identity through these readers;
the UI says so. Attached Muse reports are scoped to the reporting Agent's current process; command
readers receive opaque
host-local IDs scoped to the launch, never configuration fingerprints. Muse reuse compares the captured
command, arguments, working directory and effective environment against the requested source. Per-agent
environment overrides cannot authorize a different account for a host refresh. A newer refresh or configuration invalidation discards older in-flight results. A login change inside the same native home
cannot be inferred from a plan label. Do not merge these reports with identified accounts.

The comparison target for #271 is Paseo `a657c855`: its server usage-source registry, app usage
options, and individual plugin usage readers. Native command adapters are implemented, not full reference parity:

| Source          | Current reader and reports                                                                                                                                                           | Provider-specific follow-up                                                                                                                                                 |
| --------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Claude          | **Implemented observation reader**: native `rate_limit_event` session/weekly windows; only windows actually published by the process                                                 | Authorized OAuth windows and extra-usage billing remain separate work in #294; no credential-store scanning.                                                                |
| Codex           | **Implemented observation reader**: native app-server quota windows, independently published named limits (including code review), and credit balances; one reporting Agent per card | Authorized host account discovery and stable native account identity remain #294 work. No host OAuth endpoint reader is implemented.                                        |
| Copilot         | **Unsupported in this ACP integration**; the official SDK exposes `account.getQuota`, but no SDK connection is attached                                                              | No premium-interaction percentage/count, unlimited entitlement, reset or plan card. Do not send SDK RPCs over ACP or reuse its login in a second process.                   |
| Cursor          | **Unsupported in this ACP integration**; session context/cost do not establish an account observation                                                                                | No total/Cursor/third-party plan percentages, USD used/remaining/limit balance or billing-cycle reset. No dashboard endpoint or credential-store reader is implemented.     |
| Grok            | **Unsupported**: the pinned CLI billing report has no approved documented reader in this integration                                                                                 | No CLI login/session extraction; inference keys do not establish billing authorization.                                                                                     |
| Kimi            | **Unsupported**: no approved documented regional Code usage/limits reader is integrated                                                                                              | Neither regional OAuth credential discovery nor session reuse is supported.                                                                                                 |
| MiniMax         | **Explicit API integration**: global/CN M Plan percentage windows, independent resets, and no-limit metadata                                                                         | Uses the current documented percentage endpoint, not the pinned legacy count endpoint. No per-model count, credit, subscription tier or verified identity data is inferred. |
| OMP             | **Implemented native command**: `usage --json`, reported accounts, fractional/amount/percent windows, balances, resets, plan metadata and native account-without-usage errors        | Unidentified native entries are not verified account identities. No account-store scanning.                                                                                 |
| OpenCode Go     | **Unsupported**: no approved documented public Go subscription billing reader is integrated                                                                                          | No Console session, workspace login or OpenCode credential-store reading; Go quota remains separate from Zen/inference billing.                                             |
| OpenRouter host | **Explicit API integration**: separate key-spend and account-credit meters in USD                                                                                                    | Key spend is daily/weekly/monthly UTC; credits are purchased minus used. No Agent provider, merged accounts, subscription, or quota percentage is inferred.                 |
| Z.ai            | **Unsupported**: no approved documented public subscription-list reader is integrated                                                                                                | The pinned report is product/status/purchase/validity metadata, not quota. Inference authorization does not grant private billing access.                                   |
| Antigravity     | **Implemented manual native command**: `agy -p /usage --output-format json`, grouped buckets, resets, disabled limits and no-quota/API-key result                                    | Stable native account identity and full reference label/summary formatting.                                                                                                 |
| Muse            | **Implemented attached MSP reader**: explicit `usage/read` on a matching attached session, current/weekly windows, tier and observed time                                            | MSP exposes no stable account identity. A missing/mismatched/closed session cannot be woken for quota.                                                                      |

BySpace does not scan credential stores for these sources. Test fixtures contain synthetic accounts and
reports, not real credentials. `internal/server/host_usage_test.go` checks the RPC's source inventory,
refresh isolation, account separation, persistent errors and launch/host cache boundaries.
`internal/server/host_usage_permissions_test.go` covers pre-dispatch permission denial, opaque IDs,
configured aliases and superseded refreshes at the RPC seam. Controlled native peers in
`internal/agent/providers/native_quota_test.go` and `internal/server/native_quota_test.go` cover report
variants, attached ownership, source aliases, replacement sessions and account-specific retained errors.
Isolated app refresh tests cover request
races and host cache invalidation without invoking providers.
`web/e2e/browser/provider-account-usage.spec.ts` and `web/e2e/browser/codex-account-usage.spec.ts` run
through isolated daemon workers and a browser. They cover visibility, explicit refresh, native report
rendering, exact resets, last-good failures and Codex account-change clearing. These do not verify live
vendor authentication or live account responses.

### Authorized account observation boundary

Copilot and Cursor stay `unsupported`, including when an ACP agent is attached and reporting session
usage. Installing or configuring an agent does not authorize another account integration. A missing
reader is not an exhausted account, an unlimited allowance, a zero balance, or a zero-cost session.
No account identity, plan, reset or retained account data is inferred from a session's token counts,
cost, model, launch environment, or identical reports from different agents.

[ACP `usage_update`](https://agentclientprotocol.com/protocol/prompt-turn) reports session context
and cumulative cost. [Copilot's official usage and billing guide](https://docs.github.com/en/copilot/how-tos/copilot-sdk/features/usage-and-billing)
separately documents `account.getQuota` on an SDK connection: quota-keyed entitlement, used requests,
remaining percentage and reset date, including `-1` for unlimited entitlement. BySpace's
[Copilot ACP connection](https://docs.github.com/en/copilot/reference/copilot-cli-reference/acp-server)
is not an SDK connection. Neither the SDK account method nor its experimental session-quota methods
are assumed to exist on ACP. A future reader needs an intentionally attached, account-scoped official
connection and identity-change invalidation; it must not start a second login context or pass copied
credentials. An advertised `/usage` command can be used interactively, but its human-readable output
is not a structured account snapshot for Host → Providers.

The pinned Copilot reader uses an internal user endpoint and discovers a token from environment or
GitHub CLI storage. Its report includes plan, premium-request percentage/count and reset, suppressing
the finite window for unlimited entitlement. The pinned Cursor reader discovers credentials and
calls a dashboard endpoint, then reports total/Cursor/third-party percentages or a USD balance and
billing-cycle end. These are comparison targets only, not authorized integration specifications.
No official Cursor account snapshot is attached to BySpace's ACP connection; no claim is made that
Cursor has no other public APIs. Cursor's live documentation was not verified in this work.
Claude's native rate-limit events and Codex's native extra limits, credits and code-review
observations belong to #292. The pinned Claude OAuth identity/scoped-weekly/extra-usage reader
and Codex host-account discovery are not added by #294.

`internal/server/acp_account_usage_test.go` uses the current test executable as a controlled ACP peer,
with verified absolute fixture paths and nonblank argv. It checks actual context notifications through
the attached session, the quota-list/refresh RPC, and a changed synthetic launch scope: no SDK call,
new account data, retained balance or provider request is produced. No vendor account change can be
observed on this path. `web/src/provider-settings/account-usage.test.tsx` verifies the pure report
presentation, including English and Simplified Chinese boundaries without inventing zero quota. `web/e2e/browser/account-integration-boundaries.spec.ts` prepares screenshot proof
using the isolated browser-worker harness without adding provider configuration. It has not been run;
browser execution needs separate authorization. No live accounts, provider CLI, credentials, vendor
requests, or daemon processes were used for #294 verification.

### Explicit API usage integrations

`usageIntegrations` is a host-only daemon config object, separate from `providers`. There is no
integration-setup UI. An authorized operator provisions a dedicated key file outside BySpace and
configures its absolute local path; never put the key itself in daemon config, diagnostics or logs.
The reader accepts one bare key, not JSON login/session stores. It never reads the process environment,
searches a home directory, launches a CLI, refreshes OAuth, discovers accounts or borrows Agent auth.

```json
{
  "usageIntegrations": {
    "work-key": {
      "enabled": true,
      "source": "openrouter-host",
      "meter": "key",
      "region": "global",
      "label": "Work API key spend",
      "credentialFile": "/absolute/local/dedicated-usage-key",
      "revision": "1"
    }
  }
}
```

On Windows, use a direct absolute local drive path instead. UNC/device paths, junctions,
symlinks, SUBST aliases and unrecognized native volume mappings are rejected without following them.
POSIX local symlinks are resolved before checking the regular target; the final open is nonblocking,
no-follow, and checked against the pre-open file identity. Both paths reject special files before
opening for data and verify the opened identity. Provision keys
with access limited to this integration and protect the file with the user's local filesystem
permissions. OpenRouter's `key` meter needs the key whose spend you intend to read; `credits` is a
separate integration and authorization, requiring a management/admin-authorized key for organization
accounts. MiniMax requires an M Plan subscription key, not a pay-as-you-go inference key.

Key reads and HTTP share a 15-second context budget. A canceled `Read` returns before file access;
cancellation is also checked between filesystem stages and before dispatch. Synchronous kernel
filesystem calls cannot be forcibly interrupted by Go context cancellation. A hung local driver or
a POSIX mount backed by remote storage remains an operator-controlled filesystem boundary: use a
regular key file on responsive local storage, not a network/FUSE mount. The reader stays synchronous;
it does not abandon a background key read on timeout.

| Source / meter                | Region   | Fixed GET endpoint and official documentation                                                                                                          |
| ----------------------------- | -------- | ------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `openrouter-host` / `key`     | `global` | `https://openrouter.ai/api/v1/key` — [current key](https://openrouter.ai/docs/api/api-reference/api-keys/get-current-api-key)                          |
| `openrouter-host` / `credits` | `global` | `https://openrouter.ai/api/v1/credits` — [remaining credits](https://openrouter.ai/docs/api/api-reference/credits/get-remaining-credits)               |
| `minimax` / `quota`           | `global` | `https://api.minimax.io/backend/account/token_plan/remains_percent` — [M Plan usage](https://platform.minimax.io/docs/m-plan/usage-rules#api-query)    |
| `minimax` / `quota`           | `cn`     | `https://api.minimax.cn/backend/account/token_plan/remains_percent` — [CN M Plan usage](https://platform.minimax.cn/docs/m-plan/usage-rules#api-query) |

No custom endpoints, redirects, ambient proxies, alternate-region retries or account fallbacks are
accepted. Unknown fields (including inline keys), unsupported meters and unspecified regions fail
closed. The current MiniMax public contract differs from Paseo `a657c855`: compare interval/weekly
percentages, Unix-ms resets and explicit no-limit status, not the legacy count field names. Missing
fields never become zero; an empty/no-subscription response is unavailable, while status 3 is explicit
no-limit metadata. OpenRouter money remains a balance/spend amount, not a quota window.

Each entry appears as `usage:<entry-id>` in Host usage. Refresh exactly that ID with `daemon.manage`;
`daemon.read` only reads cached reports. Source-family reads do not fan out across integrations.
A configured label identifies the operator-selected scope, not a verified vendor identity. Different
entries, meters, regions and hosts are never merged. Increment `revision` whenever rotating or
retargeting a key file, even at the same path. Config changes discard cache and in-flight results;
cached list reads intentionally perform no key-file I/O and cannot detect an out-of-band file edit.
External failures replace the report without a last-good fallback, so changing a file cannot attach
old money/quota to an authorization failure. Rejected authorization, missing files and invalid
reports use fixed messages; response bodies and transport errors never reach records or logs.

`external_usage_test.go` in the providers and server packages exercises synthetic transport,
regional routing, rejection/redirect boundaries, missing versus zero, manual permissions, account
scopes and cache invalidation. The shared `authorized-usage.json` fixture compares native RPC output
to the UI's protocol and presentation tests. `account-usage-report.browser.test.tsx` is prepared for
an authorized browser proof run; it renders the production rows without any vendor requests. Browser
execution, live API interoperability, credential provisioning and integration-setup UI are not
verified by this fixture-only work.

## Provider-native session options

`AgentSessionConfig.providerOptions` carries JSON-safe configuration for the selected provider. The
names and nesting are native to that adapter; options are not portable between providers.

For native providers, configure defaults in `agents.providers.<id>.options`. The deprecated `params`
spelling is read only when that layer has no non-null `options` object. `options` replaces `params`
within a layer, then defaults merge from the configured built-in through its derived provider to the
Agent's own `providerOptions`. Objects merge recursively; arrays and other values replace. An empty
object does not clear inherited keys. Explicit `false` and `null` replace a default rather than falling
back to it. For controls present in both Agent fields, explicit `providerOptions` wins over legacy
`featureValues`; both outrank configured defaults. A native adapter can still reject null for an
option whose native contract forbids it.

Resolution is a disposable view. Settings and Agent snapshots keep raw preferences, not the merged
result. Removing an Agent override reveals the current configured default on the next launch; changing
a configured default does not rewrite saved Agents. Launch, native resume, draft commands, model
identity and supported feature listings use the same effective options. Catalog cache identity includes
configured options. A malformed provider reports its own error without blocking other providers.

BySpace validates the types of controls it consumes and refuses host-owned launch keys, including
command, environment, cwd, prompt, session identity, hooks, MCP transport and capability grants.
Use the corresponding launch/configuration fields instead. Native permission and sandbox settings are
not new BySpace grants: they do not grant access to daemon operations or host tools. ACP is different:
`params.clientCapabilities` remains host configuration, and neither `params` nor `options` becomes
session defaults for ACP. An Agent cannot set `clientCapabilities` through `providerOptions`.

How each adapter consumes the options:

- **Codex:** native keys are passed into the `config` object of both `thread/start` and `thread/resume`.
  Unknown native config keys are preserved for Codex to accept or reject. This includes
  `approval_policy`, `sandbox_mode`,
  `sandbox_workspace_write.{writable_roots,network_access,exclude_slash_tmp,exclude_tmpdir_env_var}`,
  `web_search`, `features.multi_agent_v2`, and `features.network_proxy`. BySpace's `service_tier` and
  `plan_mode` controls are kept out of that config object and applied on turns. Model-provider
  selectors are consumed as identity, not copied into `config`; `model_providers` is reserved for
  daemon-owned endpoint integration. Legacy `fast_mode` is
  normalized per layer to `service_tier`, so an explicit false overrides an inherited Fast selection.
  Explicit Normal/null and an absent speed send `serviceTier: "default"`, preventing a paid native
  default from filling the gap. Native model/version capabilities normalize Fast to the supported tier
  ID and unavailable paid selections to Normal. Runtime acknowledgements and safety downgrades replace
  stale Agent control preferences; merely opening or restoring a session never saves inherited controls.
  Explicit
  [derived endpoint identities](custom-providers.md#codex-with-a-custom-openai-compatible-endpoint)
  take precedence as the outer selector and inner `model_provider`/`model_providers` definitions, and
  the daemon's MCP entries take precedence over configured MCP options. See the
  [Codex configuration reference](https://developers.openai.com/codex/config-reference).
- **Claude:** mapped to launch flags and a merged `--settings` JSON. `allowedTools` →
  `--allowedTools`, `additionalDirectories` → `--add-dir`, and `disallowedTools` → `--disallowedTools`
  (merged with the provider entry's `disallowedTools`, duplicates dropped). `settings` and `sandbox`
  are nested objects the Claude CLI consumes itself, so they merge into `--settings` rather than being
  mapped field by field. Explicit Agent feature values, including false, override configured
  `fast_mode` and `ultracode` defaults. Independent Ultracode is separate from the legacy thinking
  selection. `extraArgs` is a string-or-null map of native Claude CLI flags; host-owned flags
  (permission/mode, bypass, system prompt, session resume, protocol formats, tool policy, and
  MCP/hook identity) are rejected so configured flags cannot replace host authority. An
  `extraArgs.settings` file path or inline JSON object is merged into the same `--settings` JSON as
  provider settings and feature updates, with host updates taking precedence. Other unmapped
  top-level options are not forwarded. See the
  [Claude settings reference](https://code.claude.com/docs/en/settings).
- **OMP:** `fast_mode` and the existing model-role options use the effective view, including catalog
  startup. A per-Agent Fast reset wins over the configured value. `sessionDir` sets the root used
  for history listing and import (listed handles are native session file paths, and imports persist
  the header session id with that file path). `rpcTimeoutMs` overrides both the ready handshake
  timeout and every RPC deadline; when omitted or reset, OMP keeps its 20s ready and 60s RPC
  defaults. Unknown options are still rejected.
- **Muse:** the existing `sandbox` and `trustWorkspace` launch options use the effective view for
  startup, catalog and session listing; Muse still rejects unknown options.
- **Pi:** `sessionDir` sets the history listing and import root. `rpcTimeoutMs` bounds control-plane
  RPCs (60s native default) while prompt and compaction keep their long-running behavior;
  `extensionTimeoutMs` bounds extension-result waits such as rewind and notifications (30s native
  default). Omitted or reset timeout values use those defaults, and non-positive or non-integer
  values are rejected.
- **OpenCode:** only its existing `agent` selector consumes effective options. Other `providerOptions`
  are not forwarded. OpenCode permissions are application policy set in OpenCode's own config
  (`opencode.json`), not a per-session parameter the HTTP API accepts, so configure them there. The
  adapter rejects `providerOptions.permission` rather than dropping a requested restriction.
  `providerOptions.auto_accept` controls one-time replies to permission requests; it does not replace
  the server's rules. See the [OpenCode permissions reference](https://opencode.ai/docs/permissions/).

Configured options do not add a general live-options mutation API. Existing live model, thinking and
feature setters keep their adapter-specific support; launch-only native settings take effect on the
next launch/resume. Default resolution does not implement cross-provider switching or widen its
permission scope. Native history discovery and custom Codex endpoint identity must retain these same
option-resolution boundaries when adding their own transport support.

## Provider-specific notes

### Optional local ACP presets

Hoplite provisions a cloud workspace when it opens an ACP session. Its global catalog deliberately
stays empty; select a workspace to discover its models and modes. Settings links to Hoplite's install
and upgrade instructions rather than running its installer or a self-updater. Update checks read the
release metadata at `https://hoplite.sh/downloads/latest.json` unless `HOPLITE_NO_UPDATE_CHECK=1`.

Hermes **Full access** keeps the native edit policy at **ask** and approves ordinary tool requests in
BySpace. It does not auto-answer a chooser with several allowed actions. The native policy modes
remain available when you want Hermes to own approval decisions instead.

### Claude

First-party model metadata lives in `internal/agent/providers/claudemodels.go`. When adding or updating
a Claude model, update that manifest only; the model picker thinking options and Claude-specific feature
gates are derived from it. Do not add model-specific Claude capability lists in feature code.

For gateway pickers and profile-specific settings, see [Claude model discovery](custom-providers.md#claude-settingsjson-model-discovery).

Verify native resume by sending the next prompt, not just by checking that history is visible. Claude
can replay JSONL locally while the CLI starts a fresh session. It also deduplicates input UUIDs across
processes: reusing one can produce a completed command with no model request or turn result.

### Codex

Speed belongs to the selected native model. A saved Fast alias resolves to the model's advertised
Fast tier; an exact native tier ID wins over the alias. Flex also works without a catalog entry on
Codex 0.156.0 or newer. An unavailable saved speed becomes explicit Normal, so switching back to a
faster model cannot silently re-enable a paid tier. The running adapter reports the resolved value to
the daemon for persistence and the picker.

Speed, Plan, mode and supported thinking changes apply on the next turn, not the active turn.
`service_tier` and `plan_mode` in per-agent options supply initial controls but are not native config
keys. Explicit per-agent controls, including legacy Fast off, override those defaults. Live patches
cannot change approval, sandbox or other restart-only options. Native option objects remain intact;
validating and merging configured provider-wide defaults is a separate provider-boundary concern.

The adapter requires a successful native model catalog before opening a thread. It does not guess
that an unknown model supports a paid tier. Plan is offered by a running session only when its native
collaboration list includes it, and Auto-review requires Codex 0.115.0 or newer. Explicit native
approval and sandbox settings take precedence over the workflow mode.

### Pi

Pi is process-backed: BySpace requires the `pi` binary and talks to it through `pi --mode rpc`; the
daemon does not embed Pi's SDK/runtime packages.

BySpace's per-agent and daemon-wide system prompts are appended by its generated Pi integration
extension (`pi.WriteIntegrationExtension`). BySpace deliberately does not pass
`--append-system-prompt`, because that flag replaces Pi's automatic `APPEND_SYSTEM.md` discovery
instead of composing with it. The extension is also what makes rewind possible: pi exposes entry
capture and tree navigation only through extensions.

Pi model records expose input capabilities through `model.input`. Only send raw RPC `images` when the
current model explicitly includes `"image"` in that list. Text-only Pi models reject image content and
persist the rejected image in JSONL history, so image prompts for those models must be materialized to
a local file and passed as a text path hint instead.

Pi thinking options come from each RPC model's `thinkingLevelMap`, not from a provider-wide list. Match
Pi's capability rules: `off` through `high` are available unless mapped to `null`, while `xhigh` and
`max` are opt-in and appear only when explicitly mapped.

Pi's MCP support is built in, so BySpace registers the user's own servers from its generated integration
extension with `pi.registerMcpServer(name, config)` instead of writing an MCP file or passing
`--mcp-config`. BySpace no longer registers a server of its own. Each registration gets its own
`try`/`catch`: Pi throws on server names it does not allow, on names another extension already owns, and
on two names that collide in the same tool namespace (`a-b` and `a_b`), and a rejected server must not
take down the extension's entry-capture and tree bridges. Rejected registrations are reported as warning
notifications on the agent, and so is a session where nothing connected the registered servers.

Nothing forces Pi to connect them: an extension that claims the `mcp` command replaces the built-in MCP
support, and the built-in extension can be disabled in `pi config`. In either case `registerMcpServer`
still succeeds and Pi reports the registration as an extension error, so the BySpace extension also
checks `getCommands()` for a command whose `sourceInfo.path` is `builtin:mcp` on `session_start` and
warns when it is absent.

Send only `{ command, args?, env? }` or `{ url, headers? }`; Pi's validator rejects `auth` and `oauth`
unless they are objects. BySpace sets no `exposure` or `toolExposure`, so a server keeps Pi's default and
`alwaysLoad` does nothing on Pi. An `<Pi agent dir>/mcp.json` entry of the same name still takes
precedence over the registration. There is no `pi-mcp-adapter` probe: `supportsMcpServers` is a static
Pi capability.

BySpace waits up to 60 seconds for Pi to finish its startup sequence (`readyTimeout`,
`internal/agent/pi/pi.go`); a cold start with several extensions loading takes a moment. This bound
is fixed, not a per-RPC deadline, and does not govern long-running Pi compaction or extension UI
results.

Pi import discovery reads Pi's persisted JSONL session files because Pi RPC does not expose a
recent-session listing command. Resume and full history hydration still go through `pi --mode rpc` using
the session file as `nativeHandle`.

Pi subagents surface through the shared provider-subagents channel (`agent.provider_subagents.*`). The
session collects them from its own event stream: a finished tool call whose name starts with `subagent`
carries the descriptor (`ParseSubagentDetails`, `internal/agent/pi/pi.go`), and the child's read-only
timeline is a tail of the session JSONL it names. There is no side channel: nothing POSTs snapshots to the
daemon, so a subagent whose events never reached the stream is simply absent until replay rebuilds it from
the transcript.

Pi RPC extension UI dialog requests (`select`, `input`, `editor`, `confirm`) are bridged into BySpace
question permissions and answered with `extension_ui_response`. Pi extensions such as `ask_user` may chain
dialogs: a `select` can be followed by an optional-comment `input`. When an `ask_user` tool call declares
`allowComment: true`, BySpace presents the selection and optional comment as one question permission,
answers Pi's initial `select` immediately, then auto-answers the follow-up optional `input` with the
comment the user already supplied (or an empty string). Preserve placeholders and optional/skip semantics
for standalone optional inputs so the app can still distinguish "skip this optional input" from "cancel
the whole dialog." Fire-and-forget extension UI requests such as notifications become timeline
notifications; the extension's `notifyType` maps to the timeline level and an unknown value falls back to
`info`.

### Process ownership

On Windows, graceful shutdown asks `taskkill` to close the tree. Forced shutdown of an owned root does not depend on that command: BySpace checks the creation time and terminates the process through the same Windows handle. It also checks for descendants after the launcher exits.

On close, BySpace gives an owned provider time to finish writing, then signals its process tree and checks for survivors before releasing the checkout. Waiting for the launcher alone can leave children holding files open. Output drains independently of the launcher so its final frames survive exit. An OpenCode session releases its lease; it cannot stop a server used by another session or an external server.

### OpenCode

OpenCode has no reliable static catalog. Discovery uses the configured server's model and agent
catalogs for both v1 and v2; only connected providers (and configured v1 API providers) contribute
models. A managed worktree without local OpenCode configuration uses the Host catalog scope instead.
Even a model probe can attach a long-lived external OpenCode service and its MCP children to the
checkout, preventing Windows from removing it. An `opencode.json`, `opencode.jsonc` or `.opencode`
between the workspace and checkout root keeps discovery local. If a locally managed server's discovery
fails, `opencode models` is an explicitly degraded ID-only listing: it cannot supply native labels,
variants or modes. An external server selected by `OPENCODE_SERVER_URL` or a URL command never falls
back to a local CLI: its models may belong to a different installation or account. No hardcoded model
or mode fills that gap. External endpoint and authorization settings come from the resolved provider
environment, including explicit removals.

Owned v2 helpers bind only `127.0.0.1` with a kernel-selected port. Each process gets fresh private
`OPENCODE_PASSWORD` authorization, independent of configured or inherited passwords; it is not a
setting, catalog field, or diagnostic. A stdout ready signal and the authenticated native info API
must both succeed. V1 keeps its wrapper-compatible `serve --port` startup and session endpoint;
a wrapper without `--version` stays on HTTP v1. Recognized unsupported versions fail explicitly.
A failed native start never retries through ACP. Select `extends: "acp"` for that protocol; the
historical exact `binary acp` override remains supported, but a filename suffix does not select it.

Variants belong to one model. Selecting Default omits the native variant, and changing models retains
an effort only when the target advertises it. An unavailable explicit variant fails instead of being
silently replaced. V2 runtime reads reconcile with the native session, including after reconnect.

Auto-accept is separate from agent selection. The session adapter's explicit `auto_accept` option
answers pending tool permissions once; it never writes a broader permission ruleset, answers questions,
or maps legacy full-access modes to an approval policy. A failed live enable restores the previous
toggle, but approvals already accepted by OpenCode cannot be undone. The daemon needs a fallible
options path before exposing this live toggle; the fire-and-forget feature setter cannot acknowledge
native rejection.

OpenCode's native MCP configuration is directory-scoped, not session-scoped. An Agent with configured
MCP servers gets an owned, dedicated helper, retired on close or failed setup through the same process-tree
ownership as other OpenCode helpers. External services reject this configuration before creating a
session; BySpace does not install a plugin or mutate their global configuration. Identity-only Agents
still share helpers. Dedicated helpers are not automatically idle-collected: their shutdown could
stop native work outside the owning Agent's family.

Owned helpers rebind native session context on reconnect and clear identity on close. The snapshot
preserves supported login/shell directories, locale and temporary-directory variables, and explicit
SDK/toolchain roots from the resolved launch environment. Omitted keys stay omitted; empty values
stay empty. Names follow the host OS's case rules, and `PWD` (when present) and `BYSPACE_AGENT_CWD`
use the daemon-selected directory. Unlike upstream's complete environment snapshot, arbitrary
variables, proxy URLs, credentials and nested-agent/build flags are deliberately not copied into
native state. Changes another client makes to an owned session's environment are not merged back.

Recovery walks the native paginated parent inventory, including descendants created while
disconnected. It allows three bounded attempts per recovery trigger; further attempts wait for a new
event or connection. A missing or unsupported child-list endpoint is remembered for that helper
rather than retried on every stream reconnect; replacing the helper permits a new probe. An inventory
read from an old helper cannot bind children on its replacement.
This is CLI attribution, not a permission grant: no Agent credential is transferred. An event observer
still cannot guarantee context is installed before a new descendant's first tool call. External
services receive no environment writes: the native API replaces the whole shell environment and
offers no verified merge operation, so BySpace cannot preserve an external service's environment
while adding attribution. Daemon-supplied operational variables (including local `NO_PROXY` bypasses)
do not require such writes. BySpace does not install a plugin or add a local context endpoint to
bridge that gap.

OpenCode owns user message IDs. Do not pass BySpace-generated IDs to OpenCode prompt APIs; let OpenCode
create `msg*` IDs and record the user timeline item from the `message.updated` event.

OpenCode v2 uses native forms for questions. Answers are keyed by field, and the adapter
sends replies to the session that owns the request, including direct children. On reconnect,
it compares each owner's pending forms and permissions with the server's lists. A failed
lookup is not evidence of resolution.

OpenCode 2.5.1 evaluates every `when` condition against earlier active answers. Missing answers
fail both `eq` and `neq`. A multiselect tests membership. The UI follows the branch as you edit;
the adapter checks it again using native values because OpenCode rejects inactive answers.
An `external` step requires explicit confirmation (boolean `true`). Opening its link does not
confirm it. Dismiss cancels the whole form.

### ACP

ACP agents communicate over JSON-RPC 2.0 on stdio. BySpace spawns the agent process and talks to it
through stdin/stdout (`acp.go`). ACP permission options are rendered as ordered actions and BySpace
returns the selected option's exact `optionId`. Agents can therefore encode a single-choice question as
multiple options of the same allow kind. Auto-accept does not resolve those chooser requests; they always
wait for the user.

Interactive ACP sessions advertise form and URL elicitation. BySpace presents each field as a question,
uses its property key to correlate answers, and returns native booleans, numbers, strings or
lists. Submit omits unanswered optional fields. Decline returns `decline`; dismissing the form
or stopping the turn returns `cancel`. Requests outside an interactive session are canceled.
History discovery does not advertise elicitation.

In URL mode (ACP SDK 1.9.0), confirmation returns `accept` without form content. As with
OpenCode external steps, you open the link yourself. BySpace never navigates on receipt or
reconnect. Only HTTPS links and local loopback HTTP links without embedded credentials are offered.

Some ACP agents expose custom agents through session config rather than the slash-command list: a select
config option with `id: "agent"` and `category: "_agent"`. BySpace maps that to the `agent` provider
feature, using the display name as the option value; the blank value means the agent's default.

BySpace tools do not reach an ACP agent automatically. The daemon forwards configured MCP servers
but does not inject its own MCP server or install the ACP onboarding template as a skill. ACP agents
execute filesystem operations in their own environment by default while
terminal operations run through BySpace on the host; `params.clientCapabilities` tunes which operations
BySpace handles (see [custom-providers.md](custom-providers.md#acp-providers)).

## BySpace tools and the launch environment

BySpace delivers its own tools through the bundled `byspace` skill and the CLI, and injects a per-launch
`byspace` HTTP MCP entry for `/_internal/mcp/agents` (with a per-agent capability token) into providers that
accept MCP servers. A provider needs an agent process whose shell can run `byspace`; the daemon supplies that
in the launch environment (`internal/server/agentenv.go`): `BYSPACE_HOME`, `BYSPACE_HOST`,
`BYSPACE_AGENT_ID`, and the daemon's own directory prepended to `PATH`. `BYSPACE_AGENT_ID` is what makes a
created agent a subagent of its caller; the CLI sends it as `callerAgentId`.

Owned OpenCode v2 helpers carry non-secret caller identity through the native session environment even
when the process is shared; see [OpenCode](#opencode) for the scope and descendant timing limits. A provider
whose process environment is not per-agent (a shared server, for example) still gets the CLI, but the agent
id is whatever the shared process carries - it cannot name its caller. That is a placement limitation, not a
security one: an agent's CLI authority comes from its own `BYSPACE_AGENT_CREDENTIAL`, scoped to that agent
rather than promoted to the host owner.

The skill comes from `internal/server/skills/byspace/SKILL.md` and installs into `~/.agents/skills` and
`~/.claude/skills` when the user selects it; nothing is installed by default. A client that reads neither
has no BySpace tools.

Adapters do not deliver the [MCP Hub](glossary.md) either; see
[ADR-0004](adr/0004-mcp-hub-over-stdio.md).

Provider binaries are resolved from the daemon's `PATH` plus standard install locations, including Pi's
managed `~/.pi/agent/bin` and `~/.pi/agents/bin`. A desktop app does not inherit the shell `PATH`, so a
provider that works in a terminal can still be missing without the standard-location search.

## Turn contracts

The daemon owns the canonical timeline and the turn lifecycle; adapters own the provider's native events.
These contracts hold for every adapter.

The daemon owns the one canonical timeline row for a foreground prompt carrying a BySpace
`messageId` — the identity the connection gave its submission. It records that row when the turn is
accepted, with that id in both the row's `messageId` and its `optimisticMessageId`. Provider adapters
still emit their native user-message echo with the same `optimisticMessageId` when available, and with
the provider's own id in `messageId`; the daemon does not dispatch that echo as a second timeline
event, and a timeline fetch keeps the echo so the row carries the provider identity a rewind targets.
Provider adapters continue to own externally initiated user rows that have no BySpace identity. Do not
perform global transcript text dedupe. Provider history and externally initiated user rows carry no
BySpace ID.

Active-turn steering is optional. The daemon owns admission against its exact foreground turn, canonical
user-message creation, and echo reconciliation, and falls back to the normal interrupt-and-replace path
only when the adapter reports `unavailable`. An adapter error leaves the steer's fate ambiguous and must
surface without an interrupt or retry. Codex calls `turn/steer` with the native expected turn and BySpace
user-message ID. Claude pushes an admitted steer into the exact active SDK query input; isolated
control commands remain unavailable. OpenCode calls `session/prompt_async` with an OpenCode-generated
message ID; the server queues the prompt while busy and the next LLM call in the same BySpace turn includes
it. Pi sends its native `steer` RPC, which queues the message for delivery after the in-flight assistant
turn's tool calls. Slash-command inputs report `unavailable` because pi rejects extension commands on the
steer path, and echo identity is correlated by message text because pi's steer RPC takes no message ID. A
missing session reports `unavailable` and uses the normal interrupt fallback.

A steering adapter also owes its interrupt: stopping a turn must discard the steers the provider has not
read yet, or one of them resumes the turn the user just stopped. Codex clears pending input when it aborts a
turn; Claude does not, so its adapter cancels the SDK messages it queued before calling `query.interrupt()`.
Pi requires `clear_queue` before `abort`.

`clearPendingPermissions` makes permission release part of the provider contract. A provider that accepts
such a steer queues it first, denies permissions blocking its delivery, and stops once the steer is read.
Steers without the flag leave permissions open. A denied plan remains in the timeline because the pending
card was the only other copy of its text.

Rewind accepts the canonical wire `messageId` and resolves it to the provider identity before calling the
adapter. A submitted prompt cannot be rewound until its provider echo supplies that identity.
Only declared modes appear in the menu: OpenCode v1 offers combined rewind, v2 also offers conversation
rewind, and neither offers files-only rewind. An unobserved OpenCode session advertises neither mode.
Retired provider-segment IDs and unsupported mode combinations are rejected before native operations.
Rewind never substitutes a workspace-wide reset for a missing native operation.

Provider adapters must terminalize every transient timeline row before emitting the turn's terminal event.
Codex may omit the completed `contextCompaction` item when a turn ends during compaction, so its adapter
closes any pending root compaction before forwarding `turn_completed`, `turn_failed`, or `turn_canceled`. A
terminal turn must never leave the client showing an operation as still loading.

Draft metadata lookups should avoid creating provider sessions when the upstream provider has top-level
APIs for that metadata. Prefer catalog, command, and feature listing over creating a scratch session;
scratch sessions can show up as empty native sessions in provider import/history UIs. Do not resolve a
default model through catalog discovery.

Provider session import has its own contract. The picker lists importable sessions and receives rows only:
provider handle, cwd, title, prompt previews, and last activity. Import takes the selected row and must not
list again. The provider returns the resumed session, storage config, persistence handle, and hydrated
timeline for that one native session; the daemon seeds the timeline and publishes the BySpace agent only
after it is ready.

| Provider | Native history                                                                                | Native archive                          | Provider-owned child timelines |
| -------- | --------------------------------------------------------------------------------------------- | --------------------------------------- | ------------------------------ |
| Claude   | Supported                                                                                     | BySpace-owned archive                   | Native task sessions           |
| Codex    | `thread/list` plus `thread/read` or `thread/items/list`                                       | `thread/archive` and `thread/unarchive` | Collaboration sessions         |
| OpenCode | v1/v2 session history                                                                         | v1/v2 native archive                    | `/children` sessions           |
| Pi       | Session JSONL                                                                                 | BySpace-owned archive                   | Session JSONL children         |
| ACP      | `session/list` when the negotiated capability exists; otherwise an explicit unsupported error | BySpace-owned archive                   | Not exposed                    |

Native archive runs before the BySpace record changes. A native failure leaves the agent unarchived; a
provider without native archive keeps the BySpace lifecycle only. Sending a prompt to an archived native
session follows the same rule in reverse.

## Background activity

The composer's background track is a view of provider-owned work. Keep unsupported job kinds visible,
but offer Stop only when the provider supplies a structured, job-scoped control. A missing capability
is not permission to send a slash command as a new prompt. The existing `agent.pi.manage_background_terminal`
RPC name is historical; it serves every native adapter.

| Native source                    | Stop capability                                                                     |
| -------------------------------- | ----------------------------------------------------------------------------------- |
| Claude background tasks          | `stop_task` for native shell tasks; unknown kinds remain read-only                  |
| Codex thread terminals           | Per-process `thread/backgroundTerminals/terminate`, confirmed by a refreshed roster |
| OpenCode v2 shells               | Per-shell DELETE after verifying current session ownership                          |
| Pi background-terminal extension | Read-only: its slash-command prompt route is not a structured control               |
| OMP extension job snapshot       | Context `cancelAsyncJob` when detected; older contexts remain read-only             |

OpenCode v1 has no native shell inventory. OMP's display adapter must not filter or replace the full
`OMPBackgroundWorkSnapshot()` used by idle collection: unknown jobs and malformed rosters still veto
collection. OMP system instructions belong in the generated extension's `before_agent_start` hook so
native `APPEND_SYSTEM.md` discovery survives. Keep that extension file alive until process exit,
including failed startup cleanup.

### Verified OMP and Pi control contracts

OMP's command palette is not proof of an extension control API. At
[v18.8.8 (`1ca13863`), `ExtensionContext`](https://github.com/can1357/oh-my-pi/blob/1ca13863a82825bdce02908b3db9713e9b084290/packages/coding-agent/src/extensibility/extensions/types.ts#L491-L494),
the context exposes `getAsyncJobSnapshot` but no cancellation method. The pinned reference
(`a657c855`, `omp/agent.ts:1346`) uses a prompt containing `/jobs kill`; BySpace does not use that route.

The verified public
[v19.4.4 (`a9fcb2a5`) context](https://github.com/can1357/oh-my-pi/blob/a9fcb2a51bc7fc9f35796d872ade47c9298e114e/packages/coding-agent/src/extensibility/extensions/types.ts#L880-L887)
adds `cancelAsyncJob(id): boolean`. Its
[runner binding](https://github.com/can1357/oh-my-pi/blob/a9fcb2a51bc7fc9f35796d872ade47c9298e114e/packages/coding-agent/src/extensibility/extensions/runner.ts#L2166-L2167)
and [owner-scoped implementation](https://github.com/can1357/oh-my-pi/blob/a9fcb2a51bc7fc9f35796d872ade47c9298e114e/packages/coding-agent/src/session/async-job-views.ts#L157-L174)
are the contract behind the generated handler. Detect that method on the live context rather than
assuming a release number. Requests cross a private per-runtime file mailbox; no shell, model
prompt, tool invocation, or synthetic permission dialog is involved. Native acceptance alone is
not terminal confirmation. A replacement context invalidates the mailbox generation.

Pi's inspected `@earendil-works/pi-coding-agent@1.10.0` declarations (`dist/core/extensions/types.d.ts`,
`ExtensionContext` and `ExtensionAPI`) expose no native background-job cancellation method; `exec`
executes shell commands. The inspected `pi-extensions-collection` commit
[`6297b933`, background-terminal](https://github.com/ByteTrue/pi-extensions-collection/blob/6297b933e911574f62ec00ab6eb4c89ca37feb31/background-terminal/background-terminal.ts)
registers `background_kill` as a tool and `/background` as a command, not an out-of-band host
endpoint. Its exported default manager is not proof of the manager selected by a configured
runtime. Pi therefore stays read-only until a configured extension supplies a verifiable
session-scoped host contract; neither command discovery nor a guessed event-bus topic enables Stop.

## Protocol parity ledger

The reference root below is `paseo/packages/server/src/server/agent/providers` at commit
`9c4106561ad816fda917f43adce827c01faf47b1`. Keep a row and its fixture when porting or removing a
protocol behavior; a missing row is an unaudited gap. Shared server behavior uses
`paseo/packages/server/src/server` as its reference root.

| Contract                              | Reference                                                          | Go owner                                                          | Regression fixture                                         |
| ------------------------------------- | ------------------------------------------------------------------ | ----------------------------------------------------------------- | ---------------------------------------------------------- |
| Startup and control outcomes          | `session.ts`                                                       | `internal/server/server.go`, provider adapters                    | `provider_lifecycle_test.go`                               |
| Runtime capabilities                  | provider `capabilities.ts`/`agent.ts`                              | `internal/agent/providers/driver.go`, negotiated sessions         | `capabilities_test.go`                                     |
| User MCP launch input                 | `agent-manager.ts`                                                 | `internal/agent/providers/driver.go`, `internal/server/server.go` | `driver_test.go`                                           |
| Native history and archive            | provider history/session modules                                   | `internal/server/ws_workspace.go`, provider adapters              | `codex_history_test.go`, `opencode_history_test.go`        |
| Cancellation cleanup                  | provider `agent.ts`                                                | provider adapters                                                 | `provider_lifecycle_test.go`                               |
| Native scoped rewind                  | `opencode/rewind.ts`, `claude/rewind.ts`, `pi/rewind.ts`           | `internal/server/ws_git_system.go`, provider adapters             | `internal/server/rewind_safety_test.go`                    |
| Background snapshots and live updates | `claude/background-work.ts`, `opencode/v2/background-inventory.ts` | provider sessions and SDK activity                                | `claude_background_test.go`, `opencode_background_test.go` |
| Managed/native subagent targets       | `claude/subagents`, `opencode/v2/children.ts`                      | provider sessions and timeline RPCs                               | `claude_sidecars_test.go`, `opencode_events_test.go`       |

| OpenCode contract                | Reference                                                        | Go owner                         | Regression fixture                                               |
| -------------------------------- | ---------------------------------------------------------------- | -------------------------------- | ---------------------------------------------------------------- |
| v1/v2 transport and launch       | `opencode/v2/api.ts`, `service-selection.ts`, `configuration.ts` | `opencode.go`, `opencodepool.go` | `opencode_events_test.go`, `opencode_review_regressions_test.go` |
| SSE activity and native identity | `opencode/event-consumer.ts`, `opencode/v2/timeline.ts`          | `opencode.go`                    | `opencode_events_test.go`                                        |
| Reconnect and gap recovery       | `opencode/event-consumer.ts`, `opencode/v2/streaming.test.ts`    | `opencode.go`                    | `opencode_events_test.go`                                        |
| Permissions and children         | `opencode/v2/permissions.ts`, `children.ts`                      | `opencode.go`                    | `opencode_events_test.go`                                        |
| Steering and abort               | `opencode/v2/turns.ts`                                           | `opencode.go`                    | `opencode_review_regressions_test.go`                            |
| Session-scoped revert            | `opencode/rewind.ts`                                             | `opencode.go`                    | `opencode_events_test.go`                                        |

| ACP contract                    | Reference      | Go owner | Regression fixture               |
| ------------------------------- | -------------- | -------- | -------------------------------- |
| Native permission option IDs    | `acp-agent.ts` | `acp.go` | `acp_permissions_test.go`        |
| Session update families         | `acp-agent.ts` | `acp.go` | `acp_updates_test.go`            |
| Tool details and terminal state | `acp-agent.ts` | `acp.go` | `acp_updates_test.go`            |
| Dynamic catalogs and controls   | `acp-agent.ts` | `acp.go` | `acp_capabilities_test.go`       |
| Cancel, resume, and close       | `acp-agent.ts` | `acp.go` | `acp_review_regressions_test.go` |
| Opt-in host filesystem          | `acp-agent.ts` | `acp.go` | `acp_files_test.go`              |
| Native MCP configuration        | `acp-agent.ts` | `acp.go` | `acp_mcp_test.go`                |

| Codex contract                    | Reference                   | Go owner                   | Regression fixture                 |
| --------------------------------- | --------------------------- | -------------------------- | ---------------------------------- |
| Notifications and item families   | `codex-app-server-agent.ts` | `codex.go`, `codexturn.go` | `codex_parity_test.go`             |
| Approvals and MCP elicitation     | `codex-app-server-agent.ts` | `codex.go`                 | `codex_questions_test.go`          |
| Turn outcomes and steering        | `codex-app-server-agent.ts` | `codex.go`, `codexturn.go` | `codex_review_regressions_test.go` |
| Collaboration subagents           | `codex-app-server-agent.ts` | `codex.go`                 | `codex_parity_test.go`             |
| Custom prompt discovery/expansion | `codex-app-server-agent.ts` | `codex.go`                 | `codex_prompts_test.go`            |
| Native/on-disk skills             | `codex-app-server-agent.ts` | `codex.go`                 | `codex_parity_test.go`             |
| Compact, goals, and model catalog | `codex-app-server-agent.ts` | `codex.go`, `driver.go`    | `codex_parity_test.go`             |

| Claude contract                    | Reference                                        | Go owner    | Regression fixture                |
| ---------------------------------- | ------------------------------------------------ | ----------- | --------------------------------- |
| Partial text/reasoning/tool deltas | `claude/agent.ts`, `query.ts`, `partial-json.ts` | `claude.go` | `claude_stream_review_test.go`    |
| Native task lifecycle              | `claude/task-state.ts`, `subagents`              | `claude.go` | `claude_parity_test.go`           |
| Status, compaction, and recovery   | `claude/agent.ts`, `background-work.ts`          | `claude.go` | `claude_parity_test.go`           |
| Admitted steering and cancellation | `claude/query.ts`, `agent.ts`                    | `claude.go` | `claude_parity_test.go`           |
| Live model and thinking            | `claude/agent.live-settings.test.ts`             | `claude.go` | `claude_parity_test.go`           |
| Native rewind and MCP              | `claude/rewind.ts`, `options.ts`                 | `claude.go` | `claude_message_identity_test.go` |

| Pi contract                            | Reference                            | Go owner                                         | Regression fixture                             |
| -------------------------------------- | ------------------------------------ | ------------------------------------------------ | ---------------------------------------------- |
| No-turn terminal outcomes              | `pi/agent.ts`, `rpc-types.ts`        | `internal/agent/pi/pi.go`                        | `pi_test.go`                                   |
| Negotiated model input                 | `pi/agent.ts`, `rpc-types.ts`        | `internal/agent/pi/pi.go`, SDK model types       | `pi_test.go`                                   |
| Abort queue clearing                   | `pi/agent.ts`                        | `internal/agent/pi/pi.go`                        | `pi_test.go`                                   |
| Compaction and retry                   | `pi/agent.ts`                        | `internal/agent/pi/pi.go`                        | `protocol_parity_test.go`                      |
| Rich results, custom messages, and MCP | `pi/tool-call-mapper.ts`, `agent.ts` | `internal/agent/pi/pi.go`, integration extension | `protocol_parity_test.go`, `extension_test.go` |

## Provider helper processes

Provider-owned helper processes that can outlive an individual agent session must be recorded in the
daemon's managed-process registry. Store provider/kind metadata, the PID, launch command/args, and process
identity captured from the platform process table. Remove the record on normal exit or shutdown.

If a helper process has a readiness phase, the provider's lifecycle model must own the process immediately
after `spawn`, before readiness succeeds. Startup timeout, startup exit, and daemon shutdown must all clean
up through that owned generation. Do not keep a spawned helper only inside a readiness promise; that creates
a live process outside the manager/reaper contract.

Daemon bootstrap reconciles that ledger in the background, without blocking startup: dead PIDs are deleted,
PID identity mismatches are deleted without killing anything, only positively matched BySpace-owned
leftovers are terminated, and a record whose process cannot be inspected is left in place for the next
reconcile rather than deleted. Do not add broad process-name sweepers for provider cleanup; cleanup starts
from records BySpace previously wrote.

## Provider snapshot refresh

Provider snapshots are views of the catalogs needed for a target. The daemon caches them by provider key
and refreshes on demand (`internal/server/provider_catalog.go`). Each admitted provider gets its own
30-second budget for availability and the complete catalog probe. Waiting for capacity does not consume
the next provider's budget, and a stalled provider does not block discovery for others. Global catalogs
are shared only while the resolved provider, protocol, launcher and environment still match.

The wire envelope carries `snapshotHash` (a fingerprint of the entries), `compactSnapshot` (the same catalog
with thinking-option lists deduped), `fetchedAt` (per-provider discovery time), and `generatedAt`. A client
sends `ifNoneMatch` with the last hash it holds; when it matches, the daemon replies `notModified` with the
hash and freshness but no body, and the client reuses its cached catalog. The app's provider cache owns
compact expansion and stores one body per hash.

Saved provider/model choices are user intent. Catalogue failure must not erase them or substitute another
model. Creation reads the caller's host and directory directly; an earlier global snapshot must not settle a
project form's initial selection. Settings refresh invalidates requested providers across known targets and
refreshes them in their actual execution context, so every connected client receives the refreshed view.
Configuration replacement invalidates only changed providers; unchanged entries and discovery in flight
survive.

Mode inventories use the configured adapter and the exact workspace scope. Never borrow a host or
another workspace's ACP/OpenCode modes, even for the same provider ID. An undiscovered inventory is
unknown; a successful empty inventory is modeless. Mode listing and launch validation may discover
that provider, but Agent snapshots and caller classification read only existing sessions or cached
inventories. This keeps ordinary reads from starting provider processes. Agent profiles do not grant a constrained caller more
permissive or unattended modes.

## The slash-command palette

The composer's `/` list is whatever the provider answers `list_commands` with; the daemon keeps no table of
its own. A draft has no session yet, so the daemon starts the provider named by the draft's provider, model and
cwd, asks it once, and closes it (`internal/server/ws_agent.go`, `handleListCommands`). The client caches the
answer per draft key forever and per agent for a minute, so no provider process is spawned per keystroke.

Every provider publishes its inventory at a different moment, and reading too early returns a short list
rather than an error:

- Claude announces commands on its `init` message a moment after the process starts, so `GetCommands` waits
  for it (5s cap) instead of answering with the static fallback.
- ACP agents publish in batches. `settleCommands` waits for a 600ms quiet window, capped at 1.5s, and gives
  cursor, kiro and trae 10s because their inventory arrives seconds after `session/new`.
- Pi answers `get_commands` in its own shape (`source`, `input.hint`), which the adapter maps to
  `kind`/`argumentHint`; pi never lists the commands it handles itself, so those are seeded.
- OpenCode lists commands over its HTTP API. Codex merges native and on-disk skills with custom
  prompts from `~/.codex/prompts/*.md`; it executes `/compact` and version-gated `/goal` operations
  out of band instead of sending their slash text as a prompt.

The app owns `/exit`, `/quit`, `/q`, `/clear` and `/new`, and resolves them before any provider command,
so a provider command with one of those names is dropped from the palette rather than shown dead
(`web/src/app-slash-commands`). Drafts hide app commands, so a provider's own `/clear` stays visible
there.

## Adding a provider

Most agents need no Go code: add an `extends: "acp"` config and the generic ACP host
launches them. See [custom-providers.md](custom-providers.md).

A new **built-in** provider needs a native adapter:

1. Add a `ProviderSpec` to `BuiltinProviders` in `internal/agent/providers/driver.go` (id, label, binary,
   default args, protocol, modes, features, models) and mirror it in
   `web/src/protocol/provider-manifest.ts` (`AGENT_PROVIDER_DEFINITIONS`).
2. Implement the session. A session satisfies the `ManagedSession` interface
   (`internal/agent/providers/driver.go`): status, timeline, prompt/steer/abort, permissions, model and
   thinking setters, commands, subagents, and the event subscription. Wire it into the `switch spec.Protocol`
   in `StartProviderSession`, or reuse an existing protocol (`acp`, `pi-rpc`, …).
3. Add a provider icon under `web/src/components/icons/` and register it in
   `web/src/widgets/provider-icons.ts`. Without one, the UI falls back to a generic `Bot` icon.
4. Run `npm run typecheck` and `npm run audit` (the Go parity checks catch a field the daemon does not parse
   or does not send).

## Gotchas

**Mode IDs can be URIs.** ACP providers use full URIs as mode IDs (e.g.,
`"https://agentclientprotocol.com/protocol/session-modes#agent"`). Never assume mode IDs are simple strings.
The manifest `defaultModeId` must match exactly.

**Models and modes are discovered dynamically.** ACP providers report available models and modes at runtime
via the protocol. The static definitions in `provider-manifest.ts` are UI scaffolding (icons, color tiers);
the runtime values from the agent process are the source of truth.

**Provider IDs are strings.** IDs are validated against the manifest at runtime, not at the type level.

**Auth patterns vary.** Some providers need API keys in env vars (`ANTHROPIC_API_KEY`, `OPENAI_API_KEY`),
some use OAuth tokens (`CLAUDE_CODE_OAUTH_TOKEN`), some use auth files (`~/.codex/auth.json`), and some handle
auth entirely in their CLI binary (Copilot). Availability checks should test whatever is needed.

**The command is overridable.** Users can configure custom binary paths or environment variables per provider
(`command`, `env` in config). The daemon launches the configured command, not the spec default.

**Session-scoped cancellation needs a stop boundary inside the provider.** Some agents cancel the whole
session rather than one turn — OpenCode's `session.abort` is the example. A cancel that is still in flight
when the next run starts will kill that replacement run, which is what makes "stop, then immediately prompt
again" (`replaceRunning`, `notifyOnFinish` wakes, schedules) flaky. Own this in the provider session, not in
the daemon:

- Model the stop as an explicit `stopping` turn-state variant carrying the canceled run's terminal and the
  cancellation the caller is still owed. Pressing Stop again retries the stop already in progress rather than
  opening a second one; never fire a detached retry, it will outlive its boundary.
- Scope the cancel settlement the way the provider scopes the cancel. If cancellation is session-scoped, so is
  its settlement: track it on the session, accumulating every request issued, and let it outlive the stop that
  issued it. A request still in flight lands on the runner whenever the server gets to it — however many stops
  have come and gone since. Only the newest may hold the gate closed, since recovering from a failed cancel is
  what pressing Stop again is for.
- Gate the operations the daemon issues (prompt, slash command, summarize) on both the terminal and cancel
  settlement. Permission and question responses are not runner operations and must stay outside the gate, or an
  auto-approve deadlocks the stop. Runs the provider starts on its own — autonomous wakes — are observed, not
  gated: the daemon does not choose when they begin.
- Fail closed: if the cancel never succeeded you never proved the run stopped, so refuse new runs until the next
  Stop issues a fresh cancel.
- Suppress the canceled run's residue only until its authoritative terminal. Anything the provider publishes
  after that terminal is a new run by construction and must take the normal live path.
