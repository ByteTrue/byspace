import { useThemeObject } from "@/app/theme-object";
import { resolveTerminalTheme, terminalDefaultColors } from "@/appearance/terminal-theme";
import { useSettings } from "@/hooks/use-settings";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import type { TerminalClient } from "@/daemon/daemon-connection";
import type { WorkspaceDescriptor } from "@/stores/session-store";
import { getHostRuntimeStore } from "@/runtime/host-runtime";
import { useStableEvent } from "@/lib/use-stable-event";
import { DaemonRpcError } from "@/rpc/error";
import { useTranslation } from "react-i18next";
import { useReplicaQuery } from "@/data/query";
import { workspaceTerminalsPushRoute } from "@/data/push-router";
import {
  buildTerminalsQueryKey,
  canCreateWorkspaceTerminal,
  collectKnownTerminalIds,
  collectScriptTerminalIds,
  collectStandaloneTerminalIds,
  reconcilePendingScriptTerminals,
  removeTerminalFromPayload,
  type ListTerminalsPayload,
  upsertCreatedTerminalPayload,
} from "@/screens/workspace/terminals/state";

export type TerminalTabDestination =
  | { kind: "open"; paneId?: string }
  | { kind: "replace"; tabId: string };

interface PendingTerminalCreateInput {
  destination: TerminalTabDestination;
}

export type TerminalLaunchState =
  | { phase: "waiting" | "starting" | "failed" | "checking" | "denied" | "cancelled" }
  | { phase: "unknown"; terminals: ListTerminalsPayload["terminals"] };

interface TerminalLaunchAttempt {
  destination: TerminalTabDestination;
  before: Set<string>;
  cwd: string | null;
  submitted: boolean;
  cancelled: boolean;
  outcomeUnknown: boolean;
}

function isLaunchDenied(error: unknown): boolean {
  return error instanceof DaemonRpcError && error.code === "access_denied";
}

interface UseWorkspaceTerminalsInput {
  connection: Pick<TerminalClient, "listTerminals" | "createTerminal" | "killTerminal"> | null;
  isConnected: boolean;
  isRouteFocused: boolean;
  normalizedServerId: string;
  normalizedWorkspaceId: string;
  workspaceDirectory: string | null;
  workspaceScripts: WorkspaceDescriptor["scripts"];
  hasHydratedWorkspaces: boolean;
  isMissingWorkspaceDirectory: boolean;
  onTerminalCreated: (input: { terminalId: string; destination: TerminalTabDestination }) => void;
  onScriptTerminalSelected: (terminalId: string) => void;
  isDestinationAvailable: (destination: TerminalTabDestination) => boolean;
}

export function useWorkspaceTerminals(input: UseWorkspaceTerminalsInput) {
  const {
    connection,
    isConnected,
    isRouteFocused,
    normalizedServerId,
    normalizedWorkspaceId,
    workspaceDirectory,
    workspaceScripts,
    hasHydratedWorkspaces,
    isMissingWorkspaceDirectory,
    onTerminalCreated,
    onScriptTerminalSelected,
    isDestinationAvailable,
  } = input;
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const theme = useThemeObject();
  const appearance = useSettings((settings) => settings.terminalAppearance);
  const [launchState, setLaunchState] = useState<TerminalLaunchState | null>(null);
  const launchAttempt = useRef<TerminalLaunchAttempt | null>(null);
  const [manualOpenIds, setManualOpenIds] = useState<Set<string>>(() => new Set());
  const holdForManualOpen = useCallback((ids: string[]) => {
    setManualOpenIds((current) => new Set([...current, ...ids]));
  }, []);
  useLayoutEffect(() => {
    setLaunchState(null);
    return () => {
      launchAttempt.current = null;
    };
  }, [normalizedServerId, normalizedWorkspaceId]);
  useLayoutEffect(() => {
    setManualOpenIds(new Set());
  }, [normalizedServerId, normalizedWorkspaceId]);

  const canCreateNow = useMemo(
    () =>
      canCreateWorkspaceTerminal({ isRouteFocused, connection, isConnected, workspaceDirectory }),
    [isRouteFocused, connection, isConnected, workspaceDirectory],
  );
  const queryKey = useMemo(
    () =>
      buildTerminalsQueryKey(normalizedServerId, workspaceDirectory, normalizedWorkspaceId || null),
    [normalizedServerId, normalizedWorkspaceId, workspaceDirectory],
  );
  const paneWorkspaceId = normalizedWorkspaceId || undefined;

  const query = useReplicaQuery({
    queryKey,
    enabled: canCreateNow,
    pushEvent: "terminals_changed",
    meta: workspaceTerminalsPushRoute({
      enabled: canCreateNow,
      serverId: normalizedServerId,
      cwd: workspaceDirectory ?? "",
      ...(paneWorkspaceId ? { workspaceId: paneWorkspaceId } : {}),
    }),
    queryFn: async () => {
      if (!connection || !workspaceDirectory) {
        throw new Error(t("workspace.terminal.hostDisconnected"));
      }
      if (paneWorkspaceId) {
        return await connection.listTerminals(workspaceDirectory, undefined, {
          workspaceId: paneWorkspaceId,
        });
      }
      return await connection.listTerminals(workspaceDirectory, undefined, {});
    },
  });
  const terminals = useMemo(() => query.data?.terminals ?? [], [query.data]);
  const liveTerminalIds = useMemo(() => terminals.map((terminal) => terminal.id), [terminals]);
  const [pendingScriptTerminalIds, setPendingScriptTerminalIds] = useState<Map<string, number>>(
    () => new Map(),
  );

  useEffect(() => {
    setPendingScriptTerminalIds(new Map());
  }, [normalizedServerId, normalizedWorkspaceId]);

  const dataUpdatedAt = query.dataUpdatedAt;
  useEffect(() => {
    setPendingScriptTerminalIds(reconcilePendingScriptTerminals(liveTerminalIds, dataUpdatedAt));
  }, [liveTerminalIds, dataUpdatedAt]);

  const knownTerminalIds = useMemo(
    () => collectKnownTerminalIds({ liveTerminalIds, pendingScriptTerminalIds }),
    [liveTerminalIds, pendingScriptTerminalIds],
  );
  const scriptTerminalIds = useMemo(
    () => collectScriptTerminalIds({ pendingScriptTerminalIds, scripts: workspaceScripts }),
    [pendingScriptTerminalIds, workspaceScripts],
  );
  const standaloneTerminalIds = useMemo(
    () => collectStandaloneTerminalIds({ terminals, scriptTerminalIds }),
    [scriptTerminalIds, terminals],
  );

  const readScopedTerminals = useStableEvent(async (attempt: TerminalLaunchAttempt) => {
    if (!connection || !workspaceDirectory || attempt.cwd !== workspaceDirectory) {
      throw new Error("Terminal launch scope changed");
    }
    return connection.listTerminals(workspaceDirectory, undefined, {
      workspaceId: paneWorkspaceId,
    });
  });

  const isCurrentAttempt = useStableEvent(
    (attempt: TerminalLaunchAttempt) =>
      launchAttempt.current === attempt &&
      !attempt.cancelled &&
      isRouteFocused &&
      (attempt.cwd === null || attempt.cwd === workspaceDirectory),
  );

  const finishLaunch = useStableEvent((attempt: TerminalLaunchAttempt, terminalId: string) => {
    if (!isCurrentAttempt(attempt)) return;
    if (isDestinationAvailable(attempt.destination)) {
      onTerminalCreated({ terminalId, destination: attempt.destination });
    } else {
      holdForManualOpen([terminalId]);
    }
    launchAttempt.current = null;
    setLaunchState(null);
  });

  const checkLaunch = useStableEvent(async (attempt: TerminalLaunchAttempt) => {
    if (!canCreateNow || launchAttempt.current !== attempt) return;
    if (!attempt.cancelled) setLaunchState({ phase: "checking" });
    try {
      const list = await readScopedTerminals(attempt);
      if (launchAttempt.current !== attempt) return;
      if (attempt.cancelled) {
        holdForManualOpen(
          list.terminals.map((terminal) => terminal.id).filter((id) => !attempt.before.has(id)),
        );
        launchAttempt.current = null;
        setLaunchState(null);
        return;
      }
      if (!isCurrentAttempt(attempt)) return;
      queryClient.setQueryData(queryKey, list);
      setLaunchState({
        phase: "unknown",
        terminals: list.terminals.filter((terminal) => !attempt.before.has(terminal.id)),
      });
    } catch {
      if (isCurrentAttempt(attempt)) setLaunchState({ phase: "unknown", terminals: [] });
    }
  });

  const canProceedWithLaunch = useStableEvent((attempt: TerminalLaunchAttempt) => {
    if (!isCurrentAttempt(attempt)) return false;
    if (isDestinationAvailable(attempt.destination)) return true;
    launchAttempt.current = null;
    setLaunchState(null);
    return false;
  });

  const isLaunchConnectionCurrent = (client: typeof connection, epoch: number | undefined) => {
    const currentHost = getHostRuntimeStore().getSnapshot(normalizedServerId);
    return (
      currentHost?.connectionEpoch === epoch &&
      currentHost?.daemonConnection?.terminal === client &&
      currentHost?.daemonConnection?.getConnectionState().status === "connected"
    );
  };

  const submitLaunch = useStableEvent(
    async (
      attempt: TerminalLaunchAttempt,
      launchClient: NonNullable<UseWorkspaceTerminalsInput["connection"]>,
      launchDirectory: string,
    ) => {
      attempt.submitted = true;
      try {
        const payload = await launchClient.createTerminal(launchDirectory, undefined, undefined, {
          defaultColors: terminalDefaultColors(resolveTerminalTheme(theme, appearance)),
          workspaceId: paneWorkspaceId,
        });
        if (!isCurrentAttempt(attempt)) {
          if (payload.terminal) holdForManualOpen([payload.terminal.id]);
          if (launchAttempt.current === attempt) {
            launchAttempt.current = null;
            setLaunchState(null);
          }
          return;
        }
        if (payload.terminal) {
          const terminal = payload.terminal;
          finishLaunch(attempt, terminal.id);
          queryClient.setQueryData<ListTerminalsPayload>(queryKey, (current) =>
            upsertCreatedTerminalPayload({
              current,
              terminal,
              workspaceDirectory: launchDirectory,
            }),
          );
          void queryClient.invalidateQueries({ queryKey });
        } else if (payload.error) {
          setLaunchState({ phase: "failed" });
        } else {
          setLaunchState({ phase: "unknown", terminals: [] });
          void checkLaunch(attempt);
        }
      } catch (error) {
        attempt.outcomeUnknown = true;
        if (launchAttempt.current === attempt && attempt.cancelled) {
          void checkLaunch(attempt);
          return;
        }
        if (!isCurrentAttempt(attempt)) return;
        if (isLaunchDenied(error)) {
          setLaunchState({ phase: "denied" });
        } else {
          setLaunchState({ phase: "unknown", terminals: [] });
          void checkLaunch(attempt);
        }
      }
    },
  );

  const startLaunch = useStableEvent(async (attempt: TerminalLaunchAttempt) => {
    if (!connection || !workspaceDirectory || !canCreateNow || !canProceedWithLaunch(attempt))
      return;
    const host = getHostRuntimeStore().getSnapshot(normalizedServerId);
    const launchEpoch = host?.connectionEpoch;
    attempt.cwd = workspaceDirectory;
    setLaunchState({ phase: "starting" });

    try {
      const list = await readScopedTerminals(attempt);
      if (!canProceedWithLaunch(attempt)) return;
      attempt.before = new Set(list.terminals.map((terminal) => terminal.id));
    } catch (error) {
      if (isCurrentAttempt(attempt)) {
        setLaunchState({
          phase: isLaunchDenied(error) ? "denied" : "failed",
        });
      }
      return;
    }

    if (!isLaunchConnectionCurrent(connection, launchEpoch)) {
      setLaunchState({ phase: "failed" });
      return;
    }
    await submitLaunch(attempt, connection, workspaceDirectory);
  });

  const killMutation = useMutation({
    mutationFn: async (terminalId: string) => {
      if (!connection) {
        throw new Error(t("workspace.terminal.hostDisconnected"));
      }
      const payload = await connection.killTerminal(terminalId);
      if (!payload.success) {
        throw new Error("Unable to close terminal");
      }
      return payload;
    },
  });

  useEffect(() => {
    const attempt = launchAttempt.current;
    if (!attempt || launchState?.phase !== "waiting") return;
    if (canCreateNow) {
      void startLaunch(attempt);
    } else if (hasHydratedWorkspaces && isMissingWorkspaceDirectory) {
      setLaunchState({ phase: "failed" });
    }
  }, [canCreateNow, hasHydratedWorkspaces, isMissingWorkspaceDirectory, launchState, startLaunch]);

  const checkAfterReconnect = useStableEvent(() => {
    const attempt = launchAttempt.current;
    if (
      attempt &&
      canCreateNow &&
      (launchState?.phase === "unknown" || (attempt.cancelled && attempt.outcomeUnknown))
    ) {
      void checkLaunch(attempt);
    }
  });

  useEffect(() => {
    checkAfterReconnect();
  }, [canCreateNow, checkAfterReconnect]);

  const createTerminal = useStableEvent(({ destination }: PendingTerminalCreateInput) => {
    if (launchAttempt.current || !isRouteFocused) return;
    const attempt = {
      destination,
      before: new Set<string>(),
      cwd: workspaceDirectory,
      submitted: false,
      cancelled: false,
      outcomeUnknown: false,
    };
    launchAttempt.current = attempt;
    setLaunchState({ phase: "waiting" });
  });

  const retryLaunch = useStableEvent(() => {
    const attempt = launchAttempt.current;
    if (attempt && launchState?.phase === "failed") {
      attempt.submitted = false;
      setLaunchState({ phase: "waiting" });
    }
  });

  const refreshLaunch = useStableEvent(() => {
    if (launchAttempt.current && launchState?.phase === "unknown") {
      void checkLaunch(launchAttempt.current);
    }
  });

  const recoverTerminal = useStableEvent(async (terminalId: string) => {
    const attempt = launchAttempt.current;
    if (!attempt || launchState?.phase !== "unknown" || !canCreateNow) return;
    if (!launchState.terminals.some((terminal) => terminal.id === terminalId)) return;
    setLaunchState({ phase: "checking" });
    try {
      const list = await readScopedTerminals(attempt);
      if (!isCurrentAttempt(attempt)) return;
      if (list.terminals.some((terminal) => terminal.id === terminalId)) {
        finishLaunch(attempt, terminalId);
        return;
      }
      setLaunchState({
        phase: "unknown",
        terminals: list.terminals.filter((terminal) => !attempt.before.has(terminal.id)),
      });
    } catch {
      if (isCurrentAttempt(attempt)) setLaunchState({ phase: "unknown", terminals: [] });
    }
  });

  const dismissLaunch = useStableEvent(() => {
    const attempt = launchAttempt.current;
    if (
      attempt?.submitted &&
      (launchState?.phase === "starting" || launchState?.phase === "checking")
    ) {
      attempt.cancelled = true;
      setLaunchState({ phase: "cancelled" });
      return;
    }
    if (launchState?.phase === "unknown") {
      holdForManualOpen(launchState.terminals.map((terminal) => terminal.id));
    }
    launchAttempt.current = null;
    setLaunchState(null);
  });

  useLayoutEffect(() => {
    if (!isRouteFocused) dismissLaunch();
  }, [dismissLaunch, isRouteFocused]);

  useLayoutEffect(() => {
    const attempt = launchAttempt.current;
    if (attempt?.cwd && attempt.cwd !== workspaceDirectory) {
      launchAttempt.current = null;
      setLaunchState(null);
    }
  }, [workspaceDirectory]);

  const handleScriptTerminalStarted = useCallback(
    (terminalId: string) => {
      setPendingScriptTerminalIds((pendingTerminalIds) => {
        if (pendingTerminalIds.get(terminalId) === query.dataUpdatedAt) {
          return pendingTerminalIds;
        }
        const nextTerminalIds = new Map(pendingTerminalIds);
        nextTerminalIds.set(terminalId, query.dataUpdatedAt);
        return nextTerminalIds;
      });
      onScriptTerminalSelected(terminalId);
      void queryClient.invalidateQueries({ queryKey });
    },
    [onScriptTerminalSelected, query.dataUpdatedAt, queryClient, queryKey],
  );

  const handleViewScriptTerminal = useCallback(
    (terminalId: string) => {
      onScriptTerminalSelected(terminalId);
    },
    [onScriptTerminalSelected],
  );

  const removeTerminalFromCache = useCallback(
    (terminalId: string) => {
      queryClient.setQueryData<ListTerminalsPayload>(
        queryKey,
        removeTerminalFromPayload(terminalId),
      );
    },
    [queryClient, queryKey],
  );

  const invalidateTerminals = useCallback(() => {
    void queryClient.invalidateQueries({ queryKey });
  }, [queryClient, queryKey]);

  const autoOpenTerminalIds = useMemo(
    () => standaloneTerminalIds.filter((id) => !manualOpenIds.has(id)),
    [standaloneTerminalIds, manualOpenIds],
  );

  return {
    canCreateNow,
    launchState,
    retryLaunch,
    refreshLaunch,
    recoverTerminal,
    dismissLaunch,
    createTerminal,
    handleScriptTerminalStarted,
    handleViewScriptTerminal,
    invalidateTerminals,
    killMutation,
    knownTerminalIds,
    liveTerminalIds,
    query,
    queryKey,
    removeTerminalFromCache,
    standaloneTerminalIds: autoOpenTerminalIds,
    terminals,
  };
}
