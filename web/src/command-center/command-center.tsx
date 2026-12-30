import React, {
  memo,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type KeyboardEvent as ReactKeyboardEvent,
} from "react";
import { useTranslation } from "react-i18next";
import { Archive, Check, ChevronRight, Folder, X } from "lucide-react";
import { useArchivedWorkspaceSearch } from "@/archived-workspaces/internal/use-archived-workspace-search";
import type { ArchivedWorkspace } from "@/archived-workspaces/internal/group";
import { useAggregatedAgents } from "@/hooks/use-aggregated-agents";
import type { AggregatedAgent } from "@/types/agent-directory";
import { useProjects } from "@/hooks/use-projects";
import { useIsCompactFormFactor } from "@/constants/layout";
import { isImeComposingKeyboardEvent } from "@/keyboard/ime";
import { useKeyboardActionDispatcher } from "@/keyboard/keyboard-action-dispatcher-context";
import { getHostRuntimeStore, useHosts } from "@/runtime/host-runtime";
import { useKeyboardShortcutsStore, type CommandCenterScope } from "@/keyboard/shortcuts-store";
import { shallow, useShallow } from "zustand/shallow";
import {
  navigateToWorkspace,
  useActiveWorkspaceSelection,
} from "@/stores/navigation-active-workspace-store";
import { useSessionStore } from "@/stores/session-store";
import {
  clearCommandCenterFocusRestoreElement,
  takeCommandCenterFocusRestoreElement,
} from "@/command-center/command-center-focus-restore";
import { navigateToAgent } from "@/utils/navigate-to-agent";
import { getProjectSummaryForHostProject } from "@/utils/projects";
import { projectIconPlaceholderLabelFromDisplayName } from "@/utils/project-display-name";
import { formatLocalizedTimeAgo } from "@/lib/time";
import { focusWithRetries } from "@/platform/web-focus";
import { createProjectIconTarget } from "@/projects/icon-target";
import { useProjectIcons } from "@/projects/icons";
import { ProjectIconView } from "@/projects/project-icon-view";
import { useCommandCenterContributions } from "@/command-center/provider";
import {
  joinSubtitleParts,
  moveActiveResultId,
  preserveActiveResultId,
  projectCommandCenterRows,
  type CommandCenterFileResult,
  type CommandCenterListGroup,
  type CommandCenterResult,
  type CommandCenterWorkspaceAgent,
  type CommandCenterWorkspaceResult,
} from "@/command-center/results";
import { buildCommandCenterSections } from "@/command-center/sections";
import {
  availableCommandCenterTabs,
  resolveCommandCenterTab,
  rotateCommandCenterTab,
  type CommandCenterTab,
} from "@/command-center/tabs";
import { useWorkspaceFileSearch } from "@/command-center/workspace-file-search";
import {
  createWorkspaceRanker,
  workspaceChoice,
  type WorkspaceChoice,
} from "@/command-center/workspace-search";
import { MaterialFileIcon } from "@/widgets/material-file-icon";
import { getProviderIcon } from "@/widgets/provider-icons";
import { Shortcut } from "@/widgets/shortcut";
import { Badge } from "@/ui/badge";
import { Button } from "@/ui/button";
import {
  Command,
  CommandDialog,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
  CommandSeparator,
} from "@/ui/command";
import { Spinner } from "@/ui/spinner";
import { Tabs, TabsList, TabsTrigger } from "@/ui/tabs";

const NO_WORKSPACE_AGENTS: readonly CommandCenterWorkspaceAgent[] = [];
const WORKSPACE_ICON_TEXT_STYLE = { fontSize: 10, fontWeight: 600 } as const;

function resolveAgentTitle(title: string | null | undefined): string | null {
  const trimmed = title?.trim() ?? "";
  return trimmed.length > 0 ? trimmed : null;
}

function groupWorkspaceAgents(
  agents: readonly AggregatedAgent[],
): Map<string, CommandCenterWorkspaceAgent[]> {
  const byWorkspace = new Map<string, CommandCenterWorkspaceAgent[]>();
  const newestFirst = [...agents].sort(
    (left, right) => right.lastActivityAt.getTime() - left.lastActivityAt.getTime(),
  );
  for (const agent of newestFirst) {
    const title = resolveAgentTitle(agent.title);
    if (!agent.workspaceId || !title) continue;
    const key = `${agent.serverId}:${agent.workspaceId}`;
    const list = byWorkspace.get(key) ?? [];
    list.push({ id: agent.id, title, provider: agent.provider, cwd: agent.cwd });
    byWorkspace.set(key, list);
  }
  return byWorkspace;
}

function archivedAgents(agents: ArchivedWorkspace["agents"]): CommandCenterWorkspaceAgent[] {
  // Untitled Agents are not searchable, but can still be the default archived target.
  return agents.map(({ id, title, provider, cwd }) => {
    const name = resolveAgentTitle(title) ?? "";
    return { id, title: name, provider, cwd };
  });
}

function createWorkspaceResultAction(serverId: string, workspaceId: string) {
  return () => {
    clearCommandCenterFocusRestoreElement();
    navigateToWorkspace({ serverId, workspaceId });
  };
}

function createAgentResultAction(serverId: string) {
  return (agentId: string) => {
    clearCommandCenterFocusRestoreElement();
    navigateToAgent({ serverId, agentId });
  };
}

function createArchivedAgentAction(serverId: string, workspaceId: string) {
  return (agentId: string) => {
    clearCommandCenterFocusRestoreElement();
    navigateToAgent({ serverId, agentId, workspaceId, pin: true });
  };
}

function useWorkspacesArriving(open: boolean, hosts: readonly { serverId: string }[]): boolean {
  const serverIds = useMemo(() => (open ? hosts.map((host) => host.serverId) : []), [hosts, open]);
  const runtime = getHostRuntimeStore();
  const hydratedServerIds = useSessionStore(
    useShallow((state) =>
      serverIds.filter((serverId) => state.sessions[serverId]?.hasHydratedWorkspaces === true),
    ),
  );
  // A reconnecting Host can stay in initial_loading indefinitely. Only online
  // directories can contribute results to the current search.
  return useSyncExternalStore(
    (notify) => runtime.subscribeAll(notify),
    () =>
      serverIds.some((serverId) => {
        const snapshot = runtime.getSnapshot(serverId);
        return (
          snapshot?.connectionStatus === "online" &&
          (!hydratedServerIds.includes(serverId) ||
            snapshot.agentDirectoryStatus === "initial_loading" ||
            snapshot.agentDirectoryStatus === "revalidating")
        );
      }),
  );
}

interface WorkspaceRows {
  active: CommandCenterWorkspaceResult[];
  archived: CommandCenterWorkspaceResult[];
  loading: boolean;
}

function useWorkspaceRows(
  open: boolean,
  archivedWorkspaces: readonly ArchivedWorkspace[],
): WorkspaceRows {
  const { agents } = useAggregatedAgents({ demand: open });
  const { projects } = useProjects({ enabled: open });
  const hosts = useHosts();
  const workspacesArriving = useWorkspacesArriving(open, hosts);
  const showHost = hosts.length > 1;
  const iconTargets = useMemo(
    () =>
      open
        ? projects.flatMap((project) =>
            project.hosts.flatMap((host) => {
              const target = createProjectIconTarget({
                projectViewKey: project.viewKey,
                placement: { ...host, iconWorkingDir: host.repoRoot },
              });
              return target ? [target] : [];
            }),
          )
        : [],
    [open, projects],
  );
  const iconDataByProjectViewKey = useProjectIcons({ projects: iconTargets });

  const active = useMemo(() => {
    if (!open) return [];
    const agentsByWorkspace = groupWorkspaceAgents(agents);
    const rows: CommandCenterWorkspaceResult[] = [];
    for (const project of projects) {
      const workspaceProject = {
        viewKey: project.viewKey,
        name: project.projectName,
        iconDataUri: iconDataByProjectViewKey.get(project.viewKey) ?? null,
      };
      for (const host of project.hosts) {
        for (const workspace of host.workspaces) {
          if (workspace.archivingAt) continue;
          const key = `${host.serverId}:${workspace.id}`;
          rows.push({
            kind: "workspace",
            id: `workspace:${key}`,
            title: workspace.name,
            subtitle: joinSubtitleParts([
              showHost ? host.serverName : null,
              project.projectName,
              workspace.currentBranch,
            ]),
            serverId: host.serverId,
            workspaceId: workspace.id,
            project: workspaceProject,
            changeRequestNumber: workspace.changeRequestNumber,
            activityAt: workspace.statusEnteredAt ?? null,
            agents: agentsByWorkspace.get(key) ?? NO_WORKSPACE_AGENTS,
            matchedAgent: null,
            archivedAgentId: null,
            background: false,
            run: createWorkspaceResultAction(host.serverId, workspace.id),
            openAgent: createAgentResultAction(host.serverId),
          });
        }
      }
    }
    return rows;
  }, [agents, iconDataByProjectViewKey, open, projects, showHost]);

  const archived = useMemo(() => {
    const activeIds = new Set(active.map((row) => row.id));
    const hostLabels = new Map(hosts.map((host) => [host.serverId, host.label]));
    return archivedWorkspaces.flatMap<CommandCenterWorkspaceResult>((workspace) => {
      const id = `workspace:${workspace.key}`;
      if (activeIds.has(id)) return [];
      const project = workspace.projectKey
        ? getProjectSummaryForHostProject(projects, workspace.serverId, workspace.projectKey)
        : undefined;
      const projectName = project?.projectName ?? workspace.projectName ?? workspace.name;
      const openAgent = createArchivedAgentAction(workspace.serverId, workspace.workspaceId);
      const latestAgentId = workspace.agents[0]?.id;
      if (!latestAgentId) return [];
      return [
        {
          kind: "workspace",
          id,
          title: workspace.name,
          subtitle: joinSubtitleParts([
            showHost ? (hostLabels.get(workspace.serverId) ?? workspace.serverId) : null,
            projectName,
            workspace.branch,
          ]),
          serverId: workspace.serverId,
          workspaceId: workspace.workspaceId,
          project: {
            viewKey: project?.viewKey ?? `archived:${workspace.key}`,
            name: projectName,
            iconDataUri: project ? (iconDataByProjectViewKey.get(project.viewKey) ?? null) : null,
          },
          changeRequestNumber: null,
          activityAt: workspace.archivedAt,
          agents: archivedAgents(workspace.agents),
          matchedAgent: null,
          archivedAgentId: latestAgentId,
          background: false,
          run: () => openAgent(latestAgentId),
          openAgent,
        },
      ];
    });
  }, [active, archivedWorkspaces, hosts, iconDataByProjectViewKey, projects, showHost]);

  return {
    active,
    archived,
    loading: workspacesArriving,
  };
}

interface ResultSelection {
  workspaceId: string | null;
  id: string;
  choice: WorkspaceChoice | null;
}

function resultSelection(
  row: CommandCenterResult | undefined,
  workspaceId: string | null,
): ResultSelection | null {
  if (!row) return null;
  let choice: WorkspaceChoice | null = null;
  if (row.kind === "workspace") choice = workspaceChoice(row);
  return { workspaceId, id: row.id, choice };
}

function stillSelected(
  selection: ResultSelection | null,
  results: readonly CommandCenterResult[],
): boolean {
  if (!selection) return false;
  const row = results.find((result) => result.id === selection.id);
  if (!row) return false;
  if (row.kind !== "workspace") return true;
  return shallow(selection.choice, workspaceChoice(row));
}

interface CommandCenterState {
  open: boolean;
  scope: CommandCenterScope;
  clearScope(): void;
  tabs: readonly CommandCenterTab[];
  tab: CommandCenterTab;
  selectTab(tab: CommandCenterTab): void;
  query: string;
  setQuery(query: string): void;
  activeId: string | null;
  setActiveId(id: string): void;
  groups: readonly CommandCenterListGroup[];
  results: readonly CommandCenterResult[];
  inputRef: React.RefObject<HTMLInputElement | null>;
  workspaceSearchError: string | null;
  fileSearchFailed: boolean;
  loading: boolean;
  close(): void;
  select(result: CommandCenterResult): void;
  key(event: { key: string; shiftKey?: boolean }): boolean;
}

function useCommandCenterState(): CommandCenterState {
  const keyboardActionDispatcher = useKeyboardActionDispatcher();
  const { t } = useTranslation();
  const open = useKeyboardShortcutsStore((state) => state.commandCenterOpen);
  const scope = useKeyboardShortcutsStore((state) => state.commandCenterScope);
  const requestedTab = useKeyboardShortcutsStore((state) => state.commandCenterTab);
  const setOpen = useKeyboardShortcutsStore((state) => state.setCommandCenterOpen);
  const setTab = useKeyboardShortcutsStore((state) => state.setCommandCenterTab);
  const snapshot = useCommandCenterContributions();
  const inputRef = useRef<HTMLInputElement>(null);
  const previousOpenRef = useRef(open);
  const [query, setQueryState] = useState("");
  const [selection, setSelection] = useState<ResultSelection | null>(null);
  const activeWorkspace = useActiveWorkspaceSelection();
  const hasWorkspace = activeWorkspace !== null;
  const tabs = useMemo(() => availableCommandCenterTabs({ hasWorkspace }), [hasWorkspace]);
  const archivedOnly = scope === "archived";
  const tab = resolveCommandCenterTab(archivedOnly ? "workspaces" : requestedTab, tabs);
  const showBackground = false;
  const listsWorkspaces = tab === "all" || tab === "workspaces";
  const archivedSearch = useArchivedWorkspaceSearch(query, {
    enabled: open && listsWorkspaces,
    requireQuery: !archivedOnly,
  });
  const workspaceRows = useWorkspaceRows(open, archivedSearch.workspaces);
  const currentWorkspaceId = activeWorkspace
    ? `workspace:${activeWorkspace.serverId}:${activeWorkspace.workspaceId}`
    : null;
  const currentSelection = selection?.workspaceId === currentWorkspaceId ? selection : null;
  const activeId = currentSelection ? currentSelection.id : null;
  const choice = currentSelection ? currentSelection.choice : null;
  const rankWorkspaces = useMemo(() => createWorkspaceRanker(choice), [choice]);
  const {
    entries: fileSearchEntries,
    loading: fileSearchLoading,
    failed: fileSearchFailed,
    openFile,
  } = useWorkspaceFileSearch({
    enabled:
      open &&
      tabs.includes("files") &&
      (tab === "files" || (tab === "all" && Boolean(query.trim()))),
    query,
  });
  const files = useMemo(
    () =>
      fileSearchEntries.map<CommandCenterFileResult>((entry) => ({
        kind: "file",
        id: `file:${entry.path}`,
        filePath: entry.path,
        disabled: fileSearchLoading,
        title: entry.name,
        subtitle: entry.directory,
        run: () => openFile(entry.path),
      })),
    [fileSearchEntries, fileSearchLoading, openFile],
  );
  const sections = useMemo(
    () =>
      open
        ? buildCommandCenterSections({
            tab,
            query,
            rankWorkspaces,
            workspaces: workspaceRows.active,
            archivedOnly,
            archivedWorkspaces: workspaceRows.archived,
            archivedMatchedByHost: archivedSearch.matchedByHost,
            showBackground,
            currentWorkspaceId,
            contributions: snapshot.contributions,
            files,
            titles: {
              recentWorkspaces: t("shell.commandCenter.recentWorkspaces"),
              workspaces: archivedOnly
                ? t("sidebar.sections.archive")
                : t("shell.commandCenter.workspaces"),
              files: t("shell.commandCenter.files"),
            },
          })
        : [],
    [
      archivedOnly,
      archivedSearch.matchedByHost,
      currentWorkspaceId,
      files,
      open,
      query,
      rankWorkspaces,
      showBackground,
      snapshot.contributions,
      t,
      tab,
      workspaceRows.active,
      workspaceRows.archived,
    ],
  );
  const projection = useMemo(() => projectCommandCenterRows(sections), [sections]);
  const resolvedActiveId = preserveActiveResultId(activeId, projection.selectableResults);
  // Don't resurrect a removed choice if the same ID reappears later.
  const lostSelection = !stillSelected(currentSelection, projection.selectableResults);
  if (selection && lostSelection) setSelection(null);
  const setActiveId = useCallback(
    (id: string | null) => {
      const row = projection.selectableResults.find((result) => result.id === id);
      setSelection(resultSelection(row, currentWorkspaceId));
    },
    [currentWorkspaceId, projection.selectableResults],
  );
  let workspaceSearchError: string | null = null;
  if (archivedSearch.isError) {
    workspaceSearchError = t("shell.commandCenter.archiveSearchFailed");
  } else if (archivedSearch.hostErrors.length > 0) {
    workspaceSearchError = t("shell.commandCenter.workspaceSearchIncomplete", {
      hosts: archivedSearch.hostErrors.map((host) => host.serverName).join(", "),
    });
  }
  const workspacePending = archivedSearch.pending || workspaceRows.loading;
  const loading = fileSearchLoading || (listsWorkspaces && workspacePending);

  const setQuery = useCallback((next: string) => {
    setQueryState(next);
    setSelection(null);
  }, []);

  const close = useCallback(() => setOpen(false), [setOpen]);
  const select = useCallback(
    (result: CommandCenterResult) => {
      setOpen(false);
      void result.run();
    },
    [setOpen],
  );
  const selectTab = useCallback(
    (next: CommandCenterTab) => {
      setTab(next);
      setSelection(null);
      inputRef.current?.focus();
    },
    [setTab],
  );
  const key = useCallback(
    (event: { key: string; shiftKey?: boolean }): boolean => {
      if (!open) return false;
      const pressed = event.key;
      const results = projection.selectableResults;
      if (pressed === "Escape") {
        close();
        return true;
      }
      if (pressed === "Tab") {
        selectTab(rotateCommandCenterTab(tab, event.shiftKey ? "previous" : "next", tabs));
        return true;
      }
      if (pressed === "Backspace" && !query.trim() && tab !== "all") {
        selectTab("all");
        return true;
      }
      if (pressed === "Enter") {
        const selected = results.find((result) => result.id === resolvedActiveId);
        if (selected) select(selected);
        return true;
      }
      if (pressed !== "ArrowDown" && pressed !== "ArrowUp") return false;
      if (results.length === 0) return false;
      const direction = pressed === "ArrowDown" ? "next" : "previous";
      setActiveId(moveActiveResultId(resolvedActiveId, results, direction));
      return true;
    },
    [
      close,
      open,
      projection.selectableResults,
      query,
      resolvedActiveId,
      setActiveId,
      select,
      selectTab,
      tab,
      tabs,
    ],
  );

  useEffect(() => {
    const wasOpen = previousOpenRef.current;
    previousOpenRef.current = open;
    if (open) {
      const timer = setTimeout(() => inputRef.current?.focus(), 0);
      return () => clearTimeout(timer);
    }
    setQueryState("");
    setSelection(null);
    if (!wasOpen) return;
    const element = takeCommandCenterFocusRestoreElement();
    if (!element) return;
    const cancel = focusWithRetries({
      focus: () => element.focus(),
      isFocused: () => typeof document !== "undefined" && document.activeElement === element,
      onTimeout: () =>
        keyboardActionDispatcher.dispatch({ id: "message-input.focus", scope: "message-input" }),
    });
    return cancel;
  }, [keyboardActionDispatcher, open]);

  return {
    open,
    scope,
    clearScope: () => selectTab("all"),
    tabs,
    tab,
    selectTab,
    query,
    setQuery,
    activeId: resolvedActiveId,
    setActiveId,
    groups: projection.groups,
    results: projection.selectableResults,
    inputRef,
    workspaceSearchError,
    fileSearchFailed,
    loading,
    close,
    select,
    key,
  };
}

function ResultContent({ result }: { result: CommandCenterResult }) {
  const { t, i18n } = useTranslation();

  if (result.kind === "file") {
    return (
      <>
        <span
          className="flex size-4 shrink-0 items-center justify-center"
          data-testid="command-center-file-icon"
        >
          <MaterialFileIcon fileName={result.title} />
        </span>
        <span className="min-w-0 flex-1 truncate" data-testid="command-center-file-line">
          <span data-testid="command-center-file-name">{result.title}</span>
          {result.subtitle ? (
            <span className="text-muted-foreground" data-testid="command-center-file-path">
              {" "}
              {result.subtitle}
            </span>
          ) : null}
        </span>
      </>
    );
  }
  if (result.kind === "workspace") {
    const key = result.id.slice("workspace:".length);
    const initial = projectIconPlaceholderLabelFromDisplayName(result.project.name);
    const AgentIcon = result.matchedAgent
      ? getProviderIcon(result.matchedAgent.provider, result.serverId)
      : null;
    const relativeTime = result.activityAt
      ? formatLocalizedTimeAgo({
          date: result.activityAt,
          language: i18n.language,
          justNow: t("shell.commandCenter.justNow"),
        })
      : null;
    return (
      <span
        className="flex min-w-0 flex-1 items-start gap-2.5"
        data-testid={`command-center-workspace-${key}`}
      >
        <span className="mt-0.5 flex size-4 shrink-0 items-center justify-center">
          <ProjectIconView
            iconDataUri={result.project.iconDataUri}
            initial={initial}
            projectViewKey={result.project.viewKey}
            size={16}
            textStyle={WORKSPACE_ICON_TEXT_STYLE}
          />
        </span>
        <span className="flex min-w-0 flex-1 flex-col gap-0.5">
          <span className="flex min-w-0 items-center gap-2">
            <span className="min-w-0 flex-1 truncate" data-testid="command-center-workspace-title">
              {result.title}
            </span>
            {result.archivedAgentId ? (
              <Badge variant="outline" className="h-4 shrink-0 gap-1 px-1.5 text-[10px]">
                <Archive className="size-2.5" />
                {t("workspace.git.statuses.archived")}
              </Badge>
            ) : null}
            {relativeTime ? (
              <span className="shrink-0 text-xs text-muted-foreground tabular-nums">
                {relativeTime}
              </span>
            ) : null}
          </span>
          <span
            className="truncate text-xs text-muted-foreground"
            data-testid="command-center-workspace-subtitle"
          >
            {result.subtitle}
          </span>
          {result.matchedAgent ? (
            <span
              className="flex min-w-0 items-center gap-1.5 text-xs text-muted-foreground"
              data-testid="command-center-workspace-agent"
            >
              {AgentIcon ? (
                <span className="flex size-3.5 shrink-0 items-center justify-center">
                  <AgentIcon size={12} color="currentColor" />
                </span>
              ) : null}
              <span className="truncate">{result.matchedAgent.title}</span>
            </span>
          ) : null}
        </span>
      </span>
    );
  }
  const presentation = result.contribution.presentation;
  const Icon = presentation.icon;
  if (presentation.kind === "action") {
    return (
      <>
        {Icon ? (
          <span className="flex size-4 shrink-0 items-center justify-center">
            <Icon size={16} />
          </span>
        ) : null}
        <span className="flex min-w-0 flex-1 flex-col">
          <span className="truncate">{presentation.title}</span>
          {presentation.subtitle ? (
            <span className="text-xs text-muted-foreground">{presentation.subtitle}</span>
          ) : null}
        </span>
        {presentation.shortcutKeys ? <Shortcut chord={presentation.shortcutKeys} /> : null}
      </>
    );
  }
  return (
    <>
      {Icon ? (
        <span className="flex size-4 shrink-0 items-center justify-center">
          <Icon size={16} />
        </span>
      ) : null}
      <span className="flex min-w-0 flex-1 items-center gap-1">
        {presentation.path.map((part, index) => (
          <span
            key={presentation.path.slice(0, index + 1).join("\u0000")}
            className="flex min-w-0 items-center gap-1"
          >
            {index > 0 ? (
              <ChevronRight className="size-3.5 shrink-0 text-muted-foreground" />
            ) : null}
            <span
              className={
                index === presentation.path.length - 1
                  ? "truncate"
                  : "truncate text-muted-foreground"
              }
            >
              {part}
            </span>
          </span>
        ))}
      </span>
      {presentation.selected ? <Check className="size-4 shrink-0" /> : null}
    </>
  );
}

const ResultRow = memo(function ResultRow({
  result,
  onSelect,
}: {
  result: CommandCenterResult;
  onSelect(result: CommandCenterResult): void;
}) {
  const choice =
    result.kind === "contribution" && result.contribution.presentation.kind === "choice"
      ? result.contribution.presentation
      : null;
  const label =
    result.kind === "file"
      ? [result.title, result.subtitle].filter(Boolean).join(" ")
      : choice?.path.join(" › ");
  const handleSelect = useCallback(() => onSelect(result), [onSelect, result]);
  return (
    <CommandItem
      value={result.id}
      disabled={result.kind === "file" && result.disabled}
      onSelect={handleSelect}
      aria-label={label}
      aria-pressed={choice?.selected}
      data-testid={
        result.kind === "file" ? `command-center-file-row-${result.filePath}` : choice?.testId
      }
    >
      <ResultContent result={result} />
    </CommandItem>
  );
});

function ResultGroup({
  group,
  divider,
  onSelect,
}: {
  group: CommandCenterListGroup;
  divider: boolean;
  onSelect(result: CommandCenterResult): void;
}) {
  return (
    <>
      {divider ? <CommandSeparator /> : null}
      <CommandGroup heading={group.title}>
        {group.results.map((result) => (
          <ResultRow key={result.id} result={result} onSelect={onSelect} />
        ))}
      </CommandGroup>
    </>
  );
}

declare const CloseWatcher: new () => EventTarget & { destroy(): void };

export function CommandCenter() {
  const { t } = useTranslation();
  const state = useCommandCenterState();
  const handleTabChange = useCallback(
    (value: string) => {
      state.selectTab(value as CommandCenterTab);
    },
    [state],
  );
  const handleKeyDown = useCallback(
    (event: ReactKeyboardEvent<HTMLDivElement>) => {
      if (event.defaultPrevented || isImeComposingKeyboardEvent(event.nativeEvent)) return;
      if (event.key === "Escape") return;
      if (event.key === "Backspace" && state.query) return;
      if (state.key({ key: event.key, shiftKey: event.shiftKey })) event.preventDefault();
    },
    [state],
  );
  const { close } = state;
  const compact = useIsCompactFormFactor();
  useEffect(() => {
    // Android Back is a system close request, not a keydown. Let the browser
    // dismiss the keyboard first, then Search, without adding a history entry.
    if (!compact || !state.open || typeof CloseWatcher === "undefined") return;
    const watcher = new CloseWatcher();
    watcher.addEventListener("close", close);
    return () => watcher.destroy();
  }, [close, compact, state.open]);
  const handleOpenChange = useCallback(
    (open: boolean) => {
      if (!open) close();
    },
    [close],
  );
  const activeId = state.activeId;
  useEffect(() => {
    if (!state.open || !activeId) return;
    document
      .querySelector(`[data-slot="command-item"][data-value="${CSS.escape(activeId)}"]`)
      ?.scrollIntoView({ block: "nearest" });
  }, [activeId, state.open]);

  const ScopeIcon = state.scope === "archived" ? Archive : Folder;
  const scopeLabel =
    state.scope === "archived" ? t("sidebar.sections.archive") : t("shell.commandCenter.files");
  const hasFiles = state.tabs.includes("files");
  let placeholder = hasFiles
    ? t("shell.commandCenter.placeholder")
    : t("shell.commandCenter.placeholderWithoutFiles");
  if (state.tab === "workspaces") {
    placeholder = t("shell.commandCenter.workspacePlaceholder");
  } else if (state.tab === "files") {
    placeholder = t("shell.commandCenter.filePlaceholder");
  } else if (state.tab === "actions") {
    placeholder = t("shell.commandCenter.actionPlaceholder");
  }

  return (
    <CommandDialog
      open={state.open}
      onOpenChange={handleOpenChange}
      title={placeholder}
      description={placeholder}
      className={
        compact
          ? "top-[calc(env(safe-area-inset-top)+1rem)] max-h-[calc(100%-env(safe-area-inset-top)-env(safe-area-inset-bottom)-2rem)] grid-rows-[minmax(0,1fr)]"
          : "sm:max-w-2xl"
      }
    >
      <Command
        shouldFilter={false}
        value={activeId ?? ""}
        onValueChange={state.setActiveId}
        onKeyDown={handleKeyDown}
        data-testid="command-center-panel"
      >
        <div className="relative flex items-center gap-1" data-testid="command-center-header">
          {state.scope ? (
            <Button
              variant="secondary"
              size="xs"
              type="button"
              onClick={state.clearScope}
              data-testid={`command-center-${state.scope}-scope`}
              className="mt-1 ml-1"
            >
              <ScopeIcon className="size-3.5 text-muted-foreground" />
              {scopeLabel}
              <X className="size-3 text-muted-foreground" />
            </Button>
          ) : null}
          <div className="min-w-0 flex-1">
            <CommandInput
              ref={state.inputRef}
              value={state.query}
              onValueChange={state.setQuery}
              placeholder={placeholder}
              autoCapitalize="none"
              autoCorrect="off"
              data-testid="command-center-input"
            />
          </div>
          <span
            className="pointer-events-none absolute top-1/2 right-3 flex size-4 -translate-y-1/2 items-center justify-center"
            data-testid="command-center-file-search-status"
          >
            {state.loading ? (
              <Spinner
                className="size-3.5 text-muted-foreground"
                aria-label={
                  state.tab === "files"
                    ? t("shell.commandCenter.searchingFiles")
                    : t("shell.commandCenter.searching")
                }
                data-testid="command-center-file-search-loading"
              />
            ) : null}
          </span>
        </div>
        <div className="border-b px-3 py-1.5" data-testid="command-center-tabs">
          <Tabs value={state.tab} onValueChange={handleTabChange}>
            <TabsList className="h-7">
              {state.tabs.map((item) => (
                <TabsTrigger
                  key={item}
                  value={item}
                  className="px-2.5 py-0.5 text-xs"
                  data-testid={`command-center-tab-${item}`}
                >
                  {t(`shell.commandCenter.tabs.${item}`)}
                </TabsTrigger>
              ))}
            </TabsList>
          </Tabs>
        </div>
        {state.workspaceSearchError ? (
          <p role="status" className="border-b px-4 py-3 text-sm wrap-anywhere text-status-danger">
            {state.workspaceSearchError}
          </p>
        ) : null}
        {state.fileSearchFailed ? (
          <p
            aria-live="polite"
            className="border-b px-4 py-3 text-sm text-status-danger"
            data-testid="command-center-file-search-error"
          >
            {t("shell.commandCenter.fileSearchFailed")}
          </p>
        ) : null}
        <CommandList className="max-h-[min(28rem,60vh)]" data-testid="command-center-results">
          {state.groups.length === 0 &&
          !state.workspaceSearchError &&
          !state.fileSearchFailed &&
          !state.loading ? (
            <CommandEmpty>{t("shell.commandCenter.noMatches")}</CommandEmpty>
          ) : null}
          {state.groups.map((group, index) => (
            <ResultGroup
              key={group.key}
              group={group}
              divider={index > 0}
              onSelect={state.select}
            />
          ))}
        </CommandList>
      </Command>
    </CommandDialog>
  );
}
