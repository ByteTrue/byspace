import {
  createContext,
  useCallback,
  useContext,
  useMemo,
  type ComponentType,
  type ReactNode,
} from "react";
import { useTranslation } from "react-i18next";
import { SquarePen, SquareTerminal } from "lucide-react";
import invariant from "tiny-invariant";
import type { NewTabSelection } from "@/workspace-tabs/new-tab";
import type { WorkspaceTabTarget } from "@/workspace-tabs/model";
import { panelSupportsHost, type PaneHost } from "@/panels/panel-manifest";
import {
  getPanelRegistration,
  type PanelIconProps,
  type PanelPresentation,
} from "@/panels/panel-registry";
import { ensurePanelsRegistered } from "@/panels/register-panels";
import { getBuiltInLaunchOrder, type BuiltInLaunchItemId } from "./internal/catalog";

export type WorkspaceTabLaunchPurpose = "primary" | "supporting";

export type WorkspaceTabLaunchDestination =
  | { kind: "open"; paneId?: string }
  | { kind: "replace"; tabId: string };

export interface NewTabLauncher {
  showChanges: boolean;
  showPullRequest: boolean;
  terminalDisabled: boolean;
  launch: (selection: NewTabSelection, destination: WorkspaceTabLaunchDestination) => void;
}

export interface WorkspaceTabLaunchItem {
  id: string;
  label: string;
  Icon?: ComponentType<PanelIconProps>;
  shortcutActionId?: string;
  disabled: boolean;
  panelKind: WorkspaceTabTarget["kind"];
  /** The fixed view this item can toggle in a configuration menu, or null for launch-only items. */
  toggleTarget: WorkspaceTabTarget | null;
  launch: (destination: WorkspaceTabLaunchDestination) => void;
}

export interface WorkspaceTabLaunchGroup {
  id: "tabs" | "plugin-panels";
  label: string | null;
  items: readonly WorkspaceTabLaunchItem[];
}

const NewTabLauncherContext = createContext<NewTabLauncher | null>(null);

export function NewTabLauncherProvider({
  value,
  children,
}: {
  value: NewTabLauncher;
  children: ReactNode;
}) {
  return <NewTabLauncherContext.Provider value={value}>{children}</NewTabLauncherContext.Provider>;
}

export function useTerminalTabLauncher() {
  const launcher = useContext(NewTabLauncherContext);
  return launcher?.terminalDisabled ? null : launcher?.launch;
}

const BUILT_IN_SELECTIONS = {
  agent: { kind: "agent" },
  terminal: { kind: "terminal" },
  changes: { kind: "target", target: { kind: "changes_tree" } },
  diff: { kind: "target", target: { kind: "working_diff" } },
  files: { kind: "target", target: { kind: "files" } },
  pullRequest: { kind: "target", target: { kind: "pull_request" } },
} satisfies Record<BuiltInLaunchItemId, NewTabSelection>;

function getLaunchPresentation(kind: WorkspaceTabTarget["kind"]): PanelPresentation {
  const registration = getPanelRegistration(kind);
  invariant(registration?.presentation, `Panel ${kind} has no launch presentation`);
  return registration.presentation;
}

export function useWorkspaceTabLaunchCatalog(input: {
  purpose: WorkspaceTabLaunchPurpose;
  host: PaneHost;
}): readonly WorkspaceTabLaunchGroup[] {
  const { purpose, host } = input;
  const { t } = useTranslation();
  const launcher = useContext(NewTabLauncherContext);
  invariant(launcher, "NewTabLauncherProvider is required");
  ensurePanelsRegistered();

  const launchSelection = useCallback(
    (selection: NewTabSelection) => (destination: WorkspaceTabLaunchDestination) => {
      launcher.launch(selection, destination);
    },
    [launcher],
  );

  return useMemo(() => {
    const changesPresentation = getLaunchPresentation("changes_tree");
    const diffPresentation = getLaunchPresentation("working_diff");
    const filesPresentation = getLaunchPresentation("files");
    const pullRequestPresentation = getLaunchPresentation("pull_request");
    const builtIns: Record<BuiltInLaunchItemId, WorkspaceTabLaunchItem & { hidden?: boolean }> = {
      agent: {
        id: "agent",
        label: t("workspace.tabs.fallback.agent"),
        Icon: SquarePen,
        shortcutActionId: "workspace-tab-target-agent",
        disabled: false,
        panelKind: "draft",
        toggleTarget: null,
        launch: launchSelection(BUILT_IN_SELECTIONS.agent),
      },
      terminal: {
        id: "terminal",
        label: t("workspace.tabs.fallback.terminal"),
        Icon: SquareTerminal,
        shortcutActionId: "workspace-terminal-new",
        disabled: launcher.terminalDisabled,
        panelKind: "terminal",
        toggleTarget: null,
        launch: launchSelection(BUILT_IN_SELECTIONS.terminal),
      },
      changes: {
        id: "changes",
        label: changesPresentation.label(t),
        Icon: changesPresentation.icon,
        disabled: false,
        panelKind: "changes_tree",
        toggleTarget: BUILT_IN_SELECTIONS.changes.target,
        hidden: !launcher.showChanges,
        launch: launchSelection(BUILT_IN_SELECTIONS.changes),
      },
      diff: {
        id: "diff",
        label: diffPresentation.label(t),
        Icon: diffPresentation.icon,
        shortcutActionId: "workspace-tab-target-changes",
        disabled: false,
        panelKind: "working_diff",
        toggleTarget: null,
        hidden: !launcher.showChanges,
        launch: launchSelection(BUILT_IN_SELECTIONS.diff),
      },
      files: {
        id: "files",
        label: filesPresentation.label(t),
        Icon: filesPresentation.icon,
        shortcutActionId: "workspace-tab-target-files",
        disabled: false,
        panelKind: "files",
        toggleTarget: BUILT_IN_SELECTIONS.files.target,
        launch: launchSelection(BUILT_IN_SELECTIONS.files),
      },
      pullRequest: {
        id: "pull-request",
        label: pullRequestPresentation.label(t),
        Icon: pullRequestPresentation.icon,
        disabled: false,
        panelKind: "pull_request",
        toggleTarget: null,
        hidden: !launcher.showPullRequest,
        launch: launchSelection(BUILT_IN_SELECTIONS.pullRequest),
      },
    };
    const tabItems = getBuiltInLaunchOrder(purpose).flatMap((id) => {
      const item = builtIns[id];
      return item.hidden || !panelSupportsHost(item.panelKind, host) ? [] : [item];
    });

    const pluginItems: WorkspaceTabLaunchItem[] = []; // Plugin panels are retired (issue 025 C6)

    const groups: WorkspaceTabLaunchGroup[] = [{ id: "tabs", label: null, items: tabItems }];
    if (pluginItems.length > 0) {
      groups.push({ id: "plugin-panels", label: null, items: pluginItems });
    }
    return groups;
  }, [launchSelection, launcher, purpose, host, t]);
}

export { getBuiltInLaunchOrder } from "./internal/catalog";
