export const COMMAND_CENTER_TABS = ["all", "workspaces", "files", "actions"] as const;

export type CommandCenterTab = (typeof COMMAND_CENTER_TABS)[number];

export function availableCommandCenterTabs(options: {
  hasWorkspace: boolean;
}): readonly CommandCenterTab[] {
  return options.hasWorkspace ? COMMAND_CENTER_TABS : ["all", "workspaces", "actions"];
}

export function resolveCommandCenterTab(
  requested: CommandCenterTab,
  available: readonly CommandCenterTab[],
): CommandCenterTab {
  return available.includes(requested) ? requested : "all";
}

export function rotateCommandCenterTab(
  current: CommandCenterTab,
  direction: "next" | "previous",
  available: readonly CommandCenterTab[],
): CommandCenterTab {
  if (available.length === 0) {
    return "all";
  }
  const currentIndex = available.indexOf(current);
  if (currentIndex === -1) {
    return available[0] ?? "all";
  }
  const delta = direction === "next" ? 1 : -1;
  const nextIndex = (currentIndex + delta + available.length) % available.length;
  return available[nextIndex] ?? "all";
}
