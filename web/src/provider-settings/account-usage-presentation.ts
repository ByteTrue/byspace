import type { TFunction } from "i18next";
import type { z } from "zod";
import type { ProviderAccountUsageSchema, ProviderUsageBalanceSchema } from "@/protocol/messages";

type AccountUsage = z.infer<typeof ProviderAccountUsageSchema>;
type Balance = z.infer<typeof ProviderUsageBalanceSchema>;

interface UsageRow {
  id: string;
  label: string;
  value: string;
  hint: string | null;
}

interface UsagePresentation {
  identity: string;
  sourceLabel: string | null;
  planLabel: string | null;
  rows: UsageRow[];
  failure: string | null;
  staleHint: string | null;
}

const UNSUPPORTED_SOURCE_KEYS = new Map([
  ["copilot", "accountCopilotUnsupported"],
  ["cursor", "accountCursorUnsupported"],
]);

const LABELS = new Map([
  ["Primary limit", "accountPrimary"],
  ["Secondary limit", "accountSecondary"],
  ["Individual spend limit", "accountIndividual"],
  ["Code review", "accountCodeReview"],
  ["Credits", "accountCredits"],
  ["Session", "accountSession"],
  ["Weekly", "accountWeekly"],
]);

function label(text: string, t: TFunction): string {
  return text
    .split(" · ")
    .map((part) => {
      const key = LABELS.get(part);
      return key ? t(`settings.providers.detail.${key}`) : part;
    })
    .join(" · ");
}

function amount(value: number, unit: Balance["unit"], t: TFunction, locale: string): string {
  if (unit === "usd")
    return new Intl.NumberFormat(locale, { style: "currency", currency: "USD" }).format(value);
  return `${value} ${t(`settings.providers.detail.accountUnit_${unit}`)}`;
}

function usedLimitValue(
  used: number,
  limit: number,
  unit: Balance["unit"],
  t: TFunction,
  locale: string,
): string {
  const usedValue = amount(used, unit, t, locale);
  const limitValue = amount(limit, unit, t, locale);
  if (unit === "usd") return `${usedValue} / ${limitValue}`;
  // Count units apply once to the pair ("20 / 80 requests").
  const unitSuffix = ` ${t(`settings.providers.detail.accountUnit_${unit}`)}`;
  return `${usedValue.slice(0, -unitSuffix.length)} / ${limitValue}`;
}

function balanceValue(balance: Balance, t: TFunction, locale: string): string {
  const parts: string[] = [];
  if (balance.used !== undefined) {
    const value =
      balance.limit !== undefined
        ? usedLimitValue(balance.used, balance.limit, balance.unit, t, locale)
        : amount(balance.used, balance.unit, t, locale);
    parts.push(t("settings.providers.detail.accountUsed", { value }));
  } else if (balance.limit !== undefined) {
    parts.push(amount(balance.limit, balance.unit, t, locale));
  }
  if (balance.remaining !== undefined) {
    parts.push(
      t("settings.providers.detail.accountRemaining", {
        value: amount(balance.remaining, balance.unit, t, locale),
      }),
    );
  }
  return parts.join(" · ") || "—";
}

function windowRow(window: AccountUsage["windows"][number], t: TFunction): UsageRow {
  let value = "—";
  if (window.usedPct != null) value = `${Math.round(window.usedPct)}%`;
  else if (window.remainingPct != null)
    value = t("settings.providers.detail.accountRemaining", {
      value: `${Math.round(window.remainingPct)}%`,
    });
  return {
    id: `window:${window.id}`,
    label: label(window.label, t),
    value,
    hint: window.resetsAt ?? null,
  };
}

function usageFailureHint(report: AccountUsage, t: TFunction): string | null {
  if (report.status === "available") return null;
  if (report.lastSuccessful)
    return t("settings.providers.detail.accountLastGood", {
      time: report.lastSuccessful.fetchedAt ?? "—",
    });
  const key = UNSUPPORTED_SOURCE_KEYS.get(report.sourceId);
  return report.status === "unsupported" && key ? t(`settings.providers.detail.${key}`) : null;
}

export function accountUsageIdentity(report: AccountUsage, t: TFunction): string {
  return report.accountLabel ?? t("settings.providers.detail.accountIdentityUnknown");
}

export function accountUsagePresentation(
  report: AccountUsage,
  t: TFunction,
  locale: string,
): UsagePresentation {
  const successful = report.status === "available" ? report : report.lastSuccessful;
  const rows: UsageRow[] = [];
  for (const window of successful?.windows ?? []) {
    rows.push(windowRow(window, t));
  }
  for (const balance of successful?.balances ?? []) {
    rows.push({
      id: `balance:${balance.id}`,
      label: label(balance.label, t),
      value: balanceValue(balance, t, locale),
      hint: balance.resetsAt ?? null,
    });
  }
  for (const detail of successful?.details ?? []) {
    rows.push({
      id: `detail:${detail.id}`,
      label: label(detail.label, t),
      value: detail.value,
      hint: null,
    });
  }
  let failure: string | null = null;
  const staleHint = usageFailureHint(report, t);
  if (report.status !== "available") {
    failure = report.error ?? t(`settings.providers.detail.accountStatus_${report.status}`);
  }
  return {
    identity: accountUsageIdentity(report, t),
    sourceLabel: report.sourceLabel ?? null,
    planLabel: successful?.planLabel ?? null,
    rows,
    failure,
    staleHint,
  };
}
