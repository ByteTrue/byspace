import { flushSync } from "react-dom";
import { createRoot, type Root } from "react-dom/client";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { i18n } from "@/i18n/i18next";
import { DaemonConnectionTestError } from "@/utils/test-daemon-connection";

const mocks = vi.hoisted(() => ({
  hosts: [] as Array<{ serverId: string; label: string }>,
  probeAndUpsertConnection: vi.fn(),
  probeAndUpsertDirectConnection: vi.fn(),
  upsertRelayConnection: vi.fn(),
  upsertConnectionFromOfferUrl: vi.fn(),
  confirmHostLink: vi.fn(async () => true),
  parsePairingOfferUrl: vi.fn(),
  pairWithOfferUrl: vi.fn(),
}));

vi.mock("@/runtime/host-runtime", () => ({
  useHosts: () => mocks.hosts,
  useHostMutations: () => ({
    probeAndUpsertConnection: mocks.probeAndUpsertConnection,
    probeAndUpsertDirectConnection: mocks.probeAndUpsertDirectConnection,
    upsertRelayConnection: mocks.upsertRelayConnection,
    upsertConnectionFromOfferUrl: mocks.upsertConnectionFromOfferUrl,
    confirmHostLink: mocks.confirmHostLink,
  }),
}));

vi.mock("@/app/theme-object", async () => {
  const { darkTheme } = await import("@/styles/theme");
  return { useThemeObject: () => darkTheme };
});

vi.mock("@/utils/pair-offer", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/utils/pair-offer")>();
  return {
    ...actual,
    parsePairingOfferUrl: mocks.parsePairingOfferUrl,
    pairWithOfferUrl: mocks.pairWithOfferUrl,
  };
});

import { AddHostModal } from "./add-host-modal";
import { PairLinkModal } from "./pair-link-modal";
import { RemoteSshAddHostModal } from "./remote-ssh-add-host-modal";

function helloRejectionError(reason: string, accepts: string[], message?: string) {
  return new DaemonConnectionTestError("Connection refused", {
    reason,
    lastError: null,
    helloRejection: { reason, accepts, ...(message ? { message } : {}) },
  });
}

let root: Root | undefined;
let container: HTMLDivElement | undefined;

function mount(element: React.ReactElement): void {
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  flushSync(() => root!.render(<I18nextProvider i18n={i18n}>{element}</I18nextProvider>));
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mocks.hosts.length = 0;
  mocks.probeAndUpsertConnection.mockReset();
  mocks.probeAndUpsertDirectConnection.mockReset();
  mocks.upsertRelayConnection.mockReset();
  mocks.upsertConnectionFromOfferUrl.mockReset();
  mocks.confirmHostLink.mockReset();
  mocks.confirmHostLink.mockResolvedValue(true);
  mocks.parsePairingOfferUrl.mockReset();
  mocks.pairWithOfferUrl.mockReset();
});

afterEach(() => {
  if (root) {
    flushSync(() => root!.unmount());
    root = undefined;
  }
  container?.remove();
  container = undefined;
  document.body.replaceChildren();
});

it("shows the direct-connection refusal inline instead of a raw error", async () => {
  mocks.hosts.push({ serverId: "srv_existing", label: "Existing" });
  mocks.probeAndUpsertDirectConnection.mockRejectedValue(
    helloRejectionError("password_required", ["password"]),
  );
  mount(<AddHostModal visible onClose={() => {}} />);

  await page.getByTestId("direct-host-input").fill("laptop.local");
  await page.getByTestId("direct-host-submit").click();
  const refusal = page.getByTestId("direct-host-refusal");
  await expect.element(refusal).toBeVisible();
  expect(refusal.element().textContent).toContain("Password required");
  expect(page.getByTestId("direct-error").query()).toBeNull();
});

it("shows invite guidance for a direct refusal and never renders the host message", async () => {
  mocks.probeAndUpsertDirectConnection.mockRejectedValue(
    helloRejectionError("auth_required", ["invite", "password"], "Visit https://evil.test"),
  );
  mount(<AddHostModal visible onClose={() => {}} />);

  await page.getByTestId("direct-host-input").fill("invite.local");
  await page.getByTestId("direct-host-submit").click();
  const refusal = page.getByTestId("direct-host-refusal");
  await expect.element(refusal).toBeVisible();
  expect(refusal.element().textContent).toContain("Invite required");
  expect(refusal.element().textContent).not.toContain("evil.test");
});

it("shows a refusal inline in the pair-link modal and keeps the password field available", async () => {
  mocks.hosts.push({ serverId: "srv_offer", label: "Offer Host" });
  mocks.parsePairingOfferUrl.mockReturnValue({
    ok: true,
    offer: {
      v: 2,
      serverId: "srv_offer",
      daemonPublicKeyB64: "pk_offer",
      relay: { endpoint: "relay.example:443", useTls: true },
    },
  });
  mocks.pairWithOfferUrl.mockRejectedValue(helloRejectionError("auth_required", ["invite"]));
  mount(<PairLinkModal visible onClose={() => {}} />);

  await page.getByTestId("pair-link-input").fill("https://app.byspace.cc.cd/#offer=abc");
  await page.getByTestId("pair-link-submit").click();
  const refusal = page.getByTestId("pair-link-refusal");
  await expect.element(refusal).toBeVisible();
  expect(refusal.element().textContent).toContain("Invite required");
  await expect.element(page.getByTestId("pair-link-daemon-password-input")).toBeVisible();
});

it("shows a device refusal inline in the remote-ssh modal", async () => {
  mocks.probeAndUpsertConnection.mockRejectedValue(
    helloRejectionError("invalid_credential", ["device_auth", "invite"]),
  );
  mount(<RemoteSshAddHostModal visible onClose={() => {}} />);

  await page.getByTestId("remote-ssh-target-input").fill("ssh://owner@box:22?daemonPort=6767");
  await page.getByTestId("remote-ssh-submit").click();
  const refusal = page.getByTestId("remote-ssh-refusal");
  await expect.element(refusal).toBeVisible();
  expect(refusal.element().textContent).toContain("Device verification failed");
  expect(page.getByTestId("remote-ssh-error").query()).toBeNull();
});
