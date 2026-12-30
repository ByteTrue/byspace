import type { PluginClientStateSource } from "@getpaseo/plugin/client/host";
import { createContext, useCallback, useContext, type ReactNode } from "react";
import type { InstalledPlugin } from "./types";

const PluginInstallationServerIdContext = createContext<string | undefined>(undefined);

/** Host server ID for the enclosing plugin installation, or undefined outside a plugin surface. */
export function usePluginInstallationServerId(): string | undefined {
  return useContext(PluginInstallationServerIdContext);
}

/** Rebuilds the plugin installation's host server ID across React Native portals. */
export function usePluginInstallationServerIdBridge() {
  const serverId = usePluginInstallationServerId();
  return useCallback(
    (children: ReactNode) => (
      <PluginInstallationServerIdContext.Provider value={serverId}>
        {children}
      </PluginInstallationServerIdContext.Provider>
    ),
    [serverId],
  );
}

// A stale surface never inherits application RPC, navigation, or query access.
export function PluginInstallationProvider(_props: {
  plugin: InstalledPlugin;
  state?: PluginClientStateSource;
  children: ReactNode;
}) {
  return null;
}
