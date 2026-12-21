import { describe, expect, it } from "vitest";
import { ProviderAccountUsageSchema } from "@/protocol/messages";
import { validateWSOutboundMessage } from "@/protocol/validation/ws-outbound";
import fixtures from "./testdata/authorized-usage.json";
import { accountBalanceRows } from "./account-usage-balances";

describe("authorized usage balance presentation", () => {
  it("accepts the native fixture reports through the generated wire validator without losing balances", () => {
    const message = {
      type: "session",
      message: {
        type: "provider.usage.list.response",
        payload: {
          requestId: "fixture-usage",
          fetchedAt: "2026-12-21T00:00:00Z",
          providers: fixtures.map((fixture) => fixture.report),
        },
      },
    };
    expect(validateWSOutboundMessage(message)).toEqual({ success: true, data: message });
  });
  it("preserves zero spend, separate account credits and quota-only reports from the native fixture", () => {
    const [key, credits, quota] = fixtures.map((fixture) =>
      ProviderAccountUsageSchema.parse(fixture.report),
    );
    expect(accountBalanceRows({ report: key, locale: "en" })).toEqual([
      { id: "spend_daily:used", label: "Spent today (UTC)", quantity: "used", value: "$0.00" },
      { id: "spend_weekly:used", label: "Spent this week (UTC)", quantity: "used", value: "$1.25" },
      {
        id: "spend_monthly:used",
        label: "Spent this month (UTC)",
        quantity: "used",
        value: "$5.50",
      },
    ]);
    expect(accountBalanceRows({ report: credits, locale: "en" })).toEqual([
      { id: "credits:remaining", label: "Credits", quantity: "remaining", value: "$74.75" },
    ]);
    expect(accountBalanceRows({ report: quota, locale: "en" })).toEqual([]);
    expect(quota.windows.map((window) => window.usedPct)).toEqual([8, 19]);
    expect(key.windows).toEqual([]);
  });

  it("does not turn absent money into zero or show a failed report as current spend", () => {
    const report = ProviderAccountUsageSchema.parse({
      ...fixtures[0].report,
      balances: [{ id: "missing", label: "Credits", unit: "usd" }],
    });
    expect(accountBalanceRows({ report, locale: "zh-CN" })[0].value).toBe("—");
    expect(accountBalanceRows({ report: { ...report, status: "error" }, locale: "en" })).toEqual(
      [],
    );
  });
});
