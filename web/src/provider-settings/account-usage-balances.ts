import type { z } from "zod";
import type { ProviderAccountUsageSchema } from "@/protocol/messages";

interface BalanceRow {
  id: string;
  label: string;
  quantity: "used" | "remaining" | "limit" | "unknown";
  value: string;
}

interface BalanceInput {
  report: Pick<z.infer<typeof ProviderAccountUsageSchema>, "status" | "balances">;
  locale: string;
}

export function accountBalanceRows({ report, locale }: BalanceInput): BalanceRow[] {
  if (report.status !== "available") return [];
  const rows: BalanceRow[] = [];
  for (const balance of report.balances ?? []) {
    const format = new Intl.NumberFormat(locale, {
      style: balance.unit === "usd" ? "currency" : "decimal",
      currency: "USD",
      maximumFractionDigits: balance.unit === "usd" ? 2 : 4,
    });
    const quantities = ["used", "remaining", "limit"] as const;
    let hasAmount = false;
    for (const quantity of quantities) {
      const amount = balance[quantity];
      if (amount === undefined) continue;
      hasAmount = true;
      rows.push({
        id: `${balance.id}:${quantity}`,
        label: balance.label,
        quantity,
        value: format.format(amount),
      });
    }
    if (!hasAmount) {
      rows.push({ id: balance.id, label: balance.label, quantity: "unknown", value: "—" });
    }
  }
  return rows;
}
