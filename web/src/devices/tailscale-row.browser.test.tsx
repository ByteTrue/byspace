import "@/index.css";
import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { I18nextProvider } from "react-i18next";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { i18n } from "@/i18n/i18next";
import type { TailscaleStatus } from "@/protocol/messages";

const mocks = vi.hoisted(() => ({
  getDaemonStatus: vi.fn(),
  state: {
    sessions: {
      srv_1: {
        serverInfo: {},
      },
    },
  },
}));

vi.mock("@/runtime/host-runtime", () => ({
  useHostRuntimeConnection: () => ({ getDaemonStatus: mocks.getDaemonStatus }),
  useHostRuntimeSnapshot: () => ({ connectionStatus: "online" }),
}));
vi.mock("@/stores/session-store", () => ({
  useSessionStore: (selector: (state: typeof mocks.state) => unknown) => selector(mocks.state),
}));

import { TailscaleRow } from "./tailscale-row";

const WAITING = {
  ip: "100.101.102.103",
  address: "100.101.102.103:6767",
  state: "waiting",
} satisfies TailscaleStatus;

let root: Root | undefined;

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mocks.getDaemonStatus.mockReset();
  mocks.getDaemonStatus.mockResolvedValue({
    tailscale: WAITING,
    extraListeners: [],
  });
});

afterEach(() => {
  if (root) {
    flushSync(() => root!.unmount());
    root = undefined;
  }
  document.body.replaceChildren();
});

function mountRow() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  flushSync(() =>
    root!.render(
      <QueryClientProvider client={queryClient}>
        <I18nextProvider i18n={i18n}>
          <TailscaleRow serverId="srv_1" />
        </I18nextProvider>
      </QueryClientProvider>,
    ),
  );

  return queryClient;
}

it("refreshes Tailscale status with forceRefresh while the initial poll stays fast", async () => {
  mountRow();
  await expect.element(page.getByTestId("devices-tailscale-refresh")).toBeVisible();
  await vi.waitFor(() => expect(mocks.getDaemonStatus).toHaveBeenCalled());
  expect(mocks.getDaemonStatus.mock.calls[0]?.[0]).toEqual({ includeProviders: false });

  await page.getByTestId("devices-tailscale-refresh").click();
  await vi.waitFor(() => {
    expect(mocks.getDaemonStatus).toHaveBeenCalledWith({
      includeProviders: false,
      forceRefresh: true,
    });
  });
});

it("lets a compact user select the address and retry via the textarea fallback", async () => {
  await page.viewport(390, 844);
  const status = { ...WAITING, state: "on" } satisfies TailscaleStatus;
  mocks.getDaemonStatus.mockResolvedValue({ tailscale: status, extraListeners: [] });
  const client = mountRow();
  const row = page.getByTestId("devices-tailscale-address");
  const write = vi.spyOn(navigator.clipboard, "writeText").mockRejectedValue(new Error("denied"));
  const fallback = vi.spyOn(document, "execCommand").mockReturnValue(false);
  try {
    await row.click();
    await expect.element(row).toHaveTextContent("Unable to copy");
    expect(document.body.textContent).not.toContain("Copied");
    const address = page.getByText(status.address, { exact: true });
    await address.click();
    expect(window.getSelection()?.toString()).toBe(status.address);
    fallback.mockRestore();
    let copied = "";
    document.addEventListener(
      "copy",
      () => {
        if (document.activeElement instanceof HTMLTextAreaElement) {
          copied = document.activeElement.value;
        }
      },
      { once: true },
    );
    await page.getByTestId("devices-tailscale-address-copy").click();
    await expect.element(row).toHaveTextContent("Copied");
    expect(copied).toBe(status.address);
    client.setQueryData(["tailscale-status", "srv_1"], {
      ...status,
      address: "100.101.102.104:6767",
    });
    await expect.element(row).toHaveTextContent("100.101.102.104:6767");
    expect(row.element().textContent).not.toContain("Copied");
  } finally {
    fallback.mockRestore();
    write.mockRestore();
  }
});
