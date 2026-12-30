# Routing

The web app's routes are a React Router data router, `web/src/app/router.tsx`, with one entry per
route module in `web/src/app/`. App-wide screens live at the root; workspace and agent URLs stay
under `/h/[serverId]`. Code navigates through `web/src/platform/navigation.tsx`
(`router.push("/h/...")`, `useLocalSearchParams`, `<Redirect>`), which drives React Router: the
router is a module-level object, so plain modules navigate too.

Read this before changing routes, startup routing, remembered workspace restore, or active
workspace selection.

## The workspace layer

Settings, History, Schedules, and the other app-wide screens cover the workspace instead of
replacing it. `web/src/app/workspace-layer.tsx` keeps the workspace route mounted, hidden with
`display: none`, so a terminal keeps its emulator, a chat its scroll position and drafts, and Back
shows the same screen. `/`, `/welcome`, the legacy `/open-project` redirect, and a replacement to
`/new` replace it; a pushed New workspace composer still covers the current workspace.

A covered workspace is still running, so:

- **It is not focused.** `useIsFocused()` (`web/src/platform/route-focus.ts`) is false,
  and nothing in it may navigate: a redirect from a covered host layout would take the screen on
  top away.
- **It measures as zero.** Layout code that measures must measure again when it shows, as the tab
  row does with a `ResizeObserver` (`web/src/screens/workspace/workspace-desktop-tabs-row.tsx`).
  A tab opened from History while the workspace is covered otherwise never appears.
- **It keeps its route params.** Active-workspace observers read the current pathname, not the
  params; otherwise the covered workspace overwrites the remembered one before Settings or History
  returns.

## Startup

`/` picks a host and goes to `/h/[serverId]`; it never jumps straight into a host leaf. The host
layout (`HostLayout` in `web/src/app/routes.tsx`) redirects an unknown host and scopes a known one,
and that decision has to come before any leaf mounts.

The host index restores the last remembered workspace for that host once the remembered selection
has hydrated and the workspace is not known to be missing. With nothing to restore, enter the
canonical composer at `/new?serverId=...`, even for an empty Host or while Projects are loading.
The composer owns Host/Project selection, the No project option, Add project and Import session.
Legacy `/open-project` and `/h/[serverId]/open-project` links redirect to `/new`, preserving any
explicit Host scope. A removed Host falls back to the first saved Host; no saved Hosts means Welcome.
The old tile page's bulk recent-folder review remains in source pending a product decision, but is no
longer an entry screen in the PASEO-aligned flow. Add project's existing recommended directory
suggestions remain available.

Restore the last workspace the user visited even when its Host is connecting or offline. The workspace screen owns that offline and loading state.

## Going to a workspace

Call `navigateToWorkspace()` (`web/src/stores/navigation-active-workspace-store`) from any
route, without branching on where you are. Pass `serverId` and `workspaceId`; when the action
names a tab, pass it as `target`, and that choice wins over attention-aware tab selection.

A workspace never adds a history entry. It replaces the host-level entry, after popping the screens
pushed above it (`web/src/navigation/workspace-route-navigation.ts`), so Back from a workspace
leaves the app the way Android's back button does, instead of walking through every workspace the
user visited.

A history event can still be refused by an editor. Wait for the router to commit the host entry and React to remove the guard before replacing it. Only the final accepted workspace route can reveal a tab and change the remembered selection.

## Agent targets

Notifications and deep links resolve targets from their current host records, not a notification's
workspace hint. A session can move after an OS notification was delivered.

- Agent targets carry `serverId` and `agentId`. Warm clicks use `navigateToAgent()` without a
  workspace hint. Cold clicks use `/h/[serverId]/agent/[agentId]`, which waits for the host and
  resolves the current workspace.
- Terminal targets use `/h/[serverId]/terminal/[terminalId]`. That route waits for the host,
  looks up the terminal's current workspace, and opens its tab through `navigateToWorkspace()`.
  A removed or unowned terminal returns to the host root.

Do not add a workspace to the agent URL format or bypass these lookups with notification data.

## Params

Required dynamic params belong to the matched route. If a leaf is missing one, fix its route entry
in `router.tsx`; do not read global params or global state to recover it.

## Regression shape

The failures here are route-tree state, so pure helper tests are not enough. A regression test
seeds `byspace:last-workspace-route-selection` with a valid `{ serverId, workspaceId }`, loads the
app cold, and asserts a real screen is visible.

The policy tests keep the boundary split:

- root startup with a saved workspace returns `/h/[serverId]`;
- the host index with the same saved workspace returns `/h/[serverId]/workspace/[workspaceId]`;
- without a restore target, the composer or onboarding stays scoped to the chosen Host.

## Checklist

- [ ] Root startup still lands on `/h/[serverId]`, never a host leaf.
- [ ] Going to a workspace uses `navigateToWorkspace()`, with `target` when the action names a tab.
- [ ] A new route has an entry in `router.tsx` at the URL the rest of the app links to.
- [ ] Code in the workspace route behaves while covered: no navigation, no stale zero-size
      measurements, no writes to the remembered workspace.
