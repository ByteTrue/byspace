import { useCallback, useMemo } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { z } from "zod";
import { SettingsCard, SettingsRow, SettingsSection, SettingsSwitch } from "@/components/settings";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";
import { useFetchQuery } from "@/data/query";
import type { ProviderAccountUsageSchema } from "@/protocol/messages";
import {
  useHostRuntimeConnection,
  useHostRuntimeIsConnected,
  useHostRuntimeConnectionEpoch,
} from "@/runtime/host-runtime";
import localStorageAsync from "@/platform/local-storage-async";
import { readValidatedJson } from "@/storage/validated-storage";
import { AccountUsageReport } from "./account-usage-report";
import { scopedUsageReports, refreshAccountUsage } from "./account-usage-refresh";
import { accountUsageIdentity } from "./account-usage-presentation";

const hiddenSchema = z.array(z.string());
type AccountUsage = z.infer<typeof ProviderAccountUsageSchema>;

export class ProviderAccountUsageError extends Error {
  constructor(
    readonly operation: "list" | "refresh",
    readonly serverId: string,
    readonly reason: "host-disconnected",
    message: string,
    cause?: unknown,
  ) {
    super(message, { cause });
    this.name = "ProviderAccountUsageError";
  }
}

interface UsageProps {
  serverId: string;
  provider?: string;
}

export function useAccountReports(serverId: string, provider?: string) {
  const connected = useHostRuntimeIsConnected(serverId);
  const epoch = useHostRuntimeConnectionEpoch(serverId);
  const connection = useHostRuntimeConnection(serverId);
  const queryKey = useMemo(
    () => ["host", serverId, "provider-account-usage", epoch, provider ?? null] as const,
    [provider, serverId, epoch],
  );
  const query = useFetchQuery({
    queryKey,
    queryFn: async ({ signal }) => {
      if (!connection)
        throw new ProviderAccountUsageError(
          "list",
          serverId,
          "host-disconnected",
          "Host connection is unavailable",
        );
      const result = await connection.listProviderAccountUsage({ sourceId: provider });
      signal.throwIfAborted();
      return scopedUsageReports(result, serverId);
    },
    enabled: connected && connection !== null,
    dataShape: "value",
    staleTimeMs: 0,
    retry: false,
  });
  return {
    query,
    connected,
    reports: connected && connection && query.isSuccess ? query.data : [],
  };
}

export function visibilityOptions(serverId: string, id: string) {
  const storageKey = `@byspace:usage-hidden:${serverId}:${id}`;
  return {
    queryKey: ["usage-visibility", serverId, id],
    queryFn: async () =>
      (await readValidatedJson(localStorageAsync, storageKey, hiddenSchema)) ?? [],
    dataShape: "value" as const,
    staleTimeMs: 60_000,
  };
}

export function ProviderAccountUsage({ serverId, provider }: UsageProps) {
  const { t } = useTranslation();
  const { query, reports: allReports } = useAccountReports(serverId, provider);
  const refetch = query.refetch;
  const retry = useCallback(() => void refetch(), [refetch]);
  const groups = new Map<string, AccountUsage[]>();
  for (const report of allReports) {
    const group = groups.get(report.sourceId) ?? [];
    group.push(report);
    groups.set(report.sourceId, group);
  }
  return (
    <SettingsSection
      title={t("settings.providers.detail.accountUsage")}
      info={t("settings.providers.detail.accountSourcesHint")}
    >
      <SettingsCard>
        <SettingsRow label={t("settings.providers.detail.accountHost")}>
          <span className="text-sm text-muted-foreground">{serverId}</span>
        </SettingsRow>
      </SettingsCard>
      {query.isPending ? <Spinner /> : null}
      {query.isError ? (
        <SettingsCard>
          <SettingsRow label={t("settings.providers.detail.accountRefreshFailed")}>
            <Button variant="outline" size="sm" onClick={retry}>
              {t("settings.providers.detail.accountRefresh")}
            </Button>
          </SettingsRow>
        </SettingsCard>
      ) : null}
      {[...groups].map(([sourceId, reports]) => (
        <UsageSource key={`${serverId}:${sourceId}`} serverId={serverId} reports={reports} />
      ))}
    </SettingsSection>
  );
}

function UsageSource({ serverId, reports }: { serverId: string; reports: AccountUsage[] }) {
  const { t } = useTranslation();
  const connection = useHostRuntimeConnection(serverId);
  const queryClient = useQueryClient();
  const epoch = useHostRuntimeConnectionEpoch(serverId);
  const source = reports[0];
  const refresh = useMutation({
    mutationFn: async () => {
      if (!connection)
        throw new ProviderAccountUsageError(
          "refresh",
          serverId,
          "host-disconnected",
          "Host connection is unavailable",
        );
      return refreshAccountUsage({
        queryClient,
        connection,
        serverId,
        epoch,
        sourceId: source.sourceId,
      });
    },
  });
  const mutate = refresh.mutate;
  const refreshSource = useCallback(() => mutate(), [mutate]);
  const canRefresh = source.refresh !== "unsupported" && source.status !== "missing";
  return (
    <div className="flex flex-col gap-2" data-testid={`usage-source-${source.sourceId}`}>
      <SettingsCard>
        <SettingsRow
          label={source.displayName}
          hint={
            source.refresh === "observed"
              ? t("settings.providers.detail.accountObserved")
              : undefined
          }
        >
          {canRefresh ? (
            <Button
              variant="outline"
              size="sm"
              onClick={refreshSource}
              disabled={refresh.isPending}
            >
              {refresh.isPending ? <Spinner data-icon="inline-start" /> : null}
              {t("settings.providers.detail.accountRefresh")}
            </Button>
          ) : null}
        </SettingsRow>
        {refresh.isError ? (
          <SettingsRow
            label={t("settings.providers.detail.accountRefreshFailed")}
            hint={refresh.error.message}
          />
        ) : null}
      </SettingsCard>
      {reports.map((report) => (
        <AccountUsageCard key={report.id} report={report} serverId={serverId} />
      ))}
    </div>
  );
}

function AccountUsageCard({ report, serverId }: { report: AccountUsage; serverId: string }) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const visibilityKey = ["usage-visibility", serverId, report.id];
  const storageKey = `@byspace:usage-hidden:${serverId}:${report.id}`;
  const visibility = useFetchQuery(visibilityOptions(serverId, report.id));
  const setVisibility = useMutation({
    mutationFn: async (visible: boolean) => {
      const hidden = visible ? [] : [report.id];
      await localStorageAsync.setItem(storageKey, JSON.stringify(hidden));
      return hidden;
    },
    onSuccess: (hidden) => queryClient.setQueryData(visibilityKey, hidden),
  });
  const toggle = useCallback((value: boolean) => setVisibility.mutate(value), [setVisibility]);
  const visible = visibility.isSuccess && !visibility.data.includes(report.id);
  const identity = accountUsageIdentity(report, t);
  return (
    <div
      data-testid={`provider-account-usage-${report.providerId}`}
      data-agent-id={report.agentId}
      data-account-id={report.accountId}
    >
      <SettingsCard>
        <SettingsSwitch
          label={t("settings.providers.detail.accountShow")}
          hint={identity}
          value={visible}
          onValueChange={toggle}
          disabled={visibility.isPending || setVisibility.isPending}
        />
        {setVisibility.isError || visibility.isError ? (
          <SettingsRow label={t("settings.providers.detail.accountVisibilityFailed")} />
        ) : null}
        {visible ? <AccountUsageReport report={report} /> : null}
      </SettingsCard>
    </div>
  );
}
