import { useCallback, useMemo } from "react";
import { useTranslation } from "react-i18next";
import {
  useSessionStore,
  type AgentFileExplorerState,
  type ExplorerDirectory,
} from "@/stores/session-store";
import { usePanelStore } from "@/stores/panel-store";
import { explorerFileFromReadResult } from "@/file-explorer/read-result";
import { parentExplorerPath } from "@/file-explorer/explorer-paths";
import { revealExplorerDirectory, revealExplorerEntry } from "@/file-explorer/tree";
import { useExplorerRevealStore } from "@/file-explorer/reveal-request";
import { clearFileFilter } from "@/file-explorer/filter";

function createExplorerState(): AgentFileExplorerState {
  return {
    directories: new Map(),
    files: new Map(),
    isLoading: false,
    lastError: null,
    pendingRequest: null,
    currentPath: ".",
    history: ["."],
    lastVisitedPath: ".",
    selectedEntryPath: null,
  };
}

function pushHistory(history: string[], path: string): string[] {
  const normalizedHistory = history.length === 0 ? ["."] : history;
  const last = normalizedHistory[normalizedHistory.length - 1];
  if (last === path) {
    return normalizedHistory;
  }
  return [...normalizedHistory, path];
}

export interface FileExplorerWorkspaceScope {
  workspaceId?: string | null;
  workspaceRoot?: string | null;
}

function normalizeWorkspaceValue(value: string | null | undefined): string | null {
  if (typeof value !== "string") {
    return null;
  }
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : null;
}

export function buildWorkspaceExplorerStateKey(scope: FileExplorerWorkspaceScope): string | null {
  const normalizedWorkspaceId = normalizeWorkspaceValue(scope.workspaceId);
  if (normalizedWorkspaceId) {
    return `workspace:${normalizedWorkspaceId}`;
  }
  const normalizedWorkspaceRoot = normalizeWorkspaceValue(scope.workspaceRoot);
  if (!normalizedWorkspaceRoot) {
    return null;
  }
  return `root:${normalizedWorkspaceRoot}`;
}

export function useFileExplorerActions(params: { serverId: string } & FileExplorerWorkspaceScope) {
  const { t } = useTranslation();
  const { serverId, workspaceId, workspaceRoot } = params;
  const connection = useSessionStore(
    (state) => state.sessions[serverId]?.connection?.workspaceGit ?? null,
  );
  const setFileExplorer = useSessionStore((state) => state.setFileExplorer);
  const normalizedWorkspaceRoot = useMemo(
    () => normalizeWorkspaceValue(workspaceRoot),
    [workspaceRoot],
  );
  const workspaceStateKey = useMemo(
    () =>
      buildWorkspaceExplorerStateKey({
        workspaceId,
        workspaceRoot: normalizedWorkspaceRoot,
      }),
    [workspaceId, normalizedWorkspaceRoot],
  );

  const updateExplorerState = useCallback(
    (updater: (prev: AgentFileExplorerState) => AgentFileExplorerState) => {
      if (!workspaceStateKey) {
        return;
      }
      setFileExplorer(serverId, (prev) => {
        const next = new Map(prev);
        const current = next.get(workspaceStateKey) ?? createExplorerState();
        next.set(workspaceStateKey, updater(current));
        return next;
      });
    },
    [serverId, setFileExplorer, workspaceStateKey],
  );

  const requestDirectoryListing = useCallback(
    async (
      path: string,
      options?: { recordHistory?: boolean; setCurrentPath?: boolean },
    ): Promise<ExplorerDirectory | null> => {
      if (!workspaceStateKey) {
        return null;
      }
      const normalizedPath = path && path.length > 0 ? path : ".";
      const shouldSetCurrentPath = options?.setCurrentPath ?? true;
      const shouldRecordHistory = options?.recordHistory ?? shouldSetCurrentPath;

      updateExplorerState((state) => ({
        ...state,
        isLoading: true,
        lastError: null,
        pendingRequest: { path: normalizedPath, mode: "list" },
        ...(shouldSetCurrentPath
          ? {
              currentPath: normalizedPath,
              history: shouldRecordHistory
                ? pushHistory(state.history, normalizedPath)
                : state.history,
              lastVisitedPath: normalizedPath,
            }
          : {}),
      }));

      if (!normalizedWorkspaceRoot) {
        updateExplorerState((state) => ({
          ...state,
          isLoading: false,
          lastError: t("workspace.fileExplorer.states.unavailable"),
          pendingRequest: null,
        }));
        return null;
      }

      if (!connection) {
        updateExplorerState((state) => ({
          ...state,
          isLoading: false,
          lastError: t("workspace.terminal.hostDisconnected"),
          pendingRequest: null,
        }));
        return null;
      }

      try {
        const directory = await connection.listDirectory(normalizedWorkspaceRoot, normalizedPath);
        updateExplorerState((state) => {
          const nextState: AgentFileExplorerState = {
            ...state,
            isLoading: false,
            lastError: null,
            pendingRequest: null,
            directories: state.directories,
            files: state.files,
          };

          const directories = new Map(state.directories);
          directories.set(directory.path, directory);
          nextState.directories = directories;

          return nextState;
        });
        return directory;
      } catch (error) {
        updateExplorerState((state) => ({
          ...state,
          isLoading: false,
          lastError:
            error instanceof Error
              ? error.message
              : t("workspace.fileExplorer.errors.failedToListDirectory"),
          pendingRequest: null,
        }));
        return null;
      }
    },
    [connection, normalizedWorkspaceRoot, t, updateExplorerState, workspaceStateKey],
  );

  const showHiddenFiles = useCallback(() => {
    const panel = usePanelStore.getState();
    if (!panel.explorerShowHiddenFiles) {
      panel.toggleExplorerShowHiddenFiles();
    }
  }, []);

  const expandPaths = useCallback(
    (paths: string[]) => {
      if (!workspaceStateKey) {
        return;
      }
      usePanelStore
        .getState()
        .setExpandedPathsForWorkspace(workspaceStateKey, (current) =>
          Array.from(new Set([...current, ...paths])),
        );
    },
    [workspaceStateKey],
  );

  const selectExplorerEntry = useCallback(
    (path: string | null) => {
      updateExplorerState((state) => ({
        ...state,
        selectedEntryPath: path,
      }));
    },
    [updateExplorerState],
  );

  const showEntry = useCallback(
    (entryPath: string) => {
      if (!workspaceStateKey) {
        return;
      }
      selectExplorerEntry(entryPath);
      useExplorerRevealStore.getState().request(workspaceStateKey, entryPath);
    },
    [selectExplorerEntry, workspaceStateKey],
  );

  const revealDirectory = useCallback(
    async (
      directoryPath: string,
      { select = false }: { select?: boolean } = {},
    ): Promise<boolean> => {
      if (!workspaceStateKey) {
        return false;
      }
      const listed = await revealExplorerDirectory({
        directoryPath,
        requestDirectoryListing,
        showHiddenFiles,
        expandPaths,
      });
      clearFileFilter(workspaceStateKey);
      if (listed && select) {
        showEntry(directoryPath);
      }
      return listed;
    },
    [expandPaths, requestDirectoryListing, showEntry, showHiddenFiles, workspaceStateKey],
  );

  const revealDirectoryIfCurrent = useCallback(
    async (directoryPath: string, isCurrent: () => boolean): Promise<boolean> => {
      if (!workspaceStateKey || !normalizedWorkspaceRoot || !connection || !isCurrent()) {
        return false;
      }
      const listings = new Map<string, ExplorerDirectory>();
      let showHidden = false;
      let expanded: string[] = [];
      try {
        const listed = await revealExplorerDirectory({
          directoryPath,
          showHiddenFiles: () => {
            showHidden = true;
          },
          expandPaths: (paths) => {
            expanded = paths;
          },
          requestDirectoryListing: async (path) => {
            if (!isCurrent()) return null;
            const directory = await connection.listDirectory(normalizedWorkspaceRoot, path);
            if (!isCurrent() || directory.path !== path) return null;
            listings.set(path, directory);
            return directory;
          },
        });
        if (!listed || !isCurrent()) return false;
      } catch {
        return false;
      }

      updateExplorerState((state) => ({
        ...state,
        directories: new Map([...state.directories, ...listings]),
      }));
      if (showHidden) showHiddenFiles();
      expandPaths(expanded);
      clearFileFilter(workspaceStateKey);
      showEntry(directoryPath);
      return true;
    },
    [
      connection,
      expandPaths,
      normalizedWorkspaceRoot,
      showEntry,
      showHiddenFiles,
      updateExplorerState,
      workspaceStateKey,
    ],
  );

  const revealEntry = useCallback(
    async (entryPath: string): Promise<boolean> => {
      if (!workspaceStateKey) {
        return false;
      }
      const found = await revealExplorerEntry({
        entryPath,
        requestDirectoryListing: (path) =>
          requestDirectoryListing(path, { recordHistory: false, setCurrentPath: false }),
        showHiddenFiles,
        expandPaths,
      });
      if (found) {
        clearFileFilter(workspaceStateKey);
        showEntry(entryPath);
      }
      return found;
    },
    [expandPaths, requestDirectoryListing, showEntry, showHiddenFiles, workspaceStateKey],
  );

  const requestFilePreview = useCallback(
    async (path: string) => {
      if (!workspaceStateKey) {
        return;
      }
      const normalizedPath = path && path.length > 0 ? path : ".";
      updateExplorerState((state) => ({
        ...state,
        isLoading: true,
        lastError: null,
        pendingRequest: { path: normalizedPath, mode: "file" },
      }));

      if (!normalizedWorkspaceRoot) {
        updateExplorerState((state) => ({
          ...state,
          isLoading: false,
          lastError: t("workspace.fileExplorer.states.unavailable"),
          pendingRequest: null,
        }));
        return;
      }

      if (!connection) {
        updateExplorerState((state) => ({
          ...state,
          isLoading: false,
          lastError: t("workspace.terminal.hostDisconnected"),
          pendingRequest: null,
        }));
        return;
      }

      try {
        const file = await connection.readFile(normalizedWorkspaceRoot, normalizedPath);
        updateExplorerState((state) => {
          const nextState: AgentFileExplorerState = {
            ...state,
            isLoading: false,
            lastError: null,
            pendingRequest: null,
            directories: state.directories,
            files: state.files,
          };

          const files = new Map(state.files);
          const explorerFile = explorerFileFromReadResult(file);
          files.set(explorerFile.path, explorerFile);
          nextState.files = files;

          return nextState;
        });
      } catch (error) {
        updateExplorerState((state) => ({
          ...state,
          isLoading: false,
          lastError: error instanceof Error ? error.message : t("panels.file.failedToLoadPreview"),
          pendingRequest: null,
        }));
      }
    },
    [connection, normalizedWorkspaceRoot, t, updateExplorerState, workspaceStateKey],
  );

  const requestFileDownloadToken = useCallback(
    async (path: string, root: string | null = normalizedWorkspaceRoot) => {
      if (!root) {
        throw new Error(t("workspace.fileExplorer.states.unavailable"));
      }
      if (!connection) {
        throw new Error(t("workspace.terminal.hostDisconnected"));
      }
      const payload = await connection.requestDownloadToken(root, path);
      if (payload.error) {
        throw new Error(payload.error);
      }
      return payload;
    },
    [connection, normalizedWorkspaceRoot, t],
  );

  const createEntry = useCallback(
    async (input: { parentPath: string; name: string; kind: "file" | "directory" }) => {
      if (!connection || !normalizedWorkspaceRoot) {
        return null;
      }
      const payload = await connection.createFileEntry({
        cwd: normalizedWorkspaceRoot,
        ...input,
      });
      if (payload.success) {
        await requestDirectoryListing(input.parentPath, {
          recordHistory: false,
          setCurrentPath: false,
        });
      }
      return payload;
    },
    [connection, normalizedWorkspaceRoot, requestDirectoryListing],
  );

  const renameEntry = useCallback(
    async (input: { path: string; name: string }) => {
      if (!connection || !normalizedWorkspaceRoot) {
        return null;
      }
      const payload = await connection.renameFileEntry({
        cwd: normalizedWorkspaceRoot,
        ...input,
      });
      if (payload.success) {
        await requestDirectoryListing(parentExplorerPath(input.path), {
          recordHistory: false,
          setCurrentPath: false,
        });
      }
      return payload;
    },
    [connection, normalizedWorkspaceRoot, requestDirectoryListing],
  );

  const duplicateEntry = useCallback(
    async (path: string) => {
      if (!connection || !normalizedWorkspaceRoot) {
        return null;
      }
      const payload = await connection.duplicateFileEntry({ cwd: normalizedWorkspaceRoot, path });
      if (payload.success) {
        await requestDirectoryListing(parentExplorerPath(path), {
          recordHistory: false,
          setCurrentPath: false,
        });
      }
      return payload;
    },
    [connection, normalizedWorkspaceRoot, requestDirectoryListing],
  );

  const deleteEntry = useCallback(
    async (path: string) => {
      if (!connection || !normalizedWorkspaceRoot) {
        return null;
      }
      const payload = await connection.deleteFileEntry({ cwd: normalizedWorkspaceRoot, path });
      if (payload.success) {
        await requestDirectoryListing(parentExplorerPath(path), {
          recordHistory: false,
          setCurrentPath: false,
        });
      }
      return payload;
    },
    [connection, normalizedWorkspaceRoot, requestDirectoryListing],
  );

  return {
    workspaceStateKey,
    revealDirectory,
    revealDirectoryIfCurrent,
    revealEntry,
    requestDirectoryListing,
    requestFilePreview,
    requestFileDownloadToken,
    createEntry,
    renameEntry,
    duplicateEntry,
    deleteEntry,
    selectExplorerEntry,
  };
}
