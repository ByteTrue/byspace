import { describe, expect, it } from "vitest";
import { i18n } from "@/i18n/i18next";
import { ProviderAccountUsageSchema } from "@/protocol/messages";
import { accountUsagePresentation } from "./account-usage-presentation";

function present(sourceId: string, language = "en", status = "unsupported") {
  const report = ProviderAccountUsageSchema.parse({
    id: `${sourceId}:`,
    sourceId,
    providerId: sourceId,
    hostId: "isolated-host",
    displayName: sourceId,
    status,
    refresh: "unsupported",
    planLabel: null,
    windows: [],
  });
  const clone = i18n.cloneInstance({ lng: language });
  return accountUsagePresentation(report, clone.t, language);
}

describe("account usage integration boundaries", () => {
  it("explains why Copilot SDK quota is not available through the attached ACP session", () => {
    const view = present("copilot");
    expect(view.staleHint).toBe(
      "Copilot account quota is available through its SDK, which is not attached here. ACP session tokens and cost are not account quota.",
    );
    expect(view.rows).toEqual([]);
    expect(view.planLabel).toBeNull();
  });
  it("does not infer Cursor plan usage or balances from ACP", () => {
    const view = present("cursor");
    expect(view.staleHint).toBe(
      "No Cursor account quota reader is attached. ACP session tokens and cost do not report plan usage, balances, or billing-cycle resets.",
    );
    expect(view.rows).toEqual([]);
    expect(view.planLabel).toBeNull();
  });
  it("explains both boundaries in Simplified Chinese", () => {
    expect(present("copilot", "zh-CN").staleHint).toBe(
      "Copilot SDK 可提供账户配额，但此处未连接该 SDK。ACP 会话令牌数和费用不代表账户配额。",
    );
    expect(present("cursor", "zh-CN").staleHint).toBe(
      "未连接 Cursor 账户配额读取器。ACP 会话令牌数和费用不提供套餐用量、余额或账期重置时间。",
    );
  });
  it("does not replace other sources' unsupported or unavailable states", () => {
    expect(present("grok").failure).toBe(
      "Not supported. This usage source has no authorized adapter in BySpace.",
    );
    expect(present("grok").staleHint).toBeNull();
    expect(present("copilot", "en", "unavailable").failure).toBe(
      "No quota reported by the native provider.",
    );
    expect(present("copilot", "en", "unavailable").staleHint).toBeNull();
  });
});
