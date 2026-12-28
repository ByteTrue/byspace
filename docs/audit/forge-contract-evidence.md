# W-P forge contract evidence

The workspace audit pins Paseo at `254239c81e8b87e583997452e47a1aa55ae7fc7d`. The matrix compares that pin with BySpace main `3c3184a38cd1ad1985b0220fbc6e6963a0cf7efd`. Forge responses come from inert fixtures. The tests reach server dispatch with fake CLIs. All repositories are disposable.

| Behavior | Entry point | Verified behavior and remaining gaps |
| --- | --- | --- |
| W48 | `forge.search.request` | GitHub preserves the issue and change-request kinds when they have the same number. GitLab and Gitea return both rows but lose their repository-local number. Gitea also drops the pinned CLI response’s `url` because the decoder expects `html_url`. The pinned GitLab adapter reads `iid`, and the pinned Gitea adapter reads `index`. BySpace reads `number` for both. Composer keys and reference matching use kind and number. The enterprise fixture checks URL normalization and authenticated versus signed-out results. Browser selection remains unverified. |
| W49 | Checkout PR status and workspace descriptors | GitHub fixtures exercise fork redirection, host grouping, and rejecting an old closed or merged PR after HEAD changes. Source inspection shows no base-branch constraint in candidate ranking. Failed polls retain the last successful value without a stale marker. A successful empty result and first-read forge failures take different paths. GitLab and Gitea PR status shell fixtures skip on Windows. |
| W50 | `checkout.pr.create.request` | The #442 WebSocket fixture still passes recorded-base publication, stale-base and wrong-forge rejection, and a diverged remote branch. GitHub create is implemented. GitLab and Gitea create remain separate adapter owners. Draft and missing-URL outcomes were not exercised in this pass. |
| W56 | `checkout.forge.get_check_details.request` | GitHub, GitLab and Gitea check fixtures pass identity resolution and rejection of conflicting references. A Gitea stale-head run is rejected, and the handler accepts the correct run after a conflicting request. GitHub caps failed jobs and log tails. The same PR-head validation is not established for all three adapters, and canceled runs, missing logs and browser panel retry remain open. |
| W57 | `checkout.pr.timeline.get.request` | GitLab and Gitea fixtures cover discussion ordering, authors, inline locations, truncation and failure. GitHub's GraphQL timeline tests skip on Windows. Browser display and all three provider endpoints remain unverified against live accounts. |

Run the opt-in W48 contract probe with `go test -p 1 -tags audit_forge ./internal/server -run '^TestForgeSearch(NativeNumber|EnterpriseHost)Contract$'`. GitLab and Gitea report number 0 for item 7 on the baseline. Keep the opt-in probe red until the search adapters read the native fields. Ordinary CI does not select this probe.

## Contract for W-AJ

The existing W40 fixture in `checkout_mutation_escape_test.go` demonstrates that immediate merge, scheduling and cancellation currently reach the fake CLI while a linked checkout holds the mutation gate. The W-AJ change should exercise those same request paths with a gate held, as well as with changed target information after resolution. These are separate operations with separate readiness requirements.

| Operation | Required facts and dispatch |
| --- | --- |
| Create | Preserve #442. Resolve the selected repository and base with the recorded publication target, validate the current local branch and expected HEAD, and supply explicit repository, head, base and draft state. Treat missing URL or failed publication as failure. Fetch metadata from committed changes only. |
| Immediate merge | Resolve a fresh open PR by forge host, base repository, PR number, base and head identity under the common-directory gate. Require the selected explicit method to be allowed and the PR ready, with no draft, conflict, active auto-merge or merge queue. The pin allows `CLEAN` and `HAS_HOOKS` for direct merge. Dispatch only the explicit method to the resolved PR. |
| Schedule | Require an open non-conflicting PR in the pinned `BLOCKED` state, viewer permission, repository auto-merge support, an allowed explicit method, no existing auto-merge request and no merge queue. Dispatch only enable-auto for the resolved PR. |
| Cancel | Resolve the same current PR identity, require existing auto-merge, viewer permission to disable it and no queue. Dispatch only disable-auto. Cancel never falls back to immediate merge. |

Distinguish unavailable facts, unsupported capabilities, invalid methods, busy repositories and changed PR identity in the server response. Unknown or stale status is insufficient authorization for a write. The current direct readiness helper returns ready on a failed, blank or malformed read. Schedule currently falls back to merge for an unknown method, and cancel has no readiness read. The pin's GitLab scheduling uses its pipeline endpoint. Gitea scheduling has no equivalent in the pin. The W-AJ owner should recheck GitHub JSON field availability and head validation with inert fixtures before choosing the mutation command or changing any shared contract.
