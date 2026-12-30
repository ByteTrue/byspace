import { useCallback, useEffect, useMemo, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { ArrowUpToLine, CircleAlert, RotateCw } from "lucide-react";
import { useFetchQuery } from "@/data/query";
import type {
  DaemonUpdateCheckAndInstallResponse,
  DaemonUpdateProgressPhase,
  DaemonUpdateRefusal,
  DaemonUpdateState,
  SessionOutboundMessage,
} from "@/protocol/messages";
import { Alert, AlertDescription, AlertTitle } from "@/ui/alert";
import { Button } from "@/ui/button";
import { Item, ItemContent, ItemDescription, ItemGroup, ItemTitle } from "@/ui/item";

/** The daemon calls this card makes. `DaemonConnection` is the production adapter. */
export interface DaemonUpdateConnection {
  getDaemonUpdateState(): Promise<DaemonUpdateState>;
  checkAndInstallDaemonUpdate(
    requestId: string,
  ): Promise<DaemonUpdateCheckAndInstallResponse["payload"]>;
  restartServer(reason: string): Promise<unknown>;
  on<TType extends SessionOutboundMessage["type"]>(
    type: TType,
    handler: (message: Extract<SessionOutboundMessage, { type: TType }>) => void,
  ): () => void;
}

interface DaemonUpdateCardProps {
  serverId: string;
  connection: DaemonUpdateConnection | null;
  isConnected: boolean;
}

type UpdateAction =
  | { status: "idle" }
  | {
      status: "checking";
      requestId: string;
      phase: DaemonUpdateProgressPhase;
      downloadedBytes: number;
      totalBytes: number;
    }
  | { status: "restarting" }
  | { status: "detached"; title: string; message: string }
  | { status: "failed"; title: string; message: string };

const PHASE_LABEL_KEYS: Record<DaemonUpdateProgressPhase, string> = {
  checking: "settings.host.daemon.update.phaseChecking",
  downloading: "settings.host.daemon.update.phaseDownloading",
  installing: "settings.host.daemon.update.phaseInstalling",
  complete: "settings.host.daemon.update.phaseComplete",
};

// "not_newer" only means the daemon is already current, which the card's own description says.
const REFUSAL_MESSAGE_KEYS: Record<Exclude<DaemonUpdateRefusal, "not_newer">, string> = {
  not_a_release_build: "settings.host.daemon.update.refusalNotReleaseBuild",
  checksum_missing: "settings.host.daemon.update.refusalChecksumMissing",
  already_updating: "settings.host.daemon.update.refusalAlreadyUpdating",
};

// An attached request receives events. After detachment, the snapshot
// supplies both the progress label and the lock on the action buttons.
function updateActivity(
  action: UpdateAction,
  state: DaemonUpdateState | null,
  fetching: boolean,
  connected: boolean,
) {
  const snapshot = state && state.phase !== "idle" ? { ...state, phase: state.phase } : null;
  const progress = action.status === "checking" ? action : snapshot;
  const reconciling = action.status === "detached" && (fetching || !connected);
  const isBusy = Boolean(progress) || reconciling || action.status === "restarting";
  return { progress, reconciling, isBusy };
}

// The button's label while a check runs: the phase the daemon reported, with how much of the
// download has arrived once there is a total to show.
function checkingLabel(
  t: TFunction,
  action: Pick<
    Extract<UpdateAction, { status: "checking" }>,
    "phase" | "downloadedBytes" | "totalBytes"
  >,
): string {
  if (action.phase === "downloading" && action.totalBytes > 0) {
    const percent = Math.min(100, Math.floor((action.downloadedBytes * 100) / action.totalBytes));
    return t("settings.host.daemon.update.phaseDownloadingProgress", { percent });
  }
  return t(PHASE_LABEL_KEYS[action.phase]);
}

function describeUpdateState(
  t: TFunction,
  state: DaemonUpdateState | null,
  isConnected: boolean,
): string {
  if (!isConnected) {
    return t("settings.host.daemon.update.offline");
  }
  if (!state) {
    return t("settings.host.daemon.update.loading");
  }
  if (state.pendingRestart) {
    // A restart with nothing installed is a configuration change a reload scheduled.
    return state.installedVersion
      ? t("settings.host.daemon.update.pendingRestart", { version: state.installedVersion })
      : t("settings.host.daemon.update.pendingRestartConfig");
  }
  if (state.updateAvailable) {
    return t("settings.host.daemon.update.available", { version: state.latestVersion ?? "" });
  }
  return t("settings.host.daemon.update.upToDate");
}

// The failure a door has to keep on screen: the ask this card made, or whatever the daemon last
// failed at when nobody on this card asked.
function resolveFailure(
  t: TFunction,
  action: UpdateAction,
  state: DaemonUpdateState | null,
): { title: string; message: string } | null {
  if (
    action.status === "failed" ||
    (action.status === "detached" && !state?.pendingRestart && !state?.error)
  ) {
    return { title: action.title, message: action.message };
  }
  if (state?.error) {
    return {
      title: t("settings.host.daemon.update.requestFailedTitle"),
      message: t("settings.host.daemon.update.requestFailedMessage", { error: state.error }),
    };
  }
  return null;
}

/**
 * One update card per Host: it triggers that Host's daemon and renders the state the daemon
 * returns. It holds no update logic of its own — installing, verifying and the pending-restart
 * state all live in the daemon, and whether a check installs is the daemon's auto-download
 * preference, which this card never reads.
 */
export function DaemonUpdateCard({ serverId, connection, isConnected }: DaemonUpdateCardProps) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const [action, setAction] = useState<UpdateAction>({ status: "idle" });
  const queryKey = useMemo(() => ["daemon-update-state", serverId] as const, [serverId]);

  const stateQuery = useFetchQuery({
    queryKey,
    dataShape: "value",
    staleTimeMs: 0,
    // A reconnect or a second card can join an install via snapshots alone.
    refetchInterval: (query) => {
      const state = query.state.data;
      return state && state.phase !== "idle" ? 1000 : false;
    },
    enabled: Boolean(connection && isConnected),
    queryFn: async () => {
      if (!connection) {
        throw new Error(t("settings.host.daemon.update.offline"));
      }
      return connection.getDaemonUpdateState();
    },
  });
  const state = stateQuery.data ?? null;
  const { refetch } = stateQuery;

  const checkingRequestId = action.status === "checking" ? action.requestId : null;
  useEffect(() => {
    if (!connection || !checkingRequestId) {
      return;
    }
    return connection.on("daemon.update.progress", (message) => {
      if (message.payload.requestId !== checkingRequestId) {
        return;
      }
      setAction((current) =>
        current.status === "checking" && current.requestId === checkingRequestId
          ? {
              ...current,
              phase: message.payload.phase,
              downloadedBytes: message.payload.downloadedBytes,
              totalBytes: message.payload.totalBytes,
            }
          : current,
      );
    });
  }, [connection, checkingRequestId]);

  const handleCheck = useCallback(async () => {
    if (!connection) {
      return;
    }
    const requestId = `settings_daemon_update_${serverId}_${Date.now()}`;
    setAction({
      status: "checking",
      requestId,
      phase: "checking",
      downloadedBytes: 0,
      totalBytes: 0,
    });
    try {
      const result = await connection.checkAndInstallDaemonUpdate(requestId);
      queryClient.setQueryData(queryKey, result.state);
      const refusal = result.refusal;
      // Nothing failed when the daemon installed nothing without refusing or erroring: with its
      // auto-download preference off it reports the newer release and installs nothing, and the
      // snapshot says that.
      if (
        result.installed ||
        (refusal === "already_updating" && result.state.phase !== "idle") ||
        refusal === "not_newer" ||
        (!refusal && !result.state.error)
      ) {
        setAction({ status: "idle" });
        return;
      }
      setAction({
        status: "failed",
        title: t("settings.host.daemon.update.requestFailedTitle"),
        message: refusal
          ? t(REFUSAL_MESSAGE_KEYS[refusal])
          : t("settings.host.daemon.update.requestFailedMessage", {
              error: result.state.error ?? "",
            }),
      });
    } catch (error) {
      // The response may have been lost after admission. Never replay the install.
      void refetch();
      setAction({
        status: "detached",
        title: t("settings.host.daemon.update.requestFailedTitle"),
        message: t("settings.host.daemon.update.requestFailedMessage", {
          error: error instanceof Error ? error.message : String(error),
        }),
      });
    }
  }, [connection, queryClient, queryKey, refetch, serverId, t]);

  const handleRestart = useCallback(async () => {
    if (!connection) {
      return;
    }
    setAction({ status: "restarting" });
    try {
      await connection.restartServer(`settings_daemon_restart_${serverId}`);
      // The daemon goes away and comes back; the state query refetches once it reconnects.
      setAction({ status: "idle" });
    } catch {
      setAction({
        status: "failed",
        title: t("settings.host.daemon.restart.requestFailedTitle"),
        message: t("settings.host.daemon.restart.requestFailedMessage"),
      });
    }
  }, [connection, serverId, t]);

  const { progress, reconciling, isBusy } = updateActivity(
    action,
    state,
    stateQuery.isFetching,
    isConnected,
  );
  const description = stateQuery.isError
    ? t("settings.host.daemon.update.stateFailedMessage", { error: stateQuery.error.message })
    : describeUpdateState(t, state, isConnected);
  const failure = progress || reconciling ? null : resolveFailure(t, action, state);

  return (
    <ItemGroup data-testid="host-page-update-card">
      <Item variant="outline">
        <ItemContent>
          <ItemTitle>{t("settings.host.daemon.update.title")}</ItemTitle>
          <ItemDescription>{description}</ItemDescription>
        </ItemContent>
        <div className="flex flex-row items-center gap-2">
          <span className="text-xs text-muted-foreground" data-testid="host-page-update-version">
            {state?.currentVersion ?? ""}
          </span>
          {state?.pendingRestart ? (
            <Button
              variant="outline"
              size="sm"
              onClick={handleRestart}
              data-testid="host-page-update-restart-button"
              disabled={isBusy || !isConnected}
            >
              <RotateCw aria-hidden="true" />
              {action.status === "restarting"
                ? t("settings.host.daemon.update.restarting")
                : t("settings.host.daemon.update.restartNow")}
            </Button>
          ) : null}
          <Button
            variant="outline"
            size="sm"
            onClick={handleCheck}
            data-testid="host-page-update-button"
            disabled={isBusy || !connection || !isConnected}
          >
            <ArrowUpToLine aria-hidden="true" />
            {progress ? checkingLabel(t, progress) : t("settings.host.daemon.update.check")}
          </Button>
        </div>
      </Item>
      {failure ? (
        <div className="mx-4 mb-4">
          <Alert variant="destructive" data-testid="host-page-update-error">
            <CircleAlert />
            <AlertTitle>{failure.title}</AlertTitle>
            <AlertDescription>{failure.message}</AlertDescription>
          </Alert>
        </div>
      ) : null}
    </ItemGroup>
  );
}
