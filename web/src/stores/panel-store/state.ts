import {
  buildExplorerCheckoutKey,
  resolveExplorerTabForCheckout,
  type ExplorerTab,
} from "../../file-explorer/explorer-tab-memory";
import { type ExplorerCheckoutContext } from "../../file-explorer/explorer-checkout-context";
import { z } from "zod";

export type MobilePanelView = "agent" | "agent-list" | "file-explorer";

export interface MobilePanelSelection {
  target: MobilePanelView;
  revision: number;
}

export interface DesktopSidebarState {
  agentListOpen: boolean;
  focusModeEnabled: boolean;
}

export type SortOption = "name" | "modified" | "size";

// The desktop sidebar: shadcn's 16rem by default, dragged on its rail between these bounds.
export const DEFAULT_SIDEBAR_WIDTH = 256;
export const MIN_SIDEBAR_WIDTH = 200;
export const MAX_SIDEBAR_WIDTH = 600;

export const DEFAULT_TREE_RAIL_WIDTH = 260;
export const MIN_TREE_RAIL_WIDTH = 180;
export const MAX_TREE_RAIL_WIDTH = 600;

export interface PanelLayoutInput {
  isCompact: boolean;
}

export interface PanelCoreState {
  mobilePanel: MobilePanelSelection;
  desktop: DesktopSidebarState;
  explorerTab: ExplorerTab;
  explorerTabByCheckout: Record<string, ExplorerTab>;
}

function clampNumber(value: number, min: number, max: number): number {
  if (!Number.isFinite(value)) {
    return min;
  }
  return Math.max(min, Math.min(max, value));
}

export function clampSidebarWidth(width: number): number {
  return clampNumber(width, MIN_SIDEBAR_WIDTH, MAX_SIDEBAR_WIDTH);
}

export function clampTreeRailWidth(width: number): number {
  return clampNumber(width, MIN_TREE_RAIL_WIDTH, MAX_TREE_RAIL_WIDTH);
}

export function selectIsAgentListOpen(state: PanelCoreState, input: PanelLayoutInput): boolean {
  return input.isCompact ? state.mobilePanel.target === "agent-list" : state.desktop.agentListOpen;
}

/**
 * The overlay explorer exists only on compact layouts. Wider layouts render the
 * explorer as workspace tabs — see `@/workspace-tabs/explorer-surface`.
 */
export function selectIsCompactFileExplorerOpen(state: PanelCoreState): boolean {
  return state.mobilePanel.target === "file-explorer";
}

export function setMobilePanelTarget(
  selection: MobilePanelSelection,
  target: MobilePanelView,
): MobilePanelSelection {
  if (selection.target === target) {
    return selection;
  }
  return { target, revision: selection.revision + 1 };
}

function resolveExplorerTabFromCheckout(
  state: PanelCoreState,
  checkout: ExplorerCheckoutContext,
): ExplorerTab {
  return resolveExplorerTabForCheckout({
    serverId: checkout.serverId,
    cwd: checkout.cwd,
    isGit: checkout.isGit,
    explorerTabByCheckout: state.explorerTabByCheckout,
  });
}

export interface OpenFileExplorerPatch {
  mobilePanel: MobilePanelSelection;
  explorerTab: ExplorerTab;
}

export function buildOpenFileExplorerPatch(
  state: PanelCoreState,
  checkout: ExplorerCheckoutContext,
): OpenFileExplorerPatch {
  return {
    mobilePanel: setMobilePanelTarget(state.mobilePanel, "file-explorer"),
    explorerTab: resolveExplorerTabFromCheckout(state, checkout),
  };
}

export type ToggleFileExplorerPatch = OpenFileExplorerPatch | { mobilePanel: MobilePanelSelection };

export function buildToggleFileExplorerPatch(
  state: PanelCoreState,
  checkout: ExplorerCheckoutContext,
): ToggleFileExplorerPatch {
  if (!selectIsCompactFileExplorerOpen(state)) {
    return buildOpenFileExplorerPatch(state, checkout);
  }
  return { mobilePanel: setMobilePanelTarget(state.mobilePanel, "agent") };
}

const ExplorerTabSchema = z.enum(["changes", "files", "pr"]);

export const PanelPersistedStateSchema = z.strictObject({
  desktop: z.strictObject({
    agentListOpen: z.boolean(),
    focusModeEnabled: z.boolean(),
  }),
  explorerTab: ExplorerTabSchema,
  explorerTabByCheckout: z.record(z.string(), ExplorerTabSchema),
  expandedPathsByWorkspace: z.record(z.string(), z.array(z.string())),
  diffCollapsedFoldersByWorkspace: z.record(z.string(), z.array(z.string())),
  collapsedFilePathsByWorkspace: z.record(z.string(), z.array(z.string())),
  sidebarWidth: z.number(),
  explorerSortOption: z.enum(["name", "modified", "size"]),
  explorerShowHiddenFiles: z.boolean(),
  treeRailWidth: z.number(),
  fileTreeVisible: z.boolean(),
});

export { buildExplorerCheckoutKey, resolveExplorerTabForCheckout };
export type { ExplorerTab, ExplorerCheckoutContext };
