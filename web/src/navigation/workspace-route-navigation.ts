// Port of archive/expo-app:packages/app/src/navigation/workspace-route-navigation.ts. The Expo app pops its stack
// back to the host screen and hands it the new workspace (POP_TO), or replaces the current screen when
// nothing sits above the host (dismissTo). In browser history that means a workspace never adds an
// entry: it replaces the host entry (a workspace, the home composer or /), after popping the screens pushed
// above it (Settings, History, Schedules...). So Back from a workspace leaves the app, as Android's
// back button does in the Expo app, instead of walking through every workspace visited.
import type { RouterState } from "react-router";
import { router } from "@/platform/navigation";
import {
  parseHostWorkspaceRouteFromPathname,
  stripHostWorkspaceRouteEchoSearch,
} from "@/utils/host-routes";

// React Router keeps its history index in history.state; this records, per index, whether the entry is
// host-level, as the router reports each location.
const hostLevelByIndex = new Map<number, boolean>();

function historyIndex(): number | null {
  const state: unknown = window.history.state;
  const index = typeof state === "object" && state !== null ? Reflect.get(state, "idx") : null;
  return typeof index === "number" ? index : null;
}

function isHostLevel(pathname: string): boolean {
  return (
    pathname === "/" ||
    pathname === "/open-project" ||
    parseHostWorkspaceRouteFromPathname(pathname) !== null
  );
}

interface WorkspaceIntent {
  route: string;
  accept: () => void;
  popTo: number | null;
}

let pending: WorkspaceIntent | null = null;
let committedKey: string | undefined;
let blocked = false;

// A blocked POP first moves the browser address and then rolls it back. Only
// the data router knows whether the user actually accepted that traversal.
export function noteHistoryEntry({ location, blockers, historyAction }: RouterState): void {
  if (location.key === committedKey) {
    const paused = Array.from(blockers.values()).some((b) => b.state !== "unblocked");
    if (blocked && !paused) pending = null;
    blocked = paused;
    return;
  }
  committedKey = location.key;
  blocked = false;
  const index = historyIndex();
  if (index !== null) {
    // Cold/replaced home is a host entry, while a composer pushed over a workspace
    // remains above that workspace. Back to an existing composer restores its role.
    const hostLevel =
      location.pathname === "/new"
        ? historyAction === "REPLACE" ||
          (historyAction === "POP" ? (hostLevelByIndex.get(index) ?? true) : false)
        : isHostLevel(location.pathname);
    hostLevelByIndex.set(index, hostLevel);
  }
  const intent = pending;
  if (!intent) return;
  pending = null;
  if (intent.popTo !== null) {
    if (historyAction !== "POP" || index !== intent.popTo) return;
    pending = intent;
  } else if (historyAction === "REPLACE" && location.pathname + location.search === intent.route) {
    intent.accept();
  }
}

// Run after React has removed the departing editor's leave guard.
export function finishWorkspaceTraversal(key: string): void {
  if (
    !pending ||
    pending.popTo === null ||
    key !== committedKey ||
    historyIndex() !== pending.popTo
  )
    return;
  pending.popTo = null;
  router.replace(pending.route);
}

/** How many entries sit above the nearest host entry; 0 when it is unknown (a reload in between). */
function entriesAboveHost(): number {
  const index = historyIndex();
  if (index === null) return 0;
  for (let at = index; at >= 0; at -= 1) {
    const hostLevel = hostLevelByIndex.get(at);
    if (hostLevel === undefined) return 0;
    if (hostLevel) return index - at;
  }
  return 0;
}

export function navigateToHostWorkspaceRoute(route: string, accept: () => void): void {
  // Consecutive selections above the same host need only one history traversal.
  if (pending && pending.popTo !== null) {
    pending.route = route;
    pending.accept = accept;
    return;
  }
  const depth = entriesAboveHost();
  const index = historyIndex();
  if (depth && index !== null) {
    pending = { route, accept, popTo: index - depth };
    window.history.go(-depth);
    return;
  }
  pending = { route, accept, popTo: null };
  router.replace(route);
}

function getCurrentBrowserRoute(): string | null {
  if (typeof window === "undefined") {
    return null;
  }
  return `${window.location.pathname}${window.location.search}${window.location.hash}`;
}

export function stripHostWorkspaceRouteEchoSearchFromBrowserUrl(): void {
  const currentRoute = getCurrentBrowserRoute();
  if (!currentRoute) {
    return;
  }
  const canonicalRoute = stripHostWorkspaceRouteEchoSearch(currentRoute);
  if (canonicalRoute === currentRoute) {
    return;
  }
  window.history.replaceState(window.history.state, "", canonicalRoute);
}

export function stripHostWorkspaceRouteEchoSearchFromBrowserUrlAfterCommit(): void {
  if (typeof window === "undefined") {
    return;
  }
  window.setTimeout(stripHostWorkspaceRouteEchoSearchFromBrowserUrl, 0);
}
