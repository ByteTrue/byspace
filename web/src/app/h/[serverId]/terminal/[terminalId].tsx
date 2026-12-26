import { useCallback, useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import { HostRouteBootstrapBoundary } from "@/app/host-route-bootstrap-boundary";
import { useFetchQuery } from "@/data/query";
import { getHostRuntimeStore, useHostRuntimeSnapshot } from "@/runtime/host-runtime";
import { useLocalSearchParams, useRouter } from "@/platform/navigation";
import { navigateToWorkspace } from "@/stores/navigation-active-workspace-store";
import { buildHostRootRoute } from "@/utils/host-routes";
import { Alert, AlertTitle } from "@/ui/alert";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";
import { NotificationOperationError, notificationOperation } from "@/push-notifications/errors";

export default function HostTerminalRoute() {
  return (
    <HostRouteBootstrapBoundary>
      <TerminalTarget />
    </HostRouteBootstrapBoundary>
  );
}

function TerminalTarget() {
  const { t } = useTranslation();
  const router = useRouter();
  const { serverId = "", terminalId = "" } = useLocalSearchParams<{
    serverId?: string;
    terminalId?: string;
  }>();
  const runtime = useHostRuntimeSnapshot(serverId);
  const connection = runtime?.daemonConnection;
  const online = runtime?.connectionStatus === "online";
  const opened = useRef<string | null>(null);
  const lookup = useFetchQuery({
    queryKey: ["terminalNotificationTarget", serverId, terminalId],
    queryFn: async () => {
      if (!connection) throw new NotificationOperationError("terminal-connection");
      const response = await notificationOperation("terminal-lookup", () =>
        connection.terminal.listTerminals(),
      );
      return response.terminals.find((terminal) => terminal.id === terminalId)?.workspaceId ?? null;
    },
    enabled: online && Boolean(connection),
    staleTimeMs: 0,
    retry: false,
    dataShape: "value",
  });

  useEffect(() => {
    if (!online || !lookup.isSuccess || lookup.isFetching) return;
    const key = `${serverId}:${terminalId}:${lookup.data}`;
    if (opened.current === key) return;
    opened.current = key;
    if (!lookup.data) {
      router.replace(buildHostRootRoute(serverId));
      return;
    }
    navigateToWorkspace({
      serverId,
      workspaceId: lookup.data,
      target: { kind: "terminal", terminalId },
      pin: true,
    });
  }, [online, lookup.isSuccess, lookup.isFetching, lookup.data, router, serverId, terminalId]);

  const retry = useCallback(() => {
    if (online) void lookup.refetch();
    else void getHostRuntimeStore().runProbeCycleNow(serverId);
  }, [online, lookup, serverId]);
  const goBack = useCallback(
    () => router.replace(buildHostRootRoute(serverId)),
    [router, serverId],
  );

  return (
    <div
      className="flex h-full flex-col items-center justify-center gap-4 p-6"
      data-testid="terminal-notification-target"
    >
      {lookup.isError ? (
        <Alert variant="destructive">
          <AlertTitle>{t("settings.notifications.openFailed")}</AlertTitle>
        </Alert>
      ) : (
        <Spinner />
      )}
      {!online ? <p>{t("settings.notifications.waitingForHost")}</p> : null}
      {lookup.isError || !online ? (
        <Button onClick={retry}>{t("common.actions.retry")}</Button>
      ) : null}
      <Button variant="outline" onClick={goBack}>
        {t("common.actions.back")}
      </Button>
    </div>
  );
}
