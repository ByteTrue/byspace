import type { InstalledPlugin } from "./types";

// Some shared presentation components accept contributions alongside the built-ins.
// This client has no registration or execution path, including for legacy saved views.
const empty: InstalledPlugin[] = [];
Object.freeze(empty);
export type PluginCatalogStatus = "loading" | "ready" | "error";

export const pluginRegistry = {
  getSnapshot: () => empty,
  subscribe: (_listener: () => void) => () => {},
  getCatalogStatus: (_serverId: string): PluginCatalogStatus => "ready",
};

export function useInstalledPlugins(_enabled = true): InstalledPlugin[] {
  return empty;
}

export function useInstalledPlugin(_serverId: string, _pluginId: string): InstalledPlugin | null {
  return null;
}

export function usePluginCatalogStatus(_serverId: string | null | undefined): PluginCatalogStatus {
  return "ready";
}
