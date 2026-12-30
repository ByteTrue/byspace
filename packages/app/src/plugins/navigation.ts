import { createContext, createElement, useCallback, useContext, type ReactNode } from "react";
import type { PluginOpenScreenInput } from "@getpaseo/plugin/client";
import type { InstalledPlugin } from "./types";
import type { PluginNavigation } from "./actions";

function unavailable(): never {
  throw new Error("This client does not open plugin surfaces.");
}

export function openPluginScreen(_input: {
  plugin: InstalledPlugin;
  screen: PluginOpenScreenInput;
  beforeNavigate?: () => void;
  navigate?: (route: string) => void;
  rememberHost?: (contributionId: string, serverId: string) => void;
}): void {
  unavailable();
}

export type PluginNavigationRoute = string;

const PluginNavigateContext = createContext<((route: PluginNavigationRoute) => void) | undefined>(
  undefined,
);

/** Supplies a boundary navigation handler for tests or hosts outside the root router. */
export function PluginNavigateProvider({
  navigate,
  children,
}: {
  navigate?: (route: PluginNavigationRoute) => void;
  children: ReactNode;
}) {
  return createElement(PluginNavigateContext.Provider, { value: navigate }, children);
}

export function usePluginNavigate(): ((route: PluginNavigationRoute) => void) | undefined {
  return useContext(PluginNavigateContext);
}

export function usePluginOpenScreen(
  plugin: InstalledPlugin | null,
): (input: PluginOpenScreenInput) => void {
  const navigate = usePluginNavigate();
  return useCallback(
    (screen: PluginOpenScreenInput) => {
      if (!plugin) throw new Error("Plugin is unavailable");
      openPluginScreen({ plugin, screen, navigate });
    },
    [navigate, plugin],
  );
}

export function createPluginNavigation(
  _input: {
    serverId: string;
    workspaceId: string | null;
  },
  _deps?: {
    navigate?: (route: PluginNavigationRoute) => void;
    rememberHost?: (contributionId: string, serverId: string) => void;
    /** Closes what covers the app. Runs once a destination is accepted, before going there. */
    beforeNavigate?: () => void;
  },
): PluginNavigation {
  return {
    openSettings: unavailable,
    openSurface: unavailable,
    openWorkspacePanel: unavailable,
    openAgentPanel: unavailable,
  };
}
