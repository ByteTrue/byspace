import { createInstance } from "i18next";
import { describe, expect, it } from "vitest";
import { en } from "@/i18n/resources/en";
import { ProviderAccountUsageSchema } from "@/protocol/messages";
import { validateWSOutboundMessage } from "@/protocol/validation/ws-outbound";
import fixtures from "./testdata/authorized-usage.json";
import { accountUsagePresentation } from "./account-usage-presentation";

async function present(raw: unknown) {
  const i18n = createInstance();
  await i18n.init({
    lng: "en",
    resources: { en: { translation: en } },
    interpolation: { escapeValue: false },
  });
  return accountUsagePresentation(ProviderAccountUsageSchema.parse(raw), i18n.t, i18n.language);
}

describe("authorized usage balance presentation", () => {
  it("accepts the shared native fixture through the generated wire validator without losing balances", () => {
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

  it("renders zero spend, separate account credits and quota-only reports through the same presentation", async () => {
    const [key, credits, quota] = await Promise.all(
      fixtures.map((fixture) => present(fixture.report)),
    );
    expect(key.rows.map((row) => row.value)).toEqual(["Used: $0.00", "Used: $1.25", "Used: $5.50"]);
    expect(credits.rows.map((row) => row.value)).toEqual(["Remaining: $74.75"]);
    expect(quota.rows.map((row) => row.value)).toEqual(["8%", "19%"]);
    expect(ProviderAccountUsageSchema.parse(fixtures[0].report).windows).toEqual([]);
  });

  it("does not invent absent money or show failed spend as current", async () => {
    const raw = {
      ...fixtures[0].report,
      balances: [{ id: "missing", label: "Credits", unit: "usd" }],
    };
    expect((await present(raw)).rows[0].value).toBe("—");
    expect((await present({ ...raw, status: "error" })).rows).toEqual([]);
  });
});
