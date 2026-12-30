import { ChartNoAxesColumn } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { AgentUsage } from "@/protocol/agent-types";
import { UsageDetails } from "@/provider-settings/usage-details";
import { Button } from "@/ui/button";

export function TurnMetrics({ usage }: { usage: AgentUsage }) {
  const { t, i18n } = useTranslation();
  const rows = [];
  for (const key of ["inputTokens", "cachedInputTokens", "outputTokens", "totalCostUsd"] as const) {
    const value = usage[key];
    if (value === undefined || !Number.isFinite(value) || value < 0) continue;
    const display =
      key === "totalCostUsd"
        ? value.toLocaleString(i18n.language, {
            style: "currency",
            currency: "USD",
            maximumFractionDigits: 6,
          })
        : value.toLocaleString(i18n.language);
    rows.push(
      <div key={key} className="flex justify-between gap-5">
        <dt className="text-muted-foreground">{t(`usage.${key}`)}</dt>
        <dd>{display}</dd>
      </div>,
    );
  }
  if (!rows.length) return null;
  const title = t("usage.turn");
  const trigger = (
    <Button
      variant="ghost"
      size="icon-sm"
      aria-label={title}
      data-testid="turn-metrics-trigger"
      className="text-muted-foreground max-md:size-9"
    >
      <ChartNoAxesColumn />
    </Button>
  );
  return (
    <UsageDetails title={title}>
      {trigger}
      <dl className="space-y-1">{rows}</dl>
    </UsageDetails>
  );
}
