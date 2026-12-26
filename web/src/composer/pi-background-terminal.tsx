import type { AgentClient } from "@/daemon/daemon-connection";
import { useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useMemo, useState, type MouseEvent } from "react";
import { useTranslation } from "react-i18next";
import {
  ComposerTrackPill,
  ComposerTrackRow,
  type ComposerTrackPillSegment,
} from "@/composer/tracks";
import { useFetchQuery } from "@/data/query";
import { useHostRuntimeConnection, useHostRuntimeIsConnected } from "@/runtime/host-runtime";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";

interface PiBackgroundTerminalScope {
  serverId: string;
  agentId: string;
}

export class PiBackgroundTerminalError extends Error {
  constructor(
    readonly action: "list" | "stop",
    readonly reason: "superseded" | "daemon-error" | "unavailable",
    message: string,
    readonly taskId?: string,
  ) {
    super(message);
    this.name = "PiBackgroundTerminalError";
  }
}

export function PiBackgroundTerminalTrack({ serverId, agentId }: PiBackgroundTerminalScope) {
  const connection = useHostRuntimeConnection(serverId)?.agent ?? null;
  const isConnected = useHostRuntimeIsConnected(serverId);
  if (!connection || !isConnected) return null;
  return (
    <ConnectedPiBackgroundTerminalTrack
      key={`${serverId}:${agentId}`}
      connection={connection}
      serverId={serverId}
      agentId={agentId}
    />
  );
}

function ConnectedPiBackgroundTerminalTrack({
  connection,
  serverId,
  agentId,
}: PiBackgroundTerminalScope & {
  connection: Pick<AgentClient, "managePiBackgroundTerminal">;
}) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const queryKey = useMemo(
    () => ["pi-background-terminal", serverId, agentId],
    [serverId, agentId],
  );
  const [stoppingIds, setStoppingIds] = useState<ReadonlySet<string>>(new Set());
  const [stopErrors, setStopErrors] = useState<Readonly<Record<string, string>>>({});
  const generation = useMemo(
    () => ({ connection, active: true, revision: 0, epoch: 0, pending: new Set<string>() }),
    [connection],
  );
  useEffect(() => {
    generation.active = true;
    return () => {
      generation.active = false;
      generation.epoch++;
      generation.pending.clear();
      generation.revision++;
      void queryClient.cancelQueries({ queryKey, exact: true });
    };
  }, [generation, queryClient, queryKey]);
  const query = useFetchQuery({
    queryKey,
    queryFn: async ({ signal }) => {
      const revision = ++generation.revision;
      const result = await connection.managePiBackgroundTerminal(agentId);
      if (signal.aborted || !generation.active || revision !== generation.revision) {
        throw new PiBackgroundTerminalError(
          "list",
          "superseded",
          "Background activity request was superseded",
        );
      }
      if (result.error !== null)
        throw new PiBackgroundTerminalError("list", "daemon-error", result.error);
      return result.tasks;
    },
    dataShape: "list",
    staleTimeMs: 0,
    refetchInterval: (current) => (current.state.data == null ? 60_000 : 10_000),
    refetchOnWindowFocus: false,
    retry: false,
  });
  const tasks = query.data;
  const refetch = query.refetch;
  const handleStop = useCallback(
    async (event: MouseEvent<HTMLButtonElement>) => {
      const taskId = event.currentTarget.value;
      const currentTasks = queryClient.getQueryData<typeof tasks>(queryKey);
      if (
        !generation.active ||
        generation.pending.has(taskId) ||
        !currentTasks?.some(
          (task) => task.id === taskId && task.status === "running" && task.canStop === true,
        )
      )
        return;
      generation.pending.add(taskId);
      const epoch = generation.epoch;
      const isCurrent = () => generation.active && epoch === generation.epoch;
      const revision = ++generation.revision;
      setStoppingIds((current) => new Set(current).add(taskId));
      setStopErrors((current) => {
        const next = { ...current };
        delete next[taskId];
        return next;
      });
      try {
        await queryClient.cancelQueries({ queryKey, exact: true });
        if (!isCurrent()) return;
        const result = await connection.managePiBackgroundTerminal(agentId, taskId);
        if (!isCurrent()) return;
        if (result.error !== null || result.tasks === null) {
          throw new PiBackgroundTerminalError(
            "stop",
            result.error !== null ? "daemon-error" : "unavailable",
            result.error ?? t("piBackgroundTerminal.unavailable"),
            taskId,
          );
        }
        // A newer refresh owns the roster. An older stop acknowledgement must not replace it.
        if (revision === generation.revision) {
          queryClient.setQueryData(queryKey, result.tasks);
        }
      } catch (error) {
        if (!isCurrent()) return;
        setStopErrors((current) => ({
          ...current,
          [taskId]: error instanceof Error ? error.message : String(error),
        }));
      } finally {
        if (isCurrent()) {
          generation.pending.delete(taskId);
          setStoppingIds((current) => {
            const next = new Set(current);
            next.delete(taskId);
            return next;
          });
        }
      }
    },
    [agentId, connection, generation, queryClient, queryKey, t],
  );
  const dismissError = useCallback((event: MouseEvent<HTMLButtonElement>) => {
    const taskId = event.currentTarget.value;
    setStopErrors((current) => {
      const next = { ...current };
      delete next[taskId];
      return next;
    });
  }, []);
  const handleRetry = useCallback(() => {
    void refetch();
  }, [refetch]);
  const running = tasks?.filter((task) => task.status === "running").length ?? 0;
  const segments = useMemo<ComposerTrackPillSegment[]>(
    () => [
      {
        bucket: running > 0 ? "running" : null,
        text: t("piBackgroundTerminal.count", { count: running }),
      },
    ],
    [running, t],
  );
  const visibleTasks = tasks?.filter((task) => task.status === "running" || stopErrors[task.id]);
  if (!visibleTasks?.length) return null;

  const panelTitle = t("piBackgroundTerminal.title");
  return (
    <ComposerTrackPill
      segments={segments}
      panelTitle={panelTitle}
      accessibilityLabel={t("piBackgroundTerminal.accessibilityLabel", { count: running })}
      testID="pi-background-terminal-track"
    >
      <div className="w-96 max-w-[calc(100vw-2rem)]" aria-label={panelTitle} role="group">
        {query.isError ? (
          <div className="flex items-center gap-2 px-3 py-2 text-sm text-destructive">
            <span className="min-w-0 flex-1">{t("piBackgroundTerminal.listFailed")}</span>
            <Button type="button" variant="outline" size="xs" onClick={handleRetry}>
              {t("common.actions.retry")}
            </Button>
          </div>
        ) : null}
        {visibleTasks.map((task) => {
          const stopping = stoppingIds.has(task.id);
          const error = stopErrors[task.id];
          const title = task.description?.trim() || task.command || task.kind || task.id;
          const elapsed = task.startedAt ? formatElapsed(task.startedAt) : null;
          return (
            <div key={task.id}>
              <ComposerTrackRow accessibilityLabel={title}>
                <div className="min-w-0 flex-1">
                  <div className="truncate text-sm text-foreground" title={title}>
                    {title}
                  </div>
                  {task.command && task.command !== title ? (
                    <div className="truncate text-xs text-muted-foreground" title={task.command}>
                      {task.command}
                    </div>
                  ) : null}
                  <div className="truncate text-xs text-muted-foreground">
                    {task.kind === "shell" || !task.kind
                      ? t("piBackgroundTerminal.kind")
                      : task.kind}{" "}
                    ·{" "}
                    {stopping
                      ? t("piBackgroundTerminal.stopping")
                      : t(`piBackgroundTerminal.status.${task.status}`)}
                    {elapsed ? " · " + elapsed : ""}
                  </div>
                </div>
                {task.status === "running" && task.canStop === true ? (
                  <Button
                    type="button"
                    variant="outline"
                    size="xs"
                    aria-label={t("piBackgroundTerminal.stopCommand", {
                      command: task.command || title,
                    })}
                    aria-busy={stopping}
                    disabled={stopping}
                    onClick={handleStop}
                    value={task.id}
                  >
                    {stopping ? <Spinner data-icon="inline-start" /> : null}
                    {t("piBackgroundTerminal.stop")}
                  </Button>
                ) : null}
              </ComposerTrackRow>
              {error ? (
                <div
                  role="alert"
                  className="mx-3 mb-2 flex items-start gap-2 text-xs text-destructive"
                >
                  <span className="min-w-0 flex-1 wrap-anywhere">
                    {t("piBackgroundTerminal.stopFailed")} {error}
                  </span>
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    onClick={dismissError}
                    value={task.id}
                  >
                    {t("common.actions.dismiss")}
                  </Button>
                </div>
              ) : null}
            </div>
          );
        })}
      </div>
    </ComposerTrackPill>
  );
}

function formatElapsed(startedAt: string): string | null {
  const started = Date.parse(startedAt);
  if (!Number.isFinite(started)) return null;
  const seconds = Math.max(0, Math.floor((Date.now() - started) / 1000));
  if (seconds < 60) return `${seconds}s`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes}m`;
  return `${Math.floor(minutes / 60)}h ${minutes % 60}m`;
}
