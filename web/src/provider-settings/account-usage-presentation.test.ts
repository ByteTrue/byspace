import { createInstance } from "i18next";
import { describe, expect, it } from "vitest";
import { en } from "@/i18n/resources/en";
import { zhCN } from "@/i18n/resources/zh-CN";
import { ProviderAccountUsageSchema } from "@/protocol/messages";
import { accountUsagePresentation } from "./account-usage-presentation";

const good = {
  providerId: "work-codex",
  displayName: "Work Codex",
  status: "available",
  planLabel: "Team",
  fetchedAt: "2023-11-14T22:13:20Z",
  windows: [
    { id: "primary", label: "Primary limit", usedPct: 25 },
    { id: "limit:code_review:primary", label: "Code review · Primary limit", usedPct: 70 },
    { id: "remaining", label: "Native limit", remainingPct: 80 },
  ],
  balances: [
    { id: "credits", label: "Credits", remaining: 12.5, unit: "credits" },
    { id: "requests", label: "Requests", used: 20, limit: 80, remaining: 60, unit: "requests" },
  ],
};

async function translator(language: string) {
  const i18n = createInstance();
  await i18n.init({
    interpolation: { escapeValue: false },
    lng: language,
    resources: { en: { translation: en }, "zh-CN": { translation: zhCN } },
  });
  return { t: i18n.t, language };
}

describe("account quota presentation", () => {
  it("renders observed extra limits, balances, and retained failure together without invented values", async () => {
    const report = ProviderAccountUsageSchema.parse({
      id: "source:account",
      sourceId: "work-codex",
      hostId: "own-host",
      refresh: "observed",
      ...good,
      status: "error",
      windows: [],
      balances: [],
      error: "Native quota unavailable",
      lastSuccessful: good,
    });
    const { t, language } = await translator("en");
    const view = accountUsagePresentation(report, t, language);
    expect(view).toEqual({
      identity: "Account identity not reported",
      sourceLabel: null,
      planLabel: "Team",
      failure: "Native quota unavailable",
      staleHint: "Last successful observation: 2023-11-14T22:13:20Z",
      rows: [
        { id: "window:primary", label: "Primary limit", value: "25%", hint: null },
        {
          id: "window:limit:code_review:primary",
          label: "Code review · Primary limit",
          value: "70%",
          hint: null,
        },
        { id: "window:remaining", label: "Native limit", value: "Remaining: 80%", hint: null },
        { id: "balance:credits", label: "Credits", value: "Remaining: 12.5 credits", hint: null },
        {
          id: "balance:requests",
          label: "Requests",
          value: "Used: 20 / 80 requests · Remaining: 60 requests",
          hint: null,
        },
      ],
    });
  });

  it("localizes built-in labels for configured aliases without rewriting provider labels", async () => {
    const report = ProviderAccountUsageSchema.parse({
      id: "source:account",
      sourceId: "work-codex",
      hostId: "own-host",
      refresh: "observed",
      ...good,
    });
    const { t, language } = await translator("zh-CN");
    const view = accountUsagePresentation(report, t, language);
    expect(view.rows.map((row) => row.label)).toEqual([
      "主要限额",
      "代码审查 · 主要限额",
      "Native limit",
      "额度余额",
      "Requests",
    ]);
    expect(view.failure).toBeNull();
    expect(view.staleHint).toBeNull();
  });

  it("does not fabricate quota for missing or unsupported reports", async () => {
    const { t, language } = await translator("en");
    for (const status of ["missing", "unsupported", "not_fetched", "unavailable"] as const) {
      const report = ProviderAccountUsageSchema.parse({
        id: "source:",
        sourceId: "source",
        hostId: "own-host",
        refresh: "manual",
        providerId: "muse",
        displayName: "Muse",
        status,
        planLabel: null,
        windows: [],
      });
      const view = accountUsagePresentation(report, t, language);
      expect(view.rows).toEqual([]);
      expect(view.planLabel).toBeNull();
      expect(view.failure).not.toBeNull();
      expect(view.staleHint).toBeNull();
    }
  });

  it("formats both used and limit currency balances in the active locale", async () => {
    const report = ProviderAccountUsageSchema.parse({
      id: "source:account",
      sourceId: "work-codex",
      hostId: "own-host",
      refresh: "observed",
      providerId: "codex",
      displayName: "Codex",
      status: "available",
      planLabel: null,
      windows: [],
      balances: [
        { id: "spend", label: "Balance", unit: "usd", used: 10, limit: 25 },
        { id: "requests", label: "Requests", used: 20, limit: 80, remaining: 60, unit: "requests" },
      ],
    });
    const english = await translator("en");
    const chinese = await translator("zh-CN");
    const englishRows = accountUsagePresentation(report, english.t, english.language).rows;
    expect(englishRows[0]?.value).toBe("Used: $10.00 / $25.00");
    expect(englishRows[1]?.value).toBe("Used: 20 / 80 requests · Remaining: 60 requests");
    const chineseRows = accountUsagePresentation(report, chinese.t, chinese.language).rows;
    expect(chineseRows[0]?.value).toBe("已用：US$10.00 / US$25.00");
    expect(chineseRows[1]?.value).toBe("已用：20 / 80 次请求 · 剩余：60 次请求");
  });

  it("formats currency for the active locale instead of a fixed English locale", async () => {
    const report = ProviderAccountUsageSchema.parse({
      id: "source:account",
      sourceId: "work-codex",
      hostId: "own-host",
      refresh: "observed",
      providerId: "codex",
      displayName: "Codex",
      status: "available",
      planLabel: null,
      windows: [],
      balances: [{ id: "spend", label: "Balance", unit: "usd", remaining: 74.75 }],
    });
    const english = await translator("en");
    const chinese = await translator("zh-CN");
    expect(accountUsagePresentation(report, english.t, english.language).rows[0]?.value).toBe(
      "Remaining: $74.75",
    );
    expect(accountUsagePresentation(report, chinese.t, chinese.language).rows[0]?.value).toContain(
      "US$74.75",
    );
  });
});
