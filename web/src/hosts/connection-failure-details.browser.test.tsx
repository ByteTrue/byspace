import React from "react";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { i18n } from "@/i18n/i18next";
import type { ConnectionFailure } from "./connection-failure";

const { writeTextMock } = vi.hoisted(() => ({
  writeTextMock: vi.fn(async (_text: string) => true),
}));
vi.mock("@/platform/clipboard", () => ({ writeText: writeTextMock }));

import { ConnectionFailureDetails } from "./connection-failure-details";

const refusedFailure: ConnectionFailure = {
  kind: "refused",
  phase: "connect",
  transport: "directTcp",
  closeCode: 1006,
  closeReason: "abnormal closure",
  helloRejection: null,
  relayHealth: null,
  message: "connect ECONNREFUSED 127.0.0.1:6777",
  reason: "connect ECONNREFUSED 127.0.0.1:6777",
  lastError: "connect ECONNREFUSED 127.0.0.1:6777",
  retryable: true,
  retryAction: "retry",
};

describe("ConnectionFailureDetails", () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(async () => {
    await i18n.changeLanguage("en");
    writeTextMock.mockClear();
    container = document.createElement("div");
    document.body.appendChild(container);
    root = createRoot(container);
  });

  afterEach(() => {
    flushSync(() => root.unmount());
    container.remove();
  });

  it("renders the classified failure and copies technical details", async () => {
    const onRetry = vi.fn();
    flushSync(() =>
      root.render(
        <I18nextProvider i18n={i18n}>
          <ConnectionFailureDetails
            failure={refusedFailure}
            raw="connect ECONNREFUSED 127.0.0.1:6777"
            onRetry={onRetry}
          />
        </I18nextProvider>,
      ),
    );

    expect(container.textContent).toContain("Connection refused");
    expect(container.textContent).toContain("connect ECONNREFUSED 127.0.0.1:6777");
    expect(container.textContent).toContain("Close code: 1006");

    await page.getByTestId("connection-failure-details-copy").click();
    expect(writeTextMock).toHaveBeenCalledTimes(1);
    const copied = String(writeTextMock.mock.calls[0]?.[0]);
    expect(copied).toContain("Failure: refused");
    expect(copied).toContain("Close code: 1006");
    expect(copied).toContain("connect ECONNREFUSED 127.0.0.1:6777");

    await page.getByTestId("connection-failure-details-retry").click();
    expect(onRetry).toHaveBeenCalledTimes(1);
  });
});
