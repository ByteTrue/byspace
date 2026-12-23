import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { i18n } from "@/i18n/i18next";
import { encodeConnectionOffer, parseConnectionOfferFromUrl } from "@/protocol/connection-offer";
import type { DaemonPairingOffer } from "@/protocol/messages";

const mocks = vi.hoisted(() => ({
  connection: {
    getDaemonPairingOffer: vi.fn(),
    getDaemonStatus: vi.fn(),
    getAccessStatus: vi.fn(),
    createAccessInvitation: vi.fn(),
  },
  patchConfig: vi.fn(),
}));

vi.mock("@/runtime/host-runtime", () => ({
  useHostRuntimeConnection: () => mocks.connection,
  useHostRuntimeSnapshot: () => ({ connectionStatus: "online", connectionEpoch: 1 }),
}));

vi.mock("@/hooks/use-daemon-config", () => ({
  useDaemonConfig: () => ({
    config: {
      relayEndpoints: [],
      providers: {},
      metadataGeneration: { providers: [] },
      idleRuntimeCleanup: true,
    },
    patchConfig: mocks.patchConfig,
  }),
}));

vi.mock("@/stores/session-store", () => ({
  useSessionStore: (selector: (state: unknown) => unknown) =>
    selector({
      sessions: {
        srv_1: {
          serverInfo: {
            features: { daemonAccounts: true, daemonPasswordManagement: true },
            permissions: ["daemon.manage", "access.manage"],
            passwordConfigured: false,
          },
        },
      },
    }),
}));

import { PairOrInviteModal } from "./pair-or-invite-modal";

function pairingOffer(input: {
  endpointId: string;
  label: string;
  address: string;
  useTls: boolean;
}): DaemonPairingOffer {
  const url = `https://app.example/#offer=${encodeConnectionOffer({
    v: 2,
    serverId: "srv_1",
    daemonPublicKeyB64: "daemon_key",
    relay: { endpoint: input.address, useTls: input.useTls },
    label: input.label,
    hostname: "build-box",
  })}`;
  return { ...input, url, qr: null };
}

let root: Root | undefined;
let container: HTMLDivElement | undefined;
let queryClient: QueryClient | undefined;

function mount(element: React.ReactElement): void {
  container = document.createElement("div");
  document.body.append(container);
  queryClient = new QueryClient();
  root = createRoot(container);
  flushSync(() =>
    root!.render(
      <QueryClientProvider client={queryClient!}>
        <I18nextProvider i18n={i18n}>{element}</I18nextProvider>
      </QueryClientProvider>,
    ),
  );
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mocks.connection.getDaemonPairingOffer.mockReset();
  mocks.connection.getDaemonPairingOffer.mockResolvedValue({
    requestId: "offers",
    offers: [
      pairingOffer({
        endpointId: "relay_home",
        label: "Home VPS",
        address: "relay-home.example.com:443",
        useTls: true,
      }),
      pairingOffer({
        endpointId: "relay_work",
        label: "Work",
        address: "relay-work.example.com:8080",
        useTls: false,
      }),
    ],
  });
  mocks.connection.getDaemonStatus.mockReset();
  mocks.connection.getDaemonStatus.mockResolvedValue({
    listen: "127.0.0.1:6777",
    tailscale: { state: "off" },
    extraListeners: [{ address: "100.64.0.7:6777", state: "listening" }],
  });
  mocks.connection.getAccessStatus.mockReset();
  mocks.connection.getAccessStatus.mockResolvedValue({
    requestId: "access",
    policy: { mode: "protected", relayRequiresAuth: true, updatedAt: "2026-01-01T00:00:00Z" },
    currentAccount: {
      id: "owner",
      service: false,
      label: "Owner",
      avatarRevision: null,
      permissions: ["daemon.manage", "access.manage"],
    },
  });
  mocks.connection.createAccessInvitation.mockReset();
  mocks.connection.createAccessInvitation.mockResolvedValue({
    token: "byspace_inv_one",
    invitation: {
      createdAt: "2026-01-01T00:00:00.000Z",
      expiresAt: "2026-01-01T00:10:00.000Z",
    },
  });
});

afterEach(() => {
  if (root) {
    flushSync(() => root!.unmount());
    root = undefined;
  }
  container?.remove();
  container = undefined;
  queryClient?.clear();
  queryClient = undefined;
  document.body.replaceChildren();
});

it("lets the inviter choose one relay endpoint and shares one single-use link for it", async () => {
  mount(<PairOrInviteModal serverId="srv_1" visible onClose={() => {}} />);

  const home = page.getByTestId("pair-or-invite-connection-relay-relay_home");
  const work = page.getByTestId("pair-or-invite-connection-relay-relay_work");
  await expect.element(home).toHaveTextContent("Home VPS");
  await expect.element(work).toHaveTextContent("Work");
  await expect.element(page.getByTestId("pair-or-invite-connection-direct")).toBeVisible();
  await expect.element(home).toHaveAttribute("aria-pressed", "true");

  await work.click();
  await expect.element(work).toHaveAttribute("aria-pressed", "true");
  await page.getByTestId("pair-or-invite-create").click();

  const linkInput = page.getByTestId("pair-or-invite-link");
  await expect.element(linkInput).toBeVisible();
  await expect
    .poll(
      () =>
        document.querySelector<HTMLInputElement>('[data-testid="pair-or-invite-link"]')?.value ??
        "",
    )
    .toContain("#offer=");
  const input = document.querySelector<HTMLInputElement>('[data-testid="pair-or-invite-link"]');
  if (!input) throw new Error("invite link input missing");
  const link = input.value;
  const offer = parseConnectionOfferFromUrl(link);
  expect(offer?.label).toBe("Work");
  expect(offer?.relay).toEqual({ endpoint: "relay-work.example.com:8080", useTls: false });
  expect(offer?.invite).toBe("byspace_inv_one");
  expect(mocks.connection.createAccessInvitation).toHaveBeenCalledTimes(1);
  expect(mocks.connection.createAccessInvitation).toHaveBeenCalledWith({
    targetKind: "existing_account",
    targetAccountId: "owner",
    expiresInMs: 600_000,
  });
});
