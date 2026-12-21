import { useCallback, useMemo } from "react";
import { useTranslation } from "react-i18next";
import type { z } from "zod";
import { SettingsCard, SettingsRow, SettingsSection } from "@/components/settings";
import { Button } from "@/ui/button";
import { useFetchQuery } from "@/data/query";
import type { ProviderAccountUsageSchema } from "@/protocol/messages";
import { useHostRuntimeConnection } from "@/runtime/host-runtime";

const CODEX_WINDOW_KEYS = new Map([
  ["primary", "accountPrimary"],
  ["secondary", "accountSecondary"],
  ["individual_limit", "accountIndividual"],
]);

type AccountUsage = z.infer<typeof ProviderAccountUsageSchema>;

export function ProviderAccountUsage({
  serverId,
  provider,
}: {
  serverId: string;
  provider: string;
}) {
  const { t } = useTranslation();
  const connection = useHostRuntimeConnection(serverId);
  const queryKey = useMemo(
    () => ["host", serverId, "provider-account-usage", provider] as const,
    [provider, serverId],
  );
  const query = useFetchQuery({
    queryKey,
    queryFn: async () => {
      if (!connection) throw new Error("Host connection is unavailable");
      const result = await connection.listProviderAccountUsage();
      return result.providers.filter((item) => item.providerId === provider);
    },
    enabled: connection !== null && ["codex", "omp", "muse"].includes(provider),
    dataShape: "value",
    staleTimeMs: 0,
    retry: false,
  });
  const refetch = query.refetch;
  const handleRefresh = useCallback(() => void refetch(), [refetch]);
  const reports = query.data;
  if (!reports?.length && !query.isError) return null;
  return (
    <SettingsSection title={t("settings.providers.detail.accountUsage")}>
      {provider === "codex" ? (
        <p className="text-xs text-muted-foreground">
          {t("settings.providers.detail.accountObserved")}
        </p>
      ) : null}
      {reports?.map((report) => (
        <AccountUsageCard key={report.agentId ?? report.providerId} report={report} />
      ))}
      {query.isError ? (
        <p className="text-xs text-destructive">
          {t("settings.providers.detail.accountRefreshFailed")}
        </p>
      ) : null}
      <Button variant="outline" size="sm" onClick={handleRefresh} disabled={query.isFetching}>
        {t("settings.providers.detail.accountRefresh")}
      </Button>
    </SettingsSection>
  );
}

function AccountUsageCard({ report }: { report: AccountUsage }) {
  const { t } = useTranslation();
  const successful = report.status === "available" ? report : report.lastSuccessful;
  return (
    <SettingsCard
      data-testid={`provider-account-usage-${report.providerId}`}
      data-agent-id={report.agentId}
    >
      {report.sourceLabel ? (
        <SettingsRow label={t("settings.providers.detail.accountSource")}>
          <span className="text-sm text-muted-foreground">{report.sourceLabel}</span>
        </SettingsRow>
      ) : null}
      <SettingsRow label={t("settings.providers.detail.accountTier")}>
        <span className="text-sm text-muted-foreground">
          {successful?.planLabel ?? t("settings.providers.detail.accountUnavailable")}
        </span>
      </SettingsRow>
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
            detail.id === "credits" ? t("settings.providers.detail.accountCredits") : detail.label
          }
        >
          <span className="text-sm text-muted-foreground">{detail.value}</span>
        </SettingsRow>
      ))}
      {report.status !== "available" ? (
        <div className="px-4 pb-3 text-xs text-muted-foreground">
          {report.error ?? t("settings.providers.detail.accountUnavailable")}
          {successful ? (
            <p>
              {t("settings.providers.detail.accountLastGood", {
                time: successful.fetchedAt ?? "—",
              })}
            </p>
          ) : null}
        </div>
      ) : null}
    </SettingsCard>
  );
}
