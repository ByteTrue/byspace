import { useCallback, useMemo } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { z } from "zod";
import { SettingsCard, SettingsRow, SettingsSection, SettingsSwitch } from "@/components/settings";
import { Button } from "@/ui/button";
import { Spinner } from "@/ui/spinner";
import { useFetchQuery } from "@/data/query";
import type { ProviderAccountUsageSchema } from "@/protocol/messages";
import { useHostRuntimeConnection } from "@/runtime/host-runtime";
import localStorageAsync from "@/platform/local-storage-async";
import { readValidatedJson } from "@/storage/validated-storage";
import { refreshAccountUsage } from "./account-usage-refresh";

const CODEX_WINDOW_KEYS = new Map([
  ["primary", "accountPrimary"],
  ["secondary", "accountSecondary"],
  ["individual_limit", "accountIndividual"],
]);
const UNSUPPORTED_SOURCE_KEYS = new Map([
  ["copilot", "accountCopilotUnsupported"],
  ["cursor", "accountCursorUnsupported"],
]);
const hiddenSchema = z.array(z.string());
type AccountUsage = z.infer<typeof ProviderAccountUsageSchema>;

interface UsageProps {
  serverId: string;
  provider?: string;
}

export function ProviderAccountUsage({ serverId, provider }: UsageProps) {
  const { t } = useTranslation();
  const connection = useHostRuntimeConnection(serverId);
  const queryKey = useMemo(
    () => ["host", serverId, "provider-account-usage", provider ?? "all"] as const,
    [provider, serverId],
  );
  const query = useFetchQuery({
    queryKey,
    queryFn: async ({ signal }) => {
      if (!connection) throw new Error("Host connection is unavailable");
      const result = await connection.listProviderAccountUsage({ sourceId: provider });
      signal.throwIfAborted();
      return result.providers;
    },
    enabled: connection !== null,
    dataShape: "value",
    staleTimeMs: 0,
    retry: false,
  });
  const refetch = query.refetch;
  const retry = useCallback(() => void refetch(), [refetch]);
  const groups = new Map<string, AccountUsage[]>();
  for (const report of query.data ?? []) {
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
  const source = reports[0];
  const refresh = useMutation({
    mutationFn: async () => {
      if (!connection) throw new Error("Host connection is unavailable");
      return refreshAccountUsage({ queryClient, connection, serverId, sourceId: source.sourceId });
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
  const visibility = useFetchQuery({
    queryKey: visibilityKey,
    queryFn: async () =>
      (await readValidatedJson(localStorageAsync, storageKey, hiddenSchema)) ?? [],
    dataShape: "value",
    staleTimeMs: 60_000,
  });
  const setVisibility = useMutation({
    mutationFn: async (visible: boolean) => {
      const hidden = visible ? [] : [report.id];
      await localStorageAsync.setItem(storageKey, JSON.stringify(hidden));
      return hidden;
    },
    onSuccess: (hidden) => queryClient.setQueryData(visibilityKey, hidden),
  });
  const toggle = useCallback((value: boolean) => setVisibility.mutate(value), [setVisibility]);
  const visible = !visibility.data?.includes(report.id);
  const successful = report.status === "available" ? report : report.lastSuccessful;
  const identity = report.accountLabel ?? t("settings.providers.detail.accountIdentityUnknown");
  const unsupportedKey = UNSUPPORTED_SOURCE_KEYS.get(report.sourceId);
  const unsupportedHint =
    report.status === "unsupported" && unsupportedKey ? (
      <span>{t(`settings.providers.detail.${unsupportedKey}`)}</span>
    ) : undefined;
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
        {visible ? (
          <>
            {report.sourceLabel ? (
              <SettingsRow label={t("settings.providers.detail.accountSource")}>
                <span className="text-sm text-muted-foreground">{report.sourceLabel}</span>
              </SettingsRow>
            ) : null}
            {successful ? (
              <SettingsRow label={t("settings.providers.detail.accountTier")}>
                <span className="text-sm text-muted-foreground">{successful.planLabel ?? "—"}</span>
              </SettingsRow>
            ) : null}
            {successful?.windows.map((window) => {
              const slot = window.id.split(":").at(-1);
              const labelKey = CODEX_WINDOW_KEYS.get(slot ?? "");
              const scope = window.label.includes(" · ")
                ? window.label.slice(0, window.label.lastIndexOf(" · ") + 3)
                : "";
              const label =
                report.providerId === "codex" && labelKey
                  ? scope + t(`settings.providers.detail.${labelKey}`)
                  : window.label;
              return (
                <SettingsRow key={window.id} label={label} hint={window.resetsAt ?? undefined}>
                  <span className="text-sm text-muted-foreground">
                    {window.usedPct == null ? "—" : `${Math.round(window.usedPct)}%`}
                  </span>
                </SettingsRow>
              );
            })}
            {successful?.details?.map((detail) => (
              <SettingsRow
                key={detail.id}
                label={
                  detail.id === "credits"
                    ? t("settings.providers.detail.accountCredits")
                    : detail.label
                }
              >
                <span className="text-sm text-muted-foreground">{detail.value}</span>
              </SettingsRow>
            ))}
            {report.status !== "available" ? (
              <SettingsRow
                label={
                  report.error ?? t(`settings.providers.detail.accountStatus_${report.status}`)
                }
                hint={
                  successful
                    ? t("settings.providers.detail.accountLastGood", {
                        time: successful.fetchedAt ?? "—",
                      })
                    : unsupportedHint
                }
              />
            ) : null}
          </>
        ) : null}
      </SettingsCard>
    </div>
  );
}
