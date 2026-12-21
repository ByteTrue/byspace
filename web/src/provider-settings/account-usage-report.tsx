import { useTranslation } from "react-i18next";
import type { z } from "zod";
import { SettingsRow } from "@/components/settings";
import type { ProviderAccountUsageSchema } from "@/protocol/messages";
import { accountBalanceRows } from "./account-usage-balances";

const CODEX_WINDOW_KEYS = new Map([
  ["primary", "accountPrimary"],
  ["secondary", "accountSecondary"],
  ["individual_limit", "accountIndividual"],
]);

interface ReportProps {
  report: z.infer<typeof ProviderAccountUsageSchema>;
}

export function AccountUsageReport({ report }: ReportProps) {
  const { t, i18n } = useTranslation();
  const successful = report.status === "available" ? report : report.lastSuccessful;
  const balances = successful
    ? accountBalanceRows({ report: successful, locale: i18n.language })
    : [];
  return (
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
      {balances.map((balance) => (
        <SettingsRow
          key={balance.id}
          label={balance.label}
          hint={t(`settings.providers.detail.accountBalance_${balance.quantity}`)}
        >
          <span className="text-sm text-muted-foreground">{balance.value}</span>
        </SettingsRow>
      ))}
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
        <SettingsRow
          label={report.error ?? t(`settings.providers.detail.accountStatus_${report.status}`)}
          hint={
            successful
              ? t("settings.providers.detail.accountLastGood", {
                  time: successful.fetchedAt ?? "—",
                })
              : undefined
          }
        />
      ) : null}
    </>
  );
}
