# Release

Run release commands from a clean `main` checkout through `node scripts/project-npm.mjs`.
For example, `node scripts/project-npm.mjs run release:patch`. This selects the root
`packageManager` npm for the entire command tree without changing global tools. Local Node is
not pinned; use your installed Node LTS. See [project tool setup](development.md#prerequisites).
The `npm` examples below assume this launcher prefix; do not substitute a global npm for release
commands.

## Published targets

| Target   | Publication path                                                                                                                           |
| -------- | ------------------------------------------------------------------------------------------------------------------------------------------ |
| Binaries | GitHub Release assets (`byspace-darwin-arm64.{dmg,zip}`, `byspace-linux-{amd64,arm64}`, `byspace-windows-{amd64,arm64}.exe`, `SHA256SUMS`) |
| Web/PWA  | Relay Worker (`byspace-relay-go` stable, `byspace-relay-go-beta` prerelease)                                                               |
| Docker   | `ghcr.io/bytetrue/byspace:<version>`                                                                                                       |

Both channels deploy the Go Worker in `workers/relay`: stable Web releases to `app.byspace.cc.cd`, versions with a prerelease suffix to `app-beta.byspace.cc.cd`. Each hostname is a Cloudflare custom domain, and one custom domain routes to exactly one Worker, so the channels are two deployments of the same code rather than two implementations.

**Deploy App** deploys the Worker with the `CLOUDFLARE_API_TOKEN` secret. That token needs Zone → Workers Routes → Edit, with `byspace.cc.cd` in its zone resources. `wrangler deploy` uploads the Worker and its assets before it publishes the custom-domain routes from `workers/relay/wrangler.jsonc`, so a token scoped to a different zone, or missing the permission, fails the run with `No access to the specified resource` after the new build is already live.

**Releases are not published to npm.** `@bytetrue/byspace` on the registry stopped at 0.21.2; every release since ships through GitHub Releases, the web deploy and Docker only.

GitHub Release assets include one container descriptor with its `.sha256` sibling:

- `BySpace-<version>-container.txt`, `BySpace-<version>-container.txt.sha256`

## Prepare

1. Confirm the worktree is clean and on `main`.
2. Confirm `HEAD` equals `origin/main`.
3. Confirm CI passed for that exact SHA.
4. Run (there is no `build:server` script; the daemon builds through `release:check`):

   ```bash
   npm ci
   npm run lint
   npm run typecheck
   npm run format:check
   npm run release:check
   ```

## Dry-runs

Run `gh workflow run release.yml --ref <workflow-branch> -f ref=<full-source-sha> -f publish=false` to exercise the six downloads and checksum checks without changing a Release. The workflow branch selects the packaging logic; the input ref selects the code being built. Keep those two refs explicit when rehearsing a workflow change.

Native macOS CI runs on Apple Silicon (`macos-15`), including manual runs. Release Binaries still defaults to the Intel pool after earlier ARM64 capacity cancellations. Both release pools package Apple Silicon builds. The workflow verifies the architecture and version inside both the ZIP and the mounted DMG. A cross-build does not launch the app on Apple Silicon. For native ARM64 checks or an Intel queue outage, choose `macos-latest` in the manual Release Binaries runner input. For a [packaging retry](#fixing-a-failed-release-build), keep the original release tag.

Before tagging, the Docker workflow can be dry-run with `workflow_dispatch` on the current `main` SHA (`byspace_version=<version>`); it builds without publishing.

When using a commit as `ref`, supply the full 40-character SHA. Checkout fails on abbreviated SHAs.

## Tag and publish

- **Minor** — a user would experience the release as a significant upgrade. This
  includes substantial new workflows, providers, forges, platforms, integrations,
  or meaningful expansions of existing capabilities. Foundational internal work
  also qualifies when it materially changes reliability, performance,
  compatibility, deployment, or operation; diff size alone does not.
- **Patch** — fixes, polish, small enhancements, and reliability or performance
  improvements within existing capabilities. Follow-up corrections to a minor
  release are patches.

The release agent selects patch or minor during preparation and presents the
target version with the changelog for approval. Agents never select a major
version autonomously. A major release requires an explicit user instruction and
approval; BySpace remains on major version zero until that deliberate decision.

Version bumps are never used to retry a failed build. Retry the existing version
as described in **Fixing a failed release build**.

## Standard release (stable)

Before running any stable release command:

- Make sure the resolved release source passed CI, the approved release inputs are committed locally on the intended branch, and the working tree is clean.
- **Commit everything that should not ride along before starting a release command.** `version:all:*` runs `npm version`, whose `version` lifecycle script runs `release:prepare` (`npm install --workspaces --include-workspace-root`) and then `git add -A`. That `npm install` can churn `package-lock.json`, and the `git add -A` stages whatever else is dirty, so an unrelated working-tree change would land inside the release commit.
- Do not use a release command as a substitute for checking whether the current commit is actually ready.

```bash
# Run exactly one, matching the approved decision:
npm run release:patch
npm run release:minor
```

Each command runs `release:check`, bumps and commits the version, then calls
`release:push`. `release:push` pushes the branch, waits for successful CI on that
exact `main` SHA, and only then creates and pushes the tag. The wait is in place,
so the version command is the whole release; `RELEASE_CI_WAIT_MS=0` restores the
old fail-fast behaviour. A run that concludes anything but success stops the
script without tagging — fix `main` and cut a new version rather than retrying.

**One push, one CI run.** Each release command pushes once and CI therefore runs
once on the tagged commit, provided the work going into the release is committed
locally rather than pushed ahead of it. Pushing the work first to watch CI is
fine, but it adds a second full run (about 13 minutes) because the version
commit lands on top and needs its own.

Tag pushes start **Release Binaries**, **Deploy App**, and **Release Notes Sync**.
Within **Release Binaries**, the native builds and the `docker` job run in parallel.
The `publish` job waits for all builds and the multi-platform image and smoke checks.
It stages the six downloads, `SHA256SUMS`, the container descriptor and its checksum
in one draft. It verifies the upload state, size and SHA-256 of all nine required
[assets](#published-targets), then rechecks the registry digest and tag commit
before publishing the GitHub Release once.

GHCR and GitHub Releases publish separately. The versioned image and, for stable
releases, `latest` can already be visible if a native build or upload fails.
Prereleases publish only the versioned image. Confirm the [release notes](#release-notes-on-github)
and every item in the completion checklist.

**Stable means stable.** If the user says "stable" or "ship stable", do not ask whether they want a beta first. They picked stable; treat it as a direct stable release. Only run the beta flow when the user explicitly says "beta".

## Manual step-by-step

```bash
npm run typecheck            # Verify the exact commit you intend to release
npm run release:check        # Go build/vet and daemon web UI build
# Run exactly one approved version command:
npm run version:all:patch
npm run version:all:minor
npm run release:push         # Push the branch, wait for CI, then create and push the tag
```

The tag push starts [publication in CI](#standard-release-stable).

## Beta flow

```bash
npm run release:beta:patch       # Start the next patch beta line
npm run release:beta:minor       # Start the next minor beta line
npm run release:beta:next        # Optional: cut X.Y.Z-beta.2, beta.3, ...
npm run release:promote          # Promote X.Y.Z-beta.N to stable X.Y.Z
```

- Beta tags are published GitHub prereleases like `v0.1.41-beta.1`
- `release:promote` creates a fresh stable tag like `v0.1.41`; the final release never reuses the beta tag
- **Each beta carries its own changelog entry.** Promotion collapses every beta entry for the version into one final stable entry. See the Changelog policy section.

Use the beta path when you need to:

- smoke a build yourself before promoting it to everyone
- test a build manually in a Linux or Windows VM
- send a build to a user who is hitting a specific problem
- iterate on `beta.1`, `beta.2`, `beta.3`, and so on before deciding to ship broadly

## Release branch discipline

While you finalize a release on `main`, use a temporary `next` branch for work intended for the following release. This applies to both beta and stable releases.

- Create each new `next` from freshly fetched `origin/main`. Reuse it while active.
- "This goes to next" means create the PR against `next` or retarget an existing PR, and keep that destination through delivery.
- Keep `next` current by merging `origin/main` into it as release fixes land. Avoid rebasing this shared branch because agents and open PRs depend on its history.
- After the release ships, bring `next` up to date and open a `next` → `main` PR. Pass CI and merge without squashing away the individual PR commits needed for the changelog. Retarget remaining PRs based on `next` to `main` and delete the integrated `next`. Create it fresh when needed again.

**Not yet wired:** in this repository CI and Docker only trigger for `push` and
`pull_request` on `main`, so a PR based on `next` runs no checks and no branch
protection applies to it. Treat the `next` flow as a convention for keeping
release-bound work out of the current release, not as a guarded branch.

### Hotfix from a release tag

If `main` contains changes you do not want to release, branch from the affected release tag and cherry-pick only the required fixes. Run CI on that branch, then use the normal release flow with it as the explicit source, choosing a new patch or beta version. Ensure the fixes and changelog also reach `main` and any active `next`, preserving newer development and version changes there. This is a short-lived hotfix branch, not another maintained release track.

## Release completion

A release is **in progress** after the tag push. Report it as **shipped** only
after every applicable build, publication, asset, and deployment passes the
completion checklist.

From the repo root with the local tag available, watch the release in the session that cut it:

```sh
node scripts/verify-release.mjs vX.Y.Z --watch --gh
```

The command only reads public release data. Omit `--gh` to use anonymous GitHub requests
(subject to a shared rate limit). Omit `--watch` for one check instead of waiting up to
45 minutes for Actions. Run the watch in the background when possible. Progress goes to
stderr. Save stdout as JSON for the release record; require exit zero and `verified: true`.

The verifier matches main CI and tag-push runs to the exact tag commit. It reads the
tagged `release.yml` to determine which runs to require. Coordinated releases need
successful `docker` and `publish` jobs in **Release Binaries**. Historical tags with
a separate **Docker** workflow still require its tag-push run.

The report compares published notes with the tagged changelog, streams all six
downloads through SHA-256,
checks the container descriptor and its checksum against GHCR, and checks the channel's
web bundle version and relay health. The frame-order and pairing evidence comes from
Deploy App. A beta digest must differ from `latest`; proving that `latest` didn't move
also requires comparing its digest with the pre-release value.

For historical timing comparisons, use `--timings-only`. The live site and `latest` move
on after the next release. This mode checks Actions and skips publication checks. Workflow
spans use GitHub creation and update times, including waits and reruns. Job start offsets
include dependencies, not just runner queue time. Parallel jobs overlap; don't sum them.

If a read still fails after bounded network retries, rerun the verifier. If a push or
workflow dispatch loses its response, inspect the remote ref or Actions first. The write
may have succeeded. Never repeat a version bump to recover from a network error.

## Release notes on GitHub

**Release Binaries** initializes a new draft from `.github/release/<tag>.md` when
present, otherwise from the tagged changelog. A retry preserves existing notes.
**Release Notes Sync** waits up to ten minutes for the release on a tag push and
updates its body from `CHANGELOG.md`. If the wait expires, the workflow can finish
successfully without updating the body. Check the published notes against the tagged entry.

To re-sync a Release whose body drifted, dispatch the workflow with a tag, or run it
directly:

```bash
node scripts/sync-release-notes-from-changelog.mjs --repo ByteTrue/byspace --tag vX.Y.Z
```

## Fixing a failed release build

**NEVER bump the version to fix a build problem.** New versions are reserved for meaningful product changes (features, fixes, improvements). Build/CI failures are fixed on the current version.

`release:push` needs a successful main push and one complete full-mode run on the same SHA. A daily run cannot authorize a tag even when all jobs pass. A lockfile bump selects full CI directly. After a daily push, the command waits for an existing full dispatch or requests one. Resolve any failed matching runs before retrying.

Before publishing or deploying, run `node scripts/verify-full-ci.mjs --sha <40hex>` with GitHub CLI read access to BySpace contents and Actions. It only reads evidence and returns zero for a successful main push plus complete native Apple Silicon CI on that commit. A daily push may show one skipped row for each matrix. Those rows can account for the daily route only. They never replace executed shards.

The verifier trusts reviewed CI workflow blobs. When changing `ci.yml`, review the native commands, routing and job inventory before updating the blob pin in `scripts/release-reads.mjs`. Never refresh it automatically from the candidate under test.

For a failed job on unchanged code, investigate the failure before using `gh run rerun <run-id> --failed`. GitHub can copy earlier successes into a later attempt with new job IDs. The release checks verify the execution history of those jobs within the same run. If the history is incomplete or contradictory, inspect the run and use `gh run rerun <run-id>` for a complete rerun. The gate never requests that recovery automatically.

For historical verification only, tags at or before main commit `551984cefef005b67658face1a4f9c57ded6b9e3` use their original job inventory without the v1 execution markers introduced in #500. Use a checkout with that history available.

For a failed tag-push run, use the same command on the original run. This includes
Docker failures in **Release Binaries**.
Keep the tag on the same commit. A retry resumes a matching draft, reuses verified
files and repairs missing or mismatched required assets. It preserves unrelated assets.
If the release is already public, the workflow skips the image push and checks the
existing release. Stop and investigate missing files, changed bytes or registry drift.

For a packaging-only retry, dispatch **Release Binaries** with the original
`ref=vX.Y.Z` (or the exact beta tag) and `publish=true`. The workflow branch selects
the packaging logic. The existing versioned GHCR image must carry the tagged commit
in its `org.opencontainers.image.revision` index annotation and pass platform and smoke
checks. An absent or mismatched revision blocks publication. The dispatch leaves
registry tags alone. Use [a dry run](#dry-runs) to check packaging without publishing.

A successful manual dispatch cannot satisfy a missing or failed tag-push run in
[release verification](#release-completion). A source fix must pass CI on the
corrected release commit before it can ship.

## Notes

- `version:all:*` bumps root + syncs workspace versions
- `release:prepare` refreshes workspace `node_modules` links to prevent stale types
- A stable run leaves the beta channel's deploy where it is.
- The public relay and hosted web UI are the same Cloudflare Worker, but the two channels are different deployments: stable is `byspace-relay-go` in `workers/relay`, beta is `byspace-relay-go-beta` in the same directory. Since issue 073 the Deploy App workflow deploys the channel's Worker on every web release — UI and relay go out atomically. For an emergency relay-only fix outside a release, run `npm run deploy:relay-go` (stable) or `npm run deploy:relay-go:beta` (beta) from the repo root, then run the same two checks the workflow runs: `go run ./workers/relay/probe -url wss://<channel host>/ws` and `DEPLOY_WEB_ORIGIN=https://<channel host> node scripts/deploy-pairing-smoke.mjs`. The probe bursts 300 frames through a fresh v2 control/data room, text and binary, and exits non-zero when any frame lands out of place — local workerd dispatches those events serially, so only the deployed Worker can show reordering. The smoke starts a throwaway daemon against the deployed relay and pairs a fresh browser through the deployed web app, which is the only check that covers the bundle, the route and the encrypted handshake together.

## Changelog format

Release notes depend on the changelog heading format. The heading **must** be strictly followed:

```
## X.Y.Z - YYYY-MM-DD
## X.Y.Z-beta.N - YYYY-MM-DD
```

No prefix (`v`), no extra text. The sync script matches the `## X.Y.Z` (or `## X.Y.Z-beta.N`) line for the tag to extract the version. A malformed heading breaks the release-notes sync for that tag.

The parser takes everything from a `##` heading to the next one, so the working-notes
comment must stay **above** the first version heading. Placing it under the newest
entry appends it to that entry's body and ships it inside the release notes.

## Changelog policy

- `CHANGELOG.md` includes stable releases and every entry in the current beta series.
- The first beta of a version inserts a top entry like `## 0.1.60-beta.1 - YYYY-MM-DD`.
- Each subsequent beta inserts a new top entry with the next beta number. Its notes cover the changes since the previous beta tag.
- Stable promotion replaces every beta entry for that version with one `## 0.1.60 - YYYY-MM-DD` entry.
- The promoted stable entry covers the full diff from the previous stable tag and collapses internal iterations across the beta series.

## Changelog ownership

- **The agent running the release writes the changelog entry — beta or stable.** The release context and final wording stay with that agent.
- **Commit history is only an index of the changes. Never draft the changelog from commit subjects or diffs alone.** For every PR in the release range, read the full PR description and every issue it links to before deciding what changed, why users care, or how changes should be grouped. Use the implementation only to verify the resulting understanding.
- For the first beta or a direct stable release, draft from the previous stable tag to the release source. For later betas, draft from the previous beta tag to the release source. Promotion replaces the beta series with one entry drafted from the previous stable tag to the release source. Review the result against the changelog policy below, show it to the user, and wait for approval before committing it.

## Changelog wording

The changelog is shown on the BySpace homepage. Each bullet is a compact factual record of
product behavior that changed.

- **Name the exact change.** Prefer `Added <capability>`, `Removed <behavior>`,
  `Changed <behavior>`, or `Fixed <failure> when <condition>`.
- **Keep the scope exact.** A conditional bug is not a general reliability problem. Do not
  broaden one failure into claims that BySpace is now faster, smoother, responsive, or reliable.
- **Use concrete product and runtime terms.** Git polling, persisted cache, provider catalog,
  and WebSocket reconnects can identify the affected behavior. Component names, internal
  modules, code symbols, and implementation techniques cannot: omit `WorkingIndicator`,
  `reconcileAndEmitWorkspaceUpdates`, remounts, memoization, and controlled inputs.
- **State the consequence only when the change itself is unclear.** Keep the condition that
  makes the consequence true. Do not replace a precise change with a broad benefit claim.
- **Do not invent context.** Mention an upgrade, platform, workload, or user action only when
  the PR or linked issue establishes that scope.

| Avoid                                                        | Write                                                 |
| ------------------------------------------------------------ | ----------------------------------------------------- |
| BySpace stays responsive with many idle Git workspaces       | Removed periodic Git polling for idle workspaces      |
| Incompatible saved app data no longer crashes after upgrades | Fixed crash when persisted cache was incompatible     |
| Splitting layouts no longer remounts the active agent        | Fixed scroll position resetting when splitting a pane |
| Mobile model selector is faster and more straightforward     | Added search to the mobile model selector             |

Test each bullet against the source PR and issue: can a reviewer point to the exact behavior
that changed, the failure that was fixed, or the capability that was added? If the bullet only
claims a general improvement, rewrite it with the concrete change.

- **Use the entry's release scope.** Include changes within the matching range in **Changelog scope**.
- **Collapse internal iterations within that scope.** Present a feature added and fixed in one range as working. A later beta can describe a fix to behavior delivered in an earlier beta; promotion folds the complete beta series into the final stable behavior.
- **Cut low-signal entries.** "Toolbar buttons have consistent sizing" is too granular. Combine small polish items or drop them.

## Changelog conciseness

Every bullet must be scannable at a glance. The changelog is not release documentation — it's a list.

- **One sentence per bullet, max.** If a bullet contains two sentences, the second one is doing work that belongs in product docs, not the changelog. Cut it.
- **No trailing periods.** Bullets are list items, not prose. Drop the period at the end of every bullet, including the period inside any bolded lead-in. `**Configurable terminal scrollback**` not `**Configurable terminal scrollback.**`.
- **One line per bullet.** If a bullet wraps to three lines in a narrow column, it's too long.
- **Split bullets that pack multiple distinct changes.** If a bullet uses "and", "plus", a comma list, or an em-dash to chain several independent improvements, break them into separate bullets — even when they share a theme or author. One bullet = one user-facing change.
- **Trim qualifying clauses.** Drop "with a hint shown when…", "matching the CLI's behaviour", "across common install shapes". If the detail doesn't change whether a user cares, cut it.
- **Stop after identifying the change.** Do not explain LAN/WAN topology, TLS handshakes, IPC, or other architecture in a changelog bullet. Put necessary background in product docs.
- **Attribution follows the split.** When you split a dense bullet, move each PR/author to the bullet it belongs to. Never duplicate the same PR across multiple bullets.

## Changelog attribution

Every changelog bullet must credit contributors and link to the PR(s) that delivered the change. This is not one-PR-per-line — a single bullet describes a user-facing change and may reference multiple PRs.

Format: append `([#123](https://github.com/ByteTrue/byspace/pull/123) by [@user](https://github.com/user))` at the end of each bullet. For changes spanning multiple PRs or contributors:

```markdown
- Voice mode now works on tablets with proper microphone permissions. ([#210](https://github.com/ByteTrue/byspace/pull/210), [#215](https://github.com/ByteTrue/byspace/pull/215) by [@alice](https://github.com/alice), [@bob](https://github.com/bob))
```

Rules:

- **Always link the PR number** as `[#N](https://github.com/ByteTrue/byspace/pull/N)`.
- **Always link the contributor's GitHub profile** as `[@user](https://github.com/user)`.
- **One bullet = one user-facing change**, regardless of how many PRs went into it. Group related PRs on the same bullet.
- **De-duplicate contributors.** If the same person authored multiple PRs in one bullet, list them once.
- **Only credit external contributors.** Core-team work is the default and carries no attribution; the changelog credits community contributions.
- **Credit the commit author, not the PR opener.** A maintainer often opens a PR that lands work authored by someone else (cherry-pick, rebase of a contributor's branch, manual extraction from a stacked PR). The squash commit preserves the original commit's author, but `gh pr view N --json author` returns the PR opener — using that field will silently mis-credit the work to the maintainer and then the "external contributors only" rule drops the attribution entirely. Always resolve attribution from commit authors.

  Use this command to get the GitHub logins for each PR:

  ```bash
  gh pr view N --json commits --jq '[.commits[].authors[].login] | unique | .[]'
  ```

  This returns every distinct GitHub login that authored or co-authored a commit in the PR. Use those logins for attribution. Fall back to `gh pr view N --json author` only if the commits command returns nothing (which should not happen for merged PRs).

  When listing PR numbers, `git log --format='%H %s' v<previous>..<release-source-sha> | grep -E '\(#[0-9]+\)$'` pulls the PR number out of squash commit subjects.

## Changelog ordering

Entries within each section (Added, Improved, Fixed) are ordered by user impact:

1. **User-facing features and changes first** — things users will notice, want to try, or that change their workflow.
2. **Quality-of-life improvements** — polish, performance, smoother interactions.
3. **Internal/infra changes last** — only include if they have a tangible user benefit (e.g. "faster startup" is user-facing even if the fix was internal).

## Pre-release sanity check

Before cutting a **stable** release, the release agent reviews the diff as a last line of defence against shipping bugs. Skip this for betas — the beta itself is the smoke test, and gating each beta on a code review defeats the point of using betas as fast release candidates.

Review the diff between the latest release tag and the resolved release source. Focus on:

1. **Breaking changes** — especially in the WebSocket protocol, agent lifecycle, and any server↔client contract.
2. **Regressions** — anything that looks like it could break existing functionality.

Use `git diff <latest-release-tag>..<release-source-sha>` as the review input. This is a deep sanity check, not a full code review. If anything looks risky, investigate before proceeding and surface the finding to the user.

## Changelog scope

Changelog scope follows the release being described:

- **First beta**: `previous stable tag → release source`
- **Later beta**: `previous beta tag → release source`
- **Direct stable release**: `previous stable tag → release source`
- **Stable promotion**: replace the full beta series with one entry covering `previous stable tag → release source`

Each beta entry records what its testers receive. Promotion produces the single stable record for the full jump from one stable version to the next.

## Completion checklist

### Beta release

- [ ] The resolved release source is the intended commit (default `origin/main`) and its existing CI is green
- [ ] Every PR in the release range has been opened, and its full description and every linked issue have been read before drafting the changelog
- [ ] Add a new `CHANGELOG.md` entry for this beta (heading `## X.Y.Z-beta.N - YYYY-MM-DD`), with the working-notes comment still above the first heading, reviewed against the changelog policy, approved, and committed before cutting the release
- [ ] The diff from the previous stable to the resolved release source is classified as patch or minor, with the target version and rationale approved
- [ ] Release preparation stayed local until the approved release command pushed the complete branch and tag
- [ ] `release:beta:patch`, `release:beta:minor`, or `release:beta:next` completes successfully
- [ ] Every GitHub Actions run for the complete release commit and tag is green
- [ ] The GitHub prerelease has the changelog body and all [published assets](#published-targets)
- [ ] The GitHub prerelease is marked as a prerelease
- [ ] The `docker` job published the versioned beta image without moving `latest`
- [ ] **Release Notes Sync** completed and the published notes match the tagged changelog
- [ ] The tag's runs were watched to completion in the release session

### Stable release

- [ ] Run the pre-release sanity check and address any findings
- [ ] The diff from the previous stable to the resolved release source is classified as patch or minor, with the target version and rationale approved
- [ ] The resolved release source is the intended commit (default `origin/main`) and its existing CI is green
- [ ] Every PR in the release range has been opened, and its full description and every linked issue have been read before drafting the changelog
- [ ] The approved release inputs are committed locally and the git worktree is clean before running any release command
- [ ] `npm run typecheck` passes on that exact commit before running any release command
- [ ] `CHANGELOG.md` carries the user-facing release notes (features, fixes — not refactors) under `## X.Y.Z - YYYY-MM-DD`, with the working-notes comment above the first heading
- [ ] The changelog heading is exactly `## X.Y.Z - YYYY-MM-DD`
- [ ] Release preparation stayed local until the approved release command pushed the complete branch and tag
- [ ] `release:patch`, `release:minor`, or `release:promote` completes successfully
- [ ] Every GitHub Actions run for the complete release commit and tag is green
- [ ] The GitHub Release is published with the changelog body and all [published assets](#published-targets)
- [ ] The `docker` job published both the versioned and `latest` images
- [ ] **Deploy App** deployed the stable web build to `app.byspace.cc.cd`
- [ ] **Release Notes Sync** completed and the published notes match the tagged changelog
- [ ] The tag's **Release Binaries**, **Deploy App**, and **Release Notes Sync** runs were watched to completion in the release session
