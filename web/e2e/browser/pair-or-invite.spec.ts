import { interruptibleHost } from "../support/helpers/interruptible-host";
import type { Page } from "@playwright/test";
import { DaemonConnection } from "@/daemon/daemon-connection";
import { createMemoryDeviceKeyStore } from "@/daemon/device-auth";
import { buildRelayWebSocketUrl } from "@/protocol/daemon-endpoints";
import { ACCESS_PERMISSION_PRESETS } from "@/protocol/messages";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { startLocalGoRelay } from "../support/helpers/local-go-relay";
import { createNodeWebSocketFactory } from "../support/helpers/node-ws-factory";

import { expect, test } from "../support/fixtures";
import { parseConnectionOfferFromUrl } from "@/protocol/connection-offer";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import { preparePairingHost } from "../support/helpers/pair-device";

test("creates a single-use invite from the pair-or-invite flow and revokes it from shared access", async ({
  page,
}) => {
  const daemon = await startIsolatedHostDaemon("pair-or-invite", {
    // Relay endpoints let the host mint relay pairing offers; the links are never dialed here.
    daemonConfig: {
      relayEndpoints: [
        {
          id: "relay_home",
          label: "Home VPS",
          address: "127.0.0.1:9",
          useTls: false,
          internalAddress: null,
          internalUseTls: null,
          enabled: true,
        },
        {
          id: "relay_work",
          label: "Work",
          address: "relay-work.example.com:8080",
          useTls: false,
          internalAddress: null,
          internalUseTls: null,
          enabled: true,
        },
      ],
    },
  });
  try {
    await preparePairingHost(page, daemon);
    const pairButton = page.getByTestId("devices-pair-button");
    await expect(pairButton).toBeVisible({ timeout: 20_000 });
    await pairButton.click();

    const sheet = page.getByTestId("pair-or-invite-sheet");
    await expect(sheet).toBeVisible();
    const otherButton = page.getByTestId("pair-or-invite-audience-other");
    await expect(otherButton).toBeEnabled({ timeout: 15_000 });
    await otherButton.click();

    const homeChoice = page.getByTestId("pair-or-invite-connection-relay-relay_home");
    const workChoice = page.getByTestId("pair-or-invite-connection-relay-relay_work");
    await expect(homeChoice).toContainText("Home VPS");
    await expect(workChoice).toContainText("Work");
    await expect(homeChoice).toHaveAttribute("aria-pressed", "true");
    await workChoice.click();
    await expect(workChoice).toHaveAttribute("aria-pressed", "true");
    await expect(homeChoice).toHaveAttribute("aria-pressed", "false");

    const nameInput = page.getByTestId("pair-or-invite-name");
    await nameInput.fill("Alice");
    await expect(page.getByTestId("pair-or-invite-role-collaborator")).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    const createButton = page.getByTestId("pair-or-invite-create");
    await expect(createButton).toBeEnabled();
    await createButton.click();

    await expect(page.getByTestId("pair-or-invite-link")).toBeVisible({ timeout: 15_000 });
    const linkValue = await page.getByTestId("pair-or-invite-link").inputValue();
    const offer = parseConnectionOfferFromUrl(linkValue);
    expect(offer).not.toBeNull();
    expect(offer?.serverId).toBe(daemon.serverId);
    expect(offer?.invite).toMatch(/^byspace_inv_/);
    expect(offer?.label).toBe("Work");
    expect(offer?.relay).toEqual({ endpoint: "relay-work.example.com:8080", useTls: false });
    expect(linkValue).toContain("#offer=");
    await expect(page.getByTestId("pair-or-invite-expiry")).toContainText("Single-use");
    await expect(page.getByRole("img", { name: /QR code/i })).toBeVisible();

    await page.getByTestId("pair-or-invite-done").click();
    await expect(sheet).toHaveCount(0);

    const invitationRow = page.locator('[data-testid^="devices-invitation-"]');
    await expect(invitationRow).toHaveCount(1, { timeout: 15_000 });
    await expect(invitationRow).toContainText("Alice");
    const invitationId = await invitationRow.getAttribute("data-testid");
    expect(invitationId).toBeTruthy();
    await page
      .locator(
        `[data-testid="devices-revoke-invitation-${invitationId!.replace("devices-invitation-", "")}"]`,
      )
      .click();
    await page.getByTestId("confirm-dialog-confirm").click();
    await expect(invitationRow).toHaveCount(0, { timeout: 15_000 });
  } finally {
    await daemon.close();
  }
});

test("the open invitation follows remote revocation, deliberate retry and redemption", async ({
  page,
}) => {
  test.slow();
  const relay = await startLocalGoRelay();
  try {
    const host = await startIsolatedHostDaemon("invite-observer", {
      mutableRelay: { enabled: true, endpoint: relay.endpoint },
    });
    try {
      await exerciseOpenInvite({ page, host, relayEndpoint: relay.endpoint });
    } finally {
      await host.close();
    }
  } finally {
    await relay.close();
  }
});

interface InviteFixture {
  page: Page;
  host: Awaited<ReturnType<typeof startIsolatedHostDaemon>>;
  relayEndpoint: string;
}

async function exerciseOpenInvite({ page, host, relayEndpoint }: InviteFixture) {
  const manager = await connectToDaemon<DaemonConnection>({
    port: host.port,
    connectionIdPrefix: "manager",
  });
  try {
    const network = await interruptibleHost(page, host.port);
    await preparePairingHost(page, host);
    const pair = page.getByTestId("devices-pair-button");
    const link = page.getByTestId("pair-or-invite-link");
    const create = page.getByTestId("pair-or-invite-create");
    const name = page.getByTestId("pair-or-invite-name");
    async function expectRetired() {
      await expect(link).toHaveCount(0);
      await expect(page.getByTestId("pair-or-invite-copy")).toHaveCount(0);
      await expect(page.getByRole("img", { name: /QR code/i })).toHaveCount(0);
    }
    await pair.click();
    await page.getByTestId("pair-or-invite-audience-other").click();
    await name.fill("Alice");
    await create.click();
    await expect(link).toBeVisible();
    const [pending] = (await manager.listAccessInvitations()).invitations;
    await manager.revokeAccessInvitation(pending.id);
    await expect(page.getByTestId("pair-or-invite-inactive")).toBeVisible();
    await expectRetired();
    await page.getByTestId("pair-or-invite-create-new").click();
    await expect(name).toHaveValue("Alice");
    expect((await manager.listAccessInvitations()).invitations).toHaveLength(0);
    await create.click();
    async function redeem(label: string) {
      const account = await signIn({
        link: await link.inputValue(),
        serverId: host.serverId,
        relayEndpoint,
        deviceLabel: label,
      });
      await expect(page.getByTestId("pair-or-invite-joined")).toContainText(label);
      await expectRetired();
      await page.keyboard.press("Escape");
      await expect(page.getByTestId("pair-or-invite-sheet")).toHaveCount(0);
      expect((await manager.listAccessInvitations()).invitations).toHaveLength(0);
      return account;
    }
    const account = await redeem("Test tablet");
    expect(account.label).toBe("Alice");
    expect([...account.permissions].sort()).toEqual(
      [...ACCESS_PERMISSION_PRESETS.collaborator].sort(),
    );

    await expect(page.getByTestId("devices-account-" + account.id)).toContainText("Alice");
    await expect(page.locator('[data-testid^="devices-invitation-"]')).toHaveCount(0);
    await page.getByTestId("devices-account-" + account.id).click();
    const addDevice = page.getByTestId("devices-add-device-" + account.id);
    await addDevice.click();
    await expect(name).toHaveCount(0);
    await create.click();
    const phone = await redeem("Test phone");
    expect(phone.id).toBe(account.id);
    expect(phone.permissions).toEqual(account.permissions);
    await pair.click();
    await expect(create).toBeVisible();
    await expectRetired();
    await page.keyboard.press("Escape");
    await addDevice.click();
    await create.click();
    await expect(link).toBeVisible();
    const creates = network.creates();
    await network.interrupt();
    await expectRetired();
    const { config } = await manager.getDaemonConfig();
    await manager.patchDaemonConfig({
      relayEndpoints: [{ ...config.relayEndpoints[0], enabled: false }],
    });
    expect((await manager.getDaemonPairingOffer()).offers).toHaveLength(0);
    network.resume();
    await expect(page.getByTestId("pair-or-invite-unavailable")).toContainText(
      "This connection is no longer available",
    );
    await expectRetired();
    await expect(page.getByTestId("pair-or-invite-create-new")).toBeEnabled();
    await page.goBack();
    await expect(addDevice).toBeFocused();
    expect(network.creates()).toBe(creates);
    expect((await manager.listAccessInvitations()).invitations).toHaveLength(1);
  } finally {
    await manager.close();
  }
}

interface SignInOptions {
  link: string;
  serverId: string;
  relayEndpoint: string;
  deviceLabel: string;
}
async function signIn({ link, serverId, relayEndpoint, deviceLabel }: SignInOptions) {
  const offer = parseConnectionOfferFromUrl(link);
  if (!offer?.invite || offer.relay.endpoint !== relayEndpoint || offer.serverId !== serverId)
    throw new Error("Unexpected invitation route");
  const guest = new DaemonConnection({
    url: buildRelayWebSocketUrl({
      ...offer.relay,
      useTls: offer.relay.useTls ?? false,
      serverId,
      role: "client",
    }),
    connectionId: deviceLabel,
    invite: offer.invite,
    deviceLabel,
    e2ee: { enabled: true, daemonPublicKeyB64: offer.daemonPublicKeyB64 },
    deviceKeyStore: createMemoryDeviceKeyStore(),
    webSocketFactory: createNodeWebSocketFactory(),
  });
  try {
    await guest.connect();
    return (await guest.getAccessStatus()).currentAccount;
  } finally {
    await guest.close();
  }
}
