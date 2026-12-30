import { useCallback } from "react";
import { useTranslation } from "react-i18next";
import { Alert, AlertDescription } from "@/ui/alert";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";
import { navigateToHostWorkspaceRoute } from "@/navigation/workspace-route-navigation";
import { buildHostWorkspaceRoute } from "@/utils/host-routes";
import { useWorkspaceHistory, type WorkspaceHistoryRow } from "./internal/use-workspace-history";

export function WorkspaceHistoryList({
  serverId,
  search,
  isSearchPending,
}: {
  serverId: string | null;
  search: string;
  isSearchPending: boolean;
}) {
  const { t } = useTranslation();
  const history = useWorkspaceHistory(serverId, search);

  if (isSearchPending || history.isLoading) {
    return (
      <div className="flex flex-1 items-center justify-center text-muted-foreground">
        <Spinner className="size-8" />
      </div>
    );
  }

  return (
    <div className="min-h-0 flex-1 overflow-y-auto px-3 pt-3 md:px-6">
      {history.failedHosts.length > 0 ? (
        <Alert variant="destructive" className="mb-3">
          {history.failedHosts.map((host) => (
            <AlertDescription key={host.serverId}>
              {t("sessions.hostLoadFailed", { host: host.label })}
            </AlertDescription>
          ))}
          <Button
            className="w-fit"
            variant="ghost"
            disabled={history.isFetching}
            onClick={history.refresh}
          >
            {t("common.actions.retry")}
          </Button>
        </Alert>
      ) : null}
      {history.rows.length === 0 && history.failedHosts.length === 0 ? (
        <p className="py-6 text-center text-sm text-muted-foreground">
          {search ? t("sessions.noMatchingWorkspaces") : t("sessions.noArchivedWorkspaces")}
        </p>
      ) : null}
      <ul className="divide-y divide-border" aria-label={t("sessions.archivedWorkspaces")}>
        {history.rows.map((row) => (
          <WorkspaceHistoryItem key={JSON.stringify([row.serverId, row.workspaceId])} row={row} />
        ))}
      </ul>
      {history.hasMore ? (
        <div className="flex justify-center py-4">
          <Button variant="ghost" disabled={history.isFetching} onClick={history.loadMore}>
            {t("sessions.actions.loadMore")}
          </Button>
        </div>
      ) : null}
    </div>
  );
}

function WorkspaceHistoryItem({ row }: { row: WorkspaceHistoryRow }) {
  const { t } = useTranslation();
  const { serverId, workspaceId } = row;
  const openRecovery = useCallback(() => {
    navigateToHostWorkspaceRoute(
      `${buildHostWorkspaceRoute(serverId, workspaceId)}?recover=1`,
      () => {},
    );
  }, [serverId, workspaceId]);

  return (
    <li>
      <Button
        type="button"
        variant="ghost"
        data-testid={`history-workspace-${serverId}-${workspaceId}`}
        className="h-auto w-full flex-col items-start gap-1 px-3 py-2.5 text-left whitespace-normal"
        onClick={openRecovery}
      >
        <span className="text-sm font-medium break-all">{row.name}</span>
        <span className="text-xs break-all text-muted-foreground">{row.cwd}</span>
        <span className="text-xs text-muted-foreground">
          {[
            row.serverName,
            row.projectName,
            row.branch,
            t("sessions.workspaceAgentCount", { count: row.agentCount }),
          ]
            .filter(Boolean)
            .join(" · ")}
        </span>
      </Button>
    </li>
  );
}
