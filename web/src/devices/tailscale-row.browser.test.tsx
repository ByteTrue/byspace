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
        serverInfo: {
          features: { tailscale: true },
        },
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

const WAITING: TailscaleStatus = {
  ip: "100.101.102.103",
  address: "100.101.102.103:6767",
  state: "waiting",
};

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

it("refreshes Tailscale status with forceRefresh while the initial poll stays fast", async () => {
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
