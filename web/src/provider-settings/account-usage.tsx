import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { SettingsCard, SettingsRow, SettingsSection } from "@/components/settings";
import { useHostRuntimeConnection } from "@/runtime/host-runtime";
import type { BySpaceProviderUsageResult } from "@/daemon";

export function ProviderAccountUsage({ serverId, provider }: { serverId: string; provider: string }) {
  const { t } = useTranslation();
  const connection = useHostRuntimeConnection(serverId);
  const [report, setReport] = useState<BySpaceProviderUsageResult["providers"][number] | null>(null);
  useEffect(() => {
    let cancelled = false;
    if (!connection || (provider !== "omp" && provider !== "muse")) return;
    void connection.listProviderAccountUsage().then((result) => {
      if (!cancelled) setReport(result.providers.find((item) => item.providerId === provider) ?? null);
    });
    return () => { cancelled = true; };
  }, [connection, provider]);
  if (!report) return null;
  const successful = report.status === "available" ? report : report.lastSuccessful as typeof report | undefined;
  return (
    <SettingsSection title={t("settings.providers.detail.accountUsage")}>
      <SettingsCard data-testid={`provider-account-usage-${provider}`}>
        <SettingsRow label={t("settings.providers.detail.accountTier")}><span className="text-sm text-muted-foreground">{successful?.planLabel ?? t("settings.providers.detail.accountUnavailable")}</span></SettingsRow>
        {successful?.windows.map((window) => (
          <SettingsRow key={window.id} label={window.label} hint={window.resetsAt ?? undefined}><span className="text-sm text-muted-foreground">{window.usedPct == null ? "—" : `${Math.round(window.usedPct)}%`}</span></SettingsRow>
        ))}
        {report.status !== "available" ? <div className="px-4 pb-3 text-xs text-destructive">{report.error ?? t("settings.providers.detail.accountUnavailable")}</div> : null}
      </SettingsCard>
    </SettingsSection>
  );
}
