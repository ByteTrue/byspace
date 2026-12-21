// @vitest-environment jsdom

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { I18nextProvider } from "react-i18next";
import { describe, expect, it } from "vitest";
import { z } from "zod";
import { i18n } from "@/i18n/i18next";
import { ProviderAccountUsageSchema } from "@/protocol/messages";
import { ProviderAccountUsage } from "./account-usage";

type AccountUsage = z.infer<typeof ProviderAccountUsageSchema>;

function renderUsage(report: AccountUsage, language = "en") {
  const client = new QueryClient();
  client.setQueryData(["host", "isolated-host", "provider-account-usage", "all"], [report]);
  client.setQueryData(["usage-visibility", "isolated-host", report.id], []);
  try {
    const markup = renderToStaticMarkup(
      <QueryClientProvider client={client}>
        <I18nextProvider i18n={i18n.cloneInstance({ lng: language })}>
          <ProviderAccountUsage serverId="isolated-host" />
        </I18nextProvider>
      </QueryClientProvider>,
    );
    const element = document.createElement("div");
    element.innerHTML = markup;
    return element;
  } finally {
    client.clear();
  }
}

function unsupported(sourceId: string): AccountUsage {
  return {
    id: `${sourceId}:`,
    sourceId,
    providerId: sourceId,
    hostId: "isolated-host",
    displayName: sourceId,
    status: "unsupported",
    refresh: "unsupported",
    planLabel: null,
    windows: [],
  };
}

describe("account usage integration boundaries", () => {
  it("explains why Copilot SDK quota is not available through the attached ACP session", () => {
    const card = renderUsage(unsupported("copilot"));
    expect(card.textContent).toContain(
      "Copilot account quota is available through its SDK, which is not attached here. ACP session tokens and cost are not account quota.",
    );
    expect(card.textContent).not.toContain("Refresh usage");
    expect(card.textContent).not.toContain("0%");
  });

  it("does not imply Cursor plan usage or balances can be read from ACP", () => {
    const card = renderUsage(unsupported("cursor"));
    expect(card.textContent).toContain(
      "No Cursor account quota reader is attached. ACP session tokens and cost do not report plan usage, balances, or billing-cycle resets.",
    );
    expect(card.textContent).not.toContain("Refresh usage");
    expect(card.textContent).not.toContain("0%");
    expect(card.textContent).not.toContain("Copilot");
  });

  it("explains both boundaries in Simplified Chinese", () => {
    expect(renderUsage(unsupported("copilot"), "zh-CN").textContent).toContain(
      "Copilot SDK 可提供账户配额，但此处未连接该 SDK。ACP 会话令牌数和费用不代表账户配额。",
    );
    expect(renderUsage(unsupported("cursor"), "zh-CN").textContent).toContain(
      "未连接 Cursor 账户配额读取器。ACP 会话令牌数和费用不提供套餐用量、余额或账期重置时间。",
    );
  });

  it("does not replace another source's unsupported or unavailable state", () => {
    const generic = renderUsage(unsupported("grok"));
    expect(generic.textContent).toContain(
      "Not supported. This usage source has no authorized adapter in BySpace.",
    );
    expect(generic.textContent).not.toContain("ACP");
    const unavailable = renderUsage({
      ...unsupported("copilot"),
      status: "unavailable",
      refresh: "observed",
    });
    expect(unavailable.textContent).toContain("No quota reported by the native provider.");
    expect(unavailable.textContent).not.toContain("which is not attached here");
  });
});
