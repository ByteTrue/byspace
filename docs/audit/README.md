# BySpace behavior audit and delivery queue

This is the implementation approval checkpoint for the [product charter](../product.md#product-parity-roadmap). No runtime changes. Reproduce each observation at the source revision, then refresh that row on the integration head. A work item below is a proposed PR or verification slice. Never start another implementation from an issue title alone.

| Source                                                                                       | Revision                                 | Use                                                 |
| -------------------------------------------------------------------------------------------- | ---------------------------------------- | --------------------------------------------------- |
| [BySpace](https://github.com/ByteTrue/byspace/tree/f5a418374cf49c620a20a3988afa554b190dccf2) | f5a418374cf49c620a20a3988afa554b190dccf2 | main through #442                                   |
| [Upstream product](../glossary.md#L7)                                                        | 254239c81e8b87e583997452e47a1aa55ae7fc7d | user experience, controls, effects and recovery     |
| [Magpie](https://github.com/yetone/magpie/tree/61a9d7bcfd009c2e111c4ff6b97793684ae801db)     | 61a9d7bcfd009c2e111c4ff6b97793684ae801db | engineering principles only                         |
| [Nanobot](https://github.com/HKUDS/nanobot/tree/92f9ab34109ca39b3db26782f8b74a0f0ec9e207)    | 92f9ab34109ca39b3db26782f8b74a0f0ec9e207 | full core behavior plus owner-directed enhancements |

## Start here

The most urgent failures can change files, authority or future execution. W74–75 show stale saves can recreate deleted files or overwrite a concurrent change. W41 requires an obstruction check before index mutation. W91 risks re-running terminal commands after daemon restart. C38–40 change calendar outcomes and C47 reuses a Workspace for a scheduled run. J02 sends scheduled work into existing Chief context. E22 can expose an incomplete release. Keep the checkout repair in #443 separate. Do not equate the number of observations with the number of fixes.

The largest shared product dependencies are durable Agent delivery (A60–65), instance secrets and switching (A11, A69), provider usage (A29–43), scoped subscriptions (A138–143, M07–10), missing external SDK consumption (K01–12) and sustained Chief goals (H05–07). The twelve SDK observations share one missing entry point. The seventeen I rows measure channel coverage individually. UI and functional rows deliberately overlap on the same task. Budget by the owner queues below.

## Read and assign

| Ledger                                           | Question it answers                                                                                   |
| ------------------------------------------------ | ----------------------------------------------------------------------------------------------------- |
| [Workspace](workspace.md)                        | Can users create, review, publish, recover and safely remove work?                                    |
| [Agents](agents.md)                              | What happens to prompts, provider choices, tools, permissions and children?                           |
| [Client](client.md)                              | Who can connect, see and act across devices, notifications and scheduled work?                        |
| [Interfaces](interfaces.md)                      | What can an operator, external client or script actually invoke?                                      |
| [Screens](surfaces.md) and [Agent UI](agents.md) | Are layout, placement, information hierarchy and interaction aligned on desktop and mobile?           |
| [Engineering](engineering.md)                    | Which Magpie practices should carry across the Go repository?                                         |
| [Chief](chief.md)                                | Can a personal agent manage sustained goals, Workers, approvals, integrations and independent review? |
| [Owners](owners.md)                              | What survives process, storage, upgrade or Chief failures?                                            |
| [Coverage](coverage.md)                          | Which RPCs, guides, routes, previous pins and release changes challenge the rows?                     |

S = strong code match for the named slice. P = partial evidence or behavior. G = confirmed conflict or missing entry at these pins. U = unresolved, execute the acceptance column as the investigation. D = deliberate choice with a decision. E = existing extension. X = excluded. V requires observed results on both products with fixture, platform, revision and failure path. No V awarded from one-sided tests. A paired mismatch remains G. P0 protects work, authority, durable state and control. P1 covers daily functionality, P2 lower urgency. No ticket or S/D/E alone means preserve and regression-test, no feature change. A P or U starts with a focused comparison. Promote to implementation only on a demonstrated mismatch, otherwise retain evidence and close. Related open issues apply through the ledger and queue. Unlinked rows have no specific open tracker item identified.

## Decisions and prior work

- Keep [#436](https://github.com/ByteTrue/byspace/pull/436) ownership, [glossary](../glossary.md), ADRs 0001–0016 and the single Go daemon with embedded React/shadcn. Use [architecture audit](../architecture-audit.md) for earlier closures. #439 defines scope. Preserve single-worktree branch ownership, the asymmetric sidebar, owner IPC, checkpoint journals, native Workers, multiple Relay, Tunnel, manual stdio MCP Hub, Web push, tray, keep-awake and self-update. No second runtime, generic migration layer or upstream wire rename.
- Reuse [#440](https://github.com/ByteTrue/byspace/pull/440) archive refusal and late-file protection, [#441](https://github.com/ByteTrue/byspace/pull/441) local merge direction and [#442](https://github.com/ByteTrue/byspace/pull/442) first publish and PR base. Repeat with the combined Git tests. W-D is reserved for the separate remote-only checkout owner, [#443](https://github.com/ByteTrue/byspace/pull/443), open at audit recheck on 1914ba7b2c53bb46dae46323cbec353f3584f726.
- [#309](https://github.com/ByteTrue/byspace/issues/309) and [#325](https://github.com/ByteTrue/byspace/issues/325) are open umbrellas. Reconcile C and M per case. Built-in providers already exist (#333/#335), and [#355](https://github.com/ByteTrue/byspace/pull/355) plus [ADR 0011](../adr/0011-multiple-relay-endpoints-and-route-priority.md) supersede fastest-wins. Keep parallel probes, first healthy saved route, strict pin and no fallback. Do not reopen those features. Test current scope filtering, stream teardown, exposure readiness and revocation separately.
- Exclude only Hub platform, Plugin platform, Voice/Dictation and built-in Browser. Retain native provider and billing outcomes, regular uploads, hosted Web/PWA, MCP and routed access. Avoid changing a deliberate difference without a demonstrated task failure.

## Parallel execution after approval

Use the predecessor columns in the ledgers as hard edges. These waves set earliest focus, never override an edge. For a split ticket merge its numbered parts in order, one behavior per branch. Each ready item gets a fresh worktree from the latest green integration SHA. Record exact files and fixtures before claiming it. Limit one batch to **three active writers** total and one independent reviewer. On this device use one heavy browser or build job at a time. Keep filling free slots from the next eligible item. Stop only the affected chain on a failed gate.

| Stage                     | Ready slices and order                                                                                                                                                                                                  | Combined checkpoint                                                                                                                                  |
| ------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------- |
| 0, baseline               | Fetch refs and open PRs, reconcile W-D. Capture O-B and one clean mixed journey. Pin disposable fixtures and failed transcripts.                                                                                        | Two Projects, distinct Worktrees, two client identities, fake providers and bare remotes, no actual user homes.                                      |
| 1, first batch            | W-W scope fixture, W-L mutation race fixture, C-R1 calendar validation. Next W-Z after W-W, F-PROXY before C-A, O-Z read-only failure fixture.                                                                          | No wrong-root writes, same-repo mutations serialize, verify existing schedule behavior before changing triggers.                                     |
| 2, work and access safety | W-M → W-AF, W-P → W-AJ after W-L. C-B after C-A, then O-Z fixes → O-R. N-D in an independent slot. C-R2 → C-I.                                                                                                          | Stale save, discard, failed checks, revocation mid-stream, damaged state, leap day and untrusted Dream. Block affected rollout on loss or fail-open. |
| 3, shared behavior        | W-B → W-C and W-E → W-G after checkout. A queue, session recovery, capability and secret contracts per agent ledger. C-F → C-G → C-H with C-B.                                                                          | Contract fixtures through WS and CLI/MCP, replay after dropped ACK, preserve sibling authority and archive ownership.                                |
| 4, consumers              | C-J after W-G/W-B2 and C-I, then C-K after A-Q and A-ASK, then C-L. A subscriptions → remote and watcher consumers. W-N/O/J/K and forge adapters after gates. N-Q/W/C and L-A/B when ready.                             | One target per scheduled run, recover missing listener, stop one child, publish and undo archive without touching peers.                             |
| 5, remaining product      | Pull all remaining eligible tickets from each ledger, including individual provider/usage adapters, SDK, CLI, MCP, compact UI, notifications, scripts, file/terminal, Chief and distribution. Attach R probes directly. | Require resolved evidence or tracked blocker for every U/P, check exclusions and intentional choices remain intact.                                  |
| 6, integration            | Rebase final consumers, rerun all touched ownership and parity checks. Repeat O-B.                                                                                                                                      | Repeat the paired journey and report surviving differences before any release decision.                                                              |

### Exclusive writers across ledgers

1. Contract integrator alone edits web/src/protocol, generated artifacts, internal/protocol, internal/server/server.go routing, runtime_services.go wiring and web/src/daemon/daemon-connection.ts. Queue access → workspace → agent → schedule → MCP → SDK wiring. Land a tested vertical slice before dependent consumers. Never hold another lane waiting for an unrelated future contract.
2. Checkout integrator serializes internal/server/ws_git_system.go, internal/workspace/git.go, web/src/git/actions-store.ts and actions-store.test.ts. All four were common to #441 and #442 by parent diffs. Wait for W-D before writes to its files. Merge W-L fixtures first, then W-M, W-AF, W-N, W-O, W-J and W-AH where shared. W-P then W-AJ owns forge.go. W-Q/R and W-S use separate adapters, one dispatch integrator. W-T precedes W-AI and W-U. W-Z precedes W-AK. W-I precedes W-AG.
3. Workspace owner alone edits workspace_ports.go and workspace_operations.go, publishes same-directory identity to C-J and L-W. One schedule_runner.go owner handles C-J then C-K. C-H owns tunnel lifecycle, W-F consumes it. C-O owns panel shell, W-AE adds its fixture afterward. W-AD depends on O-L and needs an ADR review before changing process lifetime.
4. Agent owner owns durable sends, subscription edges and PR digest, including A-Q → A-SUB, A-REMOTE after C-G and A-SUB, A-WATCH after A-BG and A-Q. M-S only exposes tools after A-Q and A-SUB, M-V consumes A-WATCH, M-H waits on C-K. N-W consumes worker identity without adopting provider children. W-U waits on the composer attachment contract. L-U and K-G consume A-UI and source readiness. Never implement billing readers twice.
5. C-B owns policy decisions, L-A/B and M-F call them. C-F owns transport queue, A owns event catch-up and K-A reuses the transport. O-L owns lifecycle. L-D covers entry tests only. Sequentialize any additional shared files discovered in review, including root exports, locales, settings navigation, manifests, CI and test support. Integration owner queues these in predecessor order and reruns earlier consumers.

### Proof to attach to each PR

Record behavior ID, SHAs, fixture and OS, pre-change failure, observed result, side effects, retry/reopen, independent review and post-merge rerun. Follow [testing](../testing.md), [QA](../qa.md) and [parity audit](../go-parity-audit.md). Use isolated Go tests, injected adapters, fixture executables, Vitest for models and Playwright for Web and compact flows. Regenerate validators when needed. Run typecheck and lint for JS/TS. Require verify:parity for relevant integration changes and CI across Windows, macOS and Linux. Use source-tracing reviewers for routine comparisons and a separate design reviewer for destructive Git, auth, storage, transport, lifecycle and Worker races. No paid or live credentials in fixtures.

Final journey follows the [charter](../product.md#delivery-order). Replay Pi/DeepSeek Flash, Codex and Claude contracts with scripted peers on desktop and compact PWA. Disconnect during a tool call, answer a question once, change route, review the correct diff, test, commit, publish, merge, archive and restore. Record terminal, sibling Agent, pending queue, labels, branch SHAs, permission ceilings and notifications before/after. Repeat with interrupted storage and restart. Keep any live-provider confirmation as a separate explicitly authorized gate.

## Integration edges found in independent review

Apply these edges over any local start suggestion. W-D consumes #443, which also touches ws_agent.go, ws_project.go and git.go. W-L starts test-only. For internal/server/ws_agent.go serialize W-D → W-M → W-T → A-BG. Earlier A-BG probes stay in separate fixture files. W-B2 follows W-B and specifies different scheduled Workspace IDs sharing a directory without extra Git checkouts or deleting shared files. C-P1 owns preference keys before W-AB. C-H precedes W-F.

- C-B → A-POL → A-TURN → A-Q. A-SUB needs A-Q and A-CHILD. A-WATCH needs W-P, A-BG and A-Q. C-K and A-BG precede A-BEAT. A-SETTLE needs A-SUB, A-BEAT and A-WATCH. Only then expose M-S local tools. A-REMOTE needs A-SETTLE and C-G before routed M-S. W-U needs W-T, A-UP and A-Q. N-W after A-SUB. Preserve Chief receipts separately from agent subscriptions.
- K-A precedes every SDK module. A-Q and A-ASK → K-B, A-SYNC → K-C, W-C and W-G → K-D, W-AA → K-E, C-I → K-F, C-G → K-H. W-C → L-W, C-I and C-K → L-J, O-L and C-B → L-D.
- E-A/B are review criteria. Run E-C and E-F before home-sensitive integration, E-D after O-U, E-E with O-B, E-G with localization, E-H independently on fake release service. Do not publish during tests. Chief H-GO and H-SCOPE precede automatic continuation. Follow the [Chief queue](chief.md#chief-work-queue) after N and A contracts. New unapproved channel or remote authority stays disabled.
- V and VU entries extend functional acceptance tests. Collect paired captures before making UI changes. Use the same fixture and state on both sides at 1440×900 and 390×844, wide touch, resized split, keyboard and screen reader. Record control order and placement, click count, focus restoration, disabled, loading, empty, error, interrupted and resumed states. Style and React/shadcn implementation remain local. Existing functionality never waives this check. Serialize VU screen slots per [screen ledger](surfaces.md), V-LAUNCH after W-B, V-TRACK after A-BG, V-PROV and V-USAGE after A-UI on shared settings files.
- Affirmative differences include ADR 0002 sidebar grouping (C74, VU08), Web camera/SSH constraints (C18, ADR 0010), chosen languages (C86), routing priority (ADR 0011), unified process (O01/O04), Chief memory ownership (N03–04) and canonical selection storage (A157). These decisions apply narrowly. Unexplained layout changes remain candidates for alignment.

## Decisions for the owner

Approve the queue before launching worktrees. Keep the following branches visible pending policy choices. Should Nanobot's non-Telegram channels be first-party Go adapters or user-connected bridges with equivalent tests? Should Chief offer audio transcription and executable extensions independently of the excluded upstream platforms? Which public bindings should ship beyond the TypeScript client and native CLI (Python, ACP server)? Recommended default is native scoped integrations first, fixture-only evaluation of externally exposed capabilities, no automatic installation or external sends. None of these questions blocks the first safety batch after approval.

## Audit counts and executed evidence

The table counts acceptance rows, including separate entry surfaces, enhancements and repeat probes. Recount each seven-column table by matching the first cell against `^[A-Z]+[0-9]+$` and grouping by its prefix and the fourth cell. The same change may close multiple rows. V in the first column here is the Agent UI ID prefix. Zero rows have state V.

| ID prefix | Rows | S   | P   | G   | U   | D   | E   | X   |
| --------- | ---- | --- | --- | --- | --- | --- | --- | --- |
| W         | 97   | 40  | 22  | 10  | 25  | 0   | 0   | 0   |
| A         | 165  | 64  | 27  | 19  | 52  | 1   | 1   | 1   |
| C         | 97   | 41  | 6   | 6   | 37  | 3   | 4   | 0   |
| V         | 38   | 0   | 12  | 5   | 21  | 0   | 0   | 0   |
| VU        | 84   | 24  | 24  | 3   | 25  | 1   | 7   | 0   |
| L         | 30   | 11  | 4   | 4   | 10  | 0   | 0   | 1   |
| M         | 20   | 9   | 1   | 4   | 2   | 0   | 3   | 1   |
| K         | 12   | 0   | 0   | 12  | 0   | 0   | 0   | 0   |
| R         | 22   | 1   | 2   | 0   | 19  | 0   | 0   | 0   |
| F         | 7    | 0   | 4   | 1   | 2   | 0   | 0   | 0   |
| O         | 19   | 3   | 2   | 0   | 8   | 2   | 4   | 0   |
| E         | 23   | 11  | 3   | 1   | 6   | 2   | 0   | 0   |
| N         | 16   | 1   | 1   | 0   | 4   | 2   | 8   | 0   |
| H         | 25   | 1   | 5   | 2   | 15  | 1   | 1   | 0   |
| T         | 22   | 0   | 3   | 0   | 19  | 0   | 0   | 0   |
| J         | 19   | 0   | 7   | 5   | 6   | 1   | 0   | 0   |
| I         | 17   | 0   | 0   | 17  | 0   | 0   | 0   | 0   |
| D         | 11   | 0   | 8   | 0   | 0   | 0   | 3   | 0   |
| ALL       | 724  | 206 | 131 | 89  | 251 | 13  | 31  | 3   |

### Paired schedule probe on Windows

At the four pins above, call Upstream packages/server/src/server/schedule/cron.ts:80,92 and BySpace internal/schedule/cron.go:155,185 with UTC after 2026-10-17T00:00:00Z. Node 26.13 loaded the pinned TypeScript source directly, resolving the package import to packages/protocol/src/schedule/cron-expression.ts. A disposable in-module Go caller used the exported functions. No schedule was saved.

| ID and input       | Upstream observed                                                                                   | BySpace observed                                |
| ------------------ | --------------------------------------------------------------------------------------------------- | ----------------------------------------------- |
| C38 `0 9 1 * 1`    | 2026-10-19 09:00 UTC                                                                                | 2027-02-01 09:00 UTC                            |
| C39 `0 9 29 2 *`   | 2028-02-29 09:00 UTC                                                                                | Unable to compute next run time                 |
| C40 `5/10 * * * *` | New write validation rejected the minute step. Computing an existing expression returned 00:05 UTC. | Validation accepted it. Next run was 00:05 UTC. |

### BySpace-only passes

All 31 named Go tests below passed in this isolated worktree with cached modules, GOPROXY=off, GOTOOLCHAIN=local, `go test -p 2 ./internal/<package> -count=1 -v -run '^(TestName|TestOther)$'`. Names below omit Test. Tunnel checks used fake CLIs. These checks prove the listed assertions, including current behavior that conflicts with the reference.

- cli (2) — AgentReloadWaitsForRefreshed, AgentImportWaitsForResumed.
- schedule (2) — DayOfMonthAndWeekdayBothMatch, CronWithoutAnOccurrenceFails.
- chief (3) — ArchiverDoesNotDuplicateCheckpointWhenPositionWriteFails, CheckpointDeliveryAdvancesOnlyAcknowledgedSessionCursor, DreamRollbackKeepsConcurrentArchive.
- store (7) — ChiefInboxDeliveryReservationSurvivesReopen, StoreReadsUTF8BOMPrefixedRecords, SaveDaemonConfigPropagatesStorageErrors, SaveDaemonConfigCheckedRefusesMalformedConfig, LabelCommitRecoveryRefusesInterveningWorkspaceEdit, AgentCorruptAndMismatchedRecordsAreIsolated, ArchiveCannotInterpretAnUnreadableChildAsMissing.
- server (17) — MCPAllToolsPreciseSchemasAndPermissionFiltering, MCPHubConfigRefusesToOverwriteAMalformedFile, MCPOAuthSigningKeyPersistsAndRefusesDamage, DreamRunOnAnotherProtocolCarriesNoPolicy, DreamRunIsNarrowedToTheMemoryItMayWrite, ChiefInboxLateAnswerSuppressesStaleDelivery, ChiefInboxRestartAfterUnconfirmedDelivery, DaemonUpdateInstallRejectsATamperedDownload, BuiltinCloudflaredProviderLifecycle, BuiltinTailscaleFunnelProviderLifecycle, AccessRPCsPolicyEvictionAndSessionScope, AccessDisableProtectedHostRequiresCurrentPasswordAndKeepsRelayLatch, MCPServerPublicURLNormalization, MCPApprovalExpiryPushesAccessChange, ChiefExplicitAdoption, ChiefAdoptedQuestion, ChiefReviewKeepsDelegationTopicAcrossRestart.

After generating validators, four selected Vitest cases in web/src/runtime/host-runtime.test.ts:891,1082,1255,1318 passed, covering saved order, pin preference, retry after drop and unpin. The other 110 in that file were filtered out. No paired screenshots, real phone, full suite, live providers, remote channels, release or Nanobot runtime were exercised. All other test citations denote inspection unless explicitly stated. Coverage review sampled W74, A60, C63, L24/28, M07, K01, O15, N08 and R04. Additional review sampled H06/12, T17, J02/05 and checked channel coverage. Resulting corrections include F01–07, pairing direction, promotion and busy command timing. Independent dependency review added W-B2 and the serialization edges above.
