import { useCallback, useMemo, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { RotateCw } from "lucide-react";
import { useTranslation } from "react-i18next";
import { SettingsDetailRow, SettingsRow, SettingsSwitch } from "@/components/settings";
import { useToast } from "@/contexts/toast-context";
import { useFetchQuery } from "@/data/query";
import * as Clipboard from "@/platform/clipboard";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";
import { Switch } from "@/ui/switch";
import { useHostRuntimeConnection, useHostRuntimeSnapshot } from "@/runtime/host-runtime";
import { useSessionStore } from "@/stores/session-store";
import { confirmDialog } from "@/utils/confirm-dialog";
import { describeTailscale } from "./tailscale-hint";
import { resolveTailscaleControlState } from "./tailscale-state";

const UPDATES_DOCS_URL = "https://github.com/ByteTrue/byspace/releases";
const TAILSCALE_DOWNLOAD_URL = "https://tailscale.com/download";
const LABEL = "Tailscale";

type HostClient = NonNullable<ReturnType<typeof useHostRuntimeConnection>>;

const noop = (): void => undefined;

export function TailscaleRow({ serverId }: { serverId: string }) {
  const { t } = useTranslation();
  const client = useHostRuntimeConnection(serverId);
  const connection = useHostRuntimeSnapshot(serverId)?.connectionStatus;
  const serverInfo = useSessionStore((state) => state.sessions[serverId]?.serverInfo);
  const updateHint = useMemo(
    () => (
      <span>
        {t("devices.tailscale.update")}{" "}
        <a
          href={UPDATES_DOCS_URL}
          target="_blank"
          rel="noreferrer"
          className="underline"
          data-testid="devices-tailscale-update-docs"
        >
          {t("devices.tailscale.updateDocs")}
        </a>
      </span>
    ),
    [t],
  );
  if (serverInfo && serverInfo.features?.tailscale !== true) {
    return (
      <SettingsSwitch
        label={LABEL}
        hint={updateHint}
        value={false}
        disabled
        onValueChange={noop}
        testID="devices-tailscale-row"
      />
    );
  }
  if (client && connection === "online" && serverInfo) {
    return <TailscaleControl serverId={serverId} client={client} />;
  }
  const lost = connection === "offline" || connection === "error" || Boolean(serverInfo);
  return (
    <SettingsSwitch
      label={LABEL}
      hint={t(lost ? "workspace.terminal.hostDisconnected" : "devices.tailscale.hint")}
      value={false}
      disabled
      onValueChange={noop}
      testID="devices-tailscale-row"
    />
  );
}

function TailscaleControl({ serverId, client }: { serverId: string; client: HostClient }) {
  const { t } = useTranslation();
  const tailscale = useTailscale(serverId, client);
  const {
    status,
    showRefresh,
    refreshing,
    refreshDisabled,
    refresh,
    showSwitch,
    value,
    switchDisabled,
    setEnabled,
    showInstallLink,
    error,
    address,
  } = tailscale;
  const installLink = useMemo(
    () => (
      <a
        href={TAILSCALE_DOWNLOAD_URL}
        target="_blank"
        rel="noreferrer"
        className="underline"
        data-testid="devices-tailscale-install"
      >
        {t("devices.tailscale.install")}
      </a>
    ),
    [t],
  );
  const hint = status ? describeTailscale(status, t) : t("devices.tailscale.hint");
  const refreshLabel = t(refreshing ? "devices.tailscale.refreshing" : "devices.tailscale.refresh");
  const refreshButton = useMemo(
    () =>
      showRefresh ? (
        <Button
          variant="outline"
          size="icon-sm"
          type="button"
          onClick={refresh}
          disabled={refreshDisabled}
          aria-label={refreshLabel}
          data-testid="devices-tailscale-refresh"
        >
          {refreshing ? <Spinner className="size-3.5" /> : <RotateCw />}
        </Button>
      ) : null,
    [refresh, refreshDisabled, refreshLabel, refreshing, showRefresh],
  );
  const switchControl = useMemo(
    () =>
      showSwitch ? (
        <Switch
          checked={value === true}
          onCheckedChange={setEnabled}
          disabled={switchDisabled}
          aria-label={LABEL}
          data-testid="devices-tailscale-switch"
        />
      ) : null,
    [setEnabled, showSwitch, switchDisabled, value],
  );
  const rowHint = useMemo(() => {
    if (!showInstallLink) return hint;
    return (
      <span className="flex flex-col gap-1">
        <span>{hint}</span>
        <span>{installLink}</span>
      </span>
    );
  }, [hint, installLink, showInstallLink]);
  const controls = useMemo(
    () =>
      refreshButton || switchControl ? (
        <div className="flex items-center gap-2">
          {refreshButton}
          {switchControl}
        </div>
      ) : null,
    [refreshButton, switchControl],
  );
  const addressRow = useMemo(
    () => (address ? <TailscaleAddress address={address} /> : null),
    [address],
  );
  return (
    <>
      <SettingsRow
        label={LABEL}
        hint={rowHint}
        error={error}
        right={controls}
        testID="devices-tailscale-row"
      />
      {addressRow}
    </>
  );
}

function TailscaleAddress({ address }: { address: string }) {
  const { t } = useTranslation();
  const toast = useToast();
  const [copied, setCopied] = useState(false);
  const copy = useCallback(() => {
    void (async () => {
      try {
        await Clipboard.writeText(address);
        setCopied(true);
        toast.show(t("common.states.copied"), { variant: "success" });
        setTimeout(() => setCopied(false), 2000);
      } catch {
        toast.error(t("common.errors.error"));
      }
    })();
  }, [address, t, toast]);
  return (
    <SettingsDetailRow
      label={address}
      hint={t("devices.tailscale.address")}
      value={copied ? t("common.states.copied") : t("common.actions.copy")}
      onPress={copy}
      testID="devices-tailscale-address"
    />
  );
}

interface TailscaleChange {
  enabled: boolean;
  confirmed: boolean;
}

function useTailscale(serverId: string, client: HostClient) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const queryKey = useMemo(() => ["tailscale-status", serverId], [serverId]);
  const fetchStatus = useCallback(
    async (forceRefresh = false) => {
      const { tailscale } = await client.getDaemonStatus({
        includeProviders: false,
        ...(forceRefresh ? { forceRefresh: true } : {}),
      });
      if (!tailscale) throw new Error("Host did not report Tailscale status");
      return tailscale;
    },
    [client],
  );
  const query = useFetchQuery({
    queryKey,
    queryFn: () => fetchStatus(),
    refetchInterval: 2_000,
    refetchOnWindowFocus: true,
    staleTimeMs: 0,
    dataShape: "value",
  });
  const change = useMutation({
    mutationFn: async ({ enabled, confirmed }: TailscaleChange) => {
      await queryClient.cancelQueries({ queryKey });
      return client.setTailscaleEnabled(enabled, confirmed);
    },
    onSuccess: (result) => queryClient.setQueryData(queryKey, result.tailscale),
  });
  const refreshMutation = useMutation({
    mutationFn: async () => {
      await queryClient.cancelQueries({ queryKey });
      return fetchStatus(true);
    },
    onSuccess: (tailscale) => queryClient.setQueryData(queryKey, tailscale),
  });
  const status = query.data;
  const control = resolveTailscaleControlState({
    status,
    statusUpdatedAt: query.dataUpdatedAt,
    statusError: query.isError,
    changePending: change.isPending,
    changePendingEnabled: change.variables?.enabled,
    changeError: change.isError,
    changeErrorEnabled: change.variables?.enabled,
    refreshPending: refreshMutation.isPending,
    refreshError: refreshMutation.isError,
    refreshSubmittedAt: refreshMutation.submittedAt,
  });
  const { mutate, reset: resetChange } = change;
  const { mutate: runRefresh, reset: resetRefresh } = refreshMutation;
  const confirmTurnOff = useCallback(
    () =>
      confirmDialog({
        title: t("devices.tailscale.confirmTitle"),
        message: t("devices.tailscale.confirmMessage"),
        confirmLabel: t("devices.tailscale.confirmAction"),
        cancelLabel: t("common.actions.cancel"),
        destructive: true,
      }),
    [t],
  );
  const turnOffConfirmed = useCallback(async () => {
    if (await confirmTurnOff()) {
      resetRefresh();
      mutate({ enabled: false, confirmed: true });
    }
  }, [confirmTurnOff, mutate, resetRefresh]);
  const disconnects = status?.disconnectsCurrentConnection === true;
  const setEnabled = useCallback(
    (enabled: boolean) => {
      if (!enabled && disconnects) {
        void turnOffConfirmed();
        return;
      }
      resetRefresh();
      mutate(
        { enabled, confirmed: false },
        {
          onSuccess: (result) => {
            if (result.confirmationRequired) void turnOffConfirmed();
          },
        },
      );
    },
    [disconnects, mutate, resetRefresh, turnOffConfirmed],
  );
  const refresh = useCallback(() => {
    resetChange();
    runRefresh();
  }, [resetChange, runRefresh]);
  return {
    status,
    value: control.value,
    showSwitch: control.showSwitch,
    switchDisabled: control.switchDisabled,
    showRefresh: control.showRefresh,
    refreshing: control.refreshing,
    refreshDisabled: control.refreshDisabled,
    showInstallLink: control.showInstallLink,
    error: control.errorKey ? t(control.errorKey) : undefined,
    setEnabled: control.switchDisabled ? noop : setEnabled,
    refresh: control.refreshDisabled ? noop : refresh,
    address: control.address,
  };
}
