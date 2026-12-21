import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import { SettingsCard, SettingsRow, SettingsSection } from "@/components/settings";
import { useFetchQuery } from "@/data/query";
import { useHostRuntimeConnection } from "@/runtime/host-runtime";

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
      return result.providers.find((item) => item.providerId === provider) ?? null;
    },
    enabled: connection !== null && (provider === "omp" || provider === "muse"),
    dataShape: "value",
    staleTimeMs: 0,
    retry: false,
  });
  const report = query.data;
  if (!report) return null;
  const successful =
    report.status === "available" ? report : (report.lastSuccessful as typeof report | undefined);
  return (
    <SettingsSection title={t("settings.providers.detail.accountUsage")}>
      <SettingsCard data-testid={`provider-account-usage-${provider}`}>
        <SettingsRow label={t("settings.providers.detail.accountTier")}>
          <span className="text-sm text-muted-foreground">
            {successful?.planLabel ?? t("settings.providers.detail.accountUnavailable")}
          </span>
        </SettingsRow>
        {successful?.windows.map((window) => (
          <SettingsRow key={window.id} label={window.label} hint={window.resetsAt ?? undefined}>
            <span className="text-sm text-muted-foreground">
              {window.usedPct == null ? "—" : `${Math.round(window.usedPct)}%`}
            </span>
          </SettingsRow>
        ))}
        {report.status !== "available" ? (
          <div className="px-4 pb-3 text-xs text-destructive">
            {report.error ?? t("settings.providers.detail.accountUnavailable")}
          </div>
        ) : null}
      </SettingsCard>
    </SettingsSection>
  );
}
