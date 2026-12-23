import { useTranslation } from "react-i18next";
import type { z } from "zod";
import { SettingsRow } from "@/components/settings";
import type { ProviderAccountUsageSchema } from "@/protocol/messages";
import { accountUsagePresentation } from "./account-usage-presentation";

interface ReportProps {
  report: z.infer<typeof ProviderAccountUsageSchema>;
}

export function AccountUsageReport({ report }: ReportProps) {
  const { t, i18n } = useTranslation();
  const view = accountUsagePresentation(report, t, i18n.language);
  return (
    <>
      {view.sourceLabel ? (
        <SettingsRow label={t("settings.providers.detail.accountSource")}>
          <span className="text-sm text-muted-foreground">{view.sourceLabel}</span>
        </SettingsRow>
      ) : null}
      {view.planLabel ? (
        <SettingsRow label={t("settings.providers.detail.accountTier")}>
          <span className="text-sm text-muted-foreground">{view.planLabel}</span>
        </SettingsRow>
      ) : null}
      {view.rows.map((row) => (
        <SettingsRow key={row.id} label={row.label} hint={row.hint ?? undefined}>
          <span className="text-sm text-muted-foreground">{row.value}</span>
        </SettingsRow>
      ))}
      {view.failure ? (
        <SettingsRow label={view.failure} hint={view.staleHint ?? undefined} />
      ) : null}
    </>
  );
}
