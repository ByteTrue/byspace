import type { DaemonConnection } from "@/daemon/daemon-connection";
import { parseConnectionOfferFromUrl } from "@/protocol/connection-offer";
import type { RelayEndpoint } from "@/protocol/messages";
import { expect, test } from "../support/fixtures";
import { openSettings } from "../support/helpers/app";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { buildDirectTcpConnection } from "../support/helpers/daemon-registry";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import { startLocalGoRelay } from "../support/helpers/local-go-relay";
import {
  openHostSection,
  openSettingsHost,
  seedSavedHostRecords,
} from "../support/helpers/settings";

const DAEMON_PASSWORD = "{{SECRET_relay_e2e_password}}";
const WEB_BASE_URL = "https://app.example";

async function startRelayHost(input: {
  serverId: string;
  relayEndpoint: string;
  relayEndpoints: RelayEndpoint[];
  appBaseUrl?: string;
}) {
  const daemon = await startIsolatedHostDaemon(input.serverId, {});
  const connection = await connectToDaemon<DaemonConnection>({
    connectionIdPrefix: input.serverId,
    port: daemon.port,
  });
  try {
    await connection.setDaemonPassword({ password: DAEMON_PASSWORD });
  } finally {
    await connection.close().catch(() => undefined);
  }
  const authenticated = await connectToDaemon<DaemonConnection>({
    connectionIdPrefix: `${input.serverId}-config`,
    port: daemon.port,
    password: DAEMON_PASSWORD,
  });
  try {
    await authenticated.patchDaemonConfig({
      relayEndpoints: input.relayEndpoints,
      app: { baseUrl: input.appBaseUrl ?? WEB_BASE_URL },
    });
  } catch (error) {
    await authenticated.close().catch(() => undefined);
    await daemon.close();
    throw error;
  }
  return { daemon, connection: authenticated };
}

async function readClipboardText(page: import("@playwright/test").Page): Promise<string> {
  return page.evaluate(() => navigator.clipboard.readText());
}

function relayEndpoint(input: {
  id: string;
  label: string;
  address: string;
  useTls: boolean;
  enabled: boolean;
}): RelayEndpoint {
  return {
    ...input,
    internalAddress: null,
    internalUseTls: null,
  };
}

test.describe("Host relay settings", () => {
  test.describe.configure({ timeout: 120_000 });

  test("manages endpoints, live status, pairing links, Web base URL, and copy feedback", async ({
    page,
  }) => {
    const relay = await startLocalGoRelay();
    const host = await startRelayHost({
      serverId: "host-relay-settings",
      relayEndpoint: relay.endpoint,
      relayEndpoints: [
        relayEndpoint({
          id: "relay_connected",
          label: "Home VPS",
          address: relay.endpoint,
          useTls: false,
          enabled: true,
        }),
        relayEndpoint({
          id: "relay_official",
          label: "Official relay",
          address: "app.byspace.cc.cd:443",
          useTls: true,
          enabled: false,
        }),
        relayEndpoint({
          id: "relay_work",
          label: "Work",
          address: "127.0.0.1:1",
          useTls: false,
          enabled: true,
        }),
        relayEndpoint({
          id: "relay_insecure",
          label: "Insecure",
          address: "relay-insecure.example.com:8080",
          useTls: false,
          enabled: false,
        }),
      ],
    });
    try {
      await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
      await seedSavedHostRecords(page, [
        {
          serverId: host.daemon.serverId,
          label: "Relay Host",
          daemonPassword: DAEMON_PASSWORD,
          connections: [buildDirectTcpConnection(`127.0.0.1:${host.daemon.port}`)],
        },
      ]);
      await page.reload();
      await expect(page.getByTestId("sidebar-settings")).toBeVisible({ timeout: 30_000 });
      await openSettings(page);
      await openSettingsHost(page, host.daemon.serverId);
      await openHostSection(page, host.daemon.serverId, "relay");
      await expect(page.getByTestId("host-relay-settings")).toBeVisible();

      await expect(page.getByTestId("relay-endpoint-status-relay_connected")).toHaveText(
        "Connected",
        { timeout: 15_000 },
      );
      await expect(
        page.getByTestId("relay-endpoint-connected-since-relay_connected"),
      ).toContainText("Connected since");
      await expect(page.getByTestId("relay-endpoint-status-relay_official")).toHaveText("Disabled");
      await expect(
        page.getByTestId("relay-endpoint-insecure-warning-relay_insecure"),
      ).toBeVisible();
      await expect(page.getByTestId("relay-endpoint-insecure-warning-relay_connected")).toHaveCount(
        0,
      );
      await expect(page.getByTestId("relay-endpoint-last-error-relay_work")).toBeVisible({
        timeout: 15_000,
      });
      await expect(page.getByTestId("relay-endpoint-status-relay_work")).not.toHaveText(
        "Connected",
      );

      const offerCard = page.getByTestId("host-relay-pairing-offer-relay_connected");
      await expect(offerCard).toBeVisible();
      await expect(offerCard).toContainText("Home VPS");
      await expect(offerCard.getByRole("textbox")).toHaveValue(/^https:\/\/app\.example\/#offer=/);
      await expect(offerCard.getByRole("img", { name: "Pairing QR code" })).toBeVisible();
      await expect(page.getByTestId("host-relay-pairing-offer-relay_official")).toHaveCount(0);
      await expect(page.getByTestId("host-relay-pairing-offer-relay_insecure")).toHaveCount(0);
      await expect(page.locator('[data-testid^="host-relay-pairing-offer-"]')).toHaveCount(2);

      const copyButton = page.getByTestId("host-relay-pairing-copy-relay_connected");
      await copyButton.click();
      await expect(copyButton).toContainText("Copied");
      await expect.poll(() => readClipboardText(page)).toContain("#offer=");

      await page.evaluate(() => {
        Object.defineProperty(navigator, "clipboard", {
          configurable: true,
          value: {
            writeText: () => Promise.reject(new Error("clipboard denied")),
          },
        });
        document.execCommand = () => false;
      });
      await copyButton.click();
      await expect(page.getByTestId("host-relay-pairing-copy-relay_connected-error")).toContainText(
        "Could not copy the link",
      );

      await page.getByTestId("host-relay-web-base-url-input").fill("ftp://bad.example");
      await expect(page.getByText("Enter an http:// or https:// URL")).toBeVisible();
      await expect(page.getByTestId("host-relay-web-base-url-save")).toBeDisabled();
      await page.getByTestId("host-relay-web-base-url-input").fill("https://web.example.test/");
      await page.getByTestId("host-relay-web-base-url-save").click();
      await expect(page.getByTestId("host-relay-web-base-url-saved")).toBeVisible();
      await expect(offerCard.getByRole("textbox")).toHaveValue(
        /^https:\/\/web\.example\.test\/#offer=/,
      );

      await page.getByTestId("relay-endpoint-edit-relay_official").click();
      await expect(page.getByTestId("relay-endpoint-form-sheet")).toBeVisible();
      await page.getByTestId("relay-endpoint-form-label").fill("Hosted relay");
      await page.getByTestId("relay-endpoint-form-save").click();
      await expect(page.getByTestId("relay-endpoint-form-sheet")).toHaveCount(0);
      await expect(page.getByTestId("host-relay-endpoints-card")).toContainText("Hosted relay");

      await page.getByTestId("host-relay-add-endpoint").click();
      await page.getByTestId("relay-endpoint-form-label").fill("Added");
      await page.getByTestId("relay-endpoint-form-address").fill("not a host");
      await page.getByTestId("relay-endpoint-form-save").click();
      await expect(page.getByText("Enter a host:port or ws(s):// address")).toBeVisible();
      await page.getByTestId("relay-endpoint-form-address").fill(relay.endpoint);
      await page.getByTestId("relay-endpoint-form-save").click();
      await expect(page.getByText("This relay endpoint already exists")).toBeVisible();
      await page
        .getByTestId("relay-endpoint-form-address")
        .fill("ws://relay-added.example.com:8080");
      await expect(page.getByTestId("relay-endpoint-form-insecure-warning")).toBeVisible();
      await page.getByTestId("relay-endpoint-form-save").click();
      await expect(page.getByTestId("relay-endpoint-form-sheet")).toHaveCount(0);
      const addedRow = page
        .locator('[data-testid^="relay-endpoint-row-"]')
        .filter({ hasText: "Added" });
      await expect(addedRow).toBeVisible();
      const addedRowTestID = await addedRow.getAttribute("data-testid");
      const addedId = addedRowTestID?.replace("relay-endpoint-row-", "");
      if (!addedId) throw new Error("added relay endpoint row has no id");

      await page.getByTestId("relay-endpoint-toggle-relay_insecure").click();
      await expect(page.getByTestId("relay-endpoint-toggle-relay_insecure")).toBeChecked();
      await page.getByTestId("relay-endpoint-toggle-relay_insecure").click();
      await expect(page.getByTestId("relay-endpoint-toggle-relay_insecure")).not.toBeChecked();
      await expect(page.getByTestId("relay-endpoint-status-relay_insecure")).toHaveText("Disabled");

      await page.getByTestId(`relay-endpoint-remove-${addedId}`).click();
      await expect(page.getByTestId("confirm-dialog")).toBeVisible();
      await page.getByTestId("confirm-dialog-confirm").click();
      await expect(page.getByTestId(`relay-endpoint-row-${addedId}`)).toHaveCount(0);

      await page.getByTestId("relay-endpoint-remove-relay_official").click();
      await expect(page.getByTestId("confirm-dialog")).toBeVisible();
      await page.getByTestId("confirm-dialog-confirm").click();
      await expect(page.getByTestId("relay-endpoint-row-relay_official")).toHaveCount(0);
      await expect(page.getByTestId("host-relay-add-official")).toBeVisible();
      await page.getByTestId("host-relay-add-official").click();
      await expect(page.getByTestId("relay-endpoint-row-relay_official")).toBeVisible();
      await expect(page.getByTestId("relay-endpoint-status-relay_official")).toHaveText("Disabled");
    } finally {
      await host.connection.close().catch(() => undefined);
      await host.daemon.close();
      await relay.close();
    }
  });

  test("warns before editing or disabling the endpoint carrying the current session", async ({
    page,
  }) => {
    const relay = await startLocalGoRelay();
    const host = await startRelayHost({
      serverId: "host-relay-override",
      relayEndpoint: relay.endpoint,
      relayEndpoints: [
        relayEndpoint({
          id: "relay_stored",
          label: "Stored relay",
          address: relay.endpoint,
          useTls: false,
          enabled: true,
        }),
      ],
    });
    try {
      const offer = await host.connection.getDaemonPairingOffer();
      expect(offer.offers).toHaveLength(1);
      const parsed = parseConnectionOfferFromUrl(offer.offers[0]?.url ?? "");
      if (!parsed) throw new Error("host pairing offer missing");
      const relayConnection = {
        id: `relay:${relay.endpoint}`,
        type: "relay" as const,
        relayEndpoint: relay.endpoint,
        useTls: false,
        daemonPublicKeyB64: parsed.daemonPublicKeyB64,
        label: "Stored relay",
      };
      await seedSavedHostRecords(page, [
        {
          serverId: host.daemon.serverId,
          label: "Relay Connected Host",
          daemonPassword: DAEMON_PASSWORD,
          connections: [relayConnection],
        },
      ]);
      await page.reload();
      await expect(page.getByTestId("sidebar-settings")).toBeVisible({ timeout: 30_000 });
      await openSettings(page);
      await openSettingsHost(page, host.daemon.serverId);
      await openHostSection(page, host.daemon.serverId, "relay");
      await expect(page.getByTestId("relay-endpoint-status-relay_stored")).toHaveText("Connected", {
        timeout: 20_000,
      });

      await page.getByTestId("relay-endpoint-edit-relay_stored").click();
      await page.getByTestId("relay-endpoint-form-label").fill("Renamed relay");
      await page.getByTestId("relay-endpoint-form-save").click();
      await expect(page.getByTestId("confirm-dialog")).toContainText("Relay endpoint in use");
      await page.getByTestId("confirm-dialog-confirm").click();
      await expect(page.getByTestId("relay-endpoint-form-sheet")).toHaveCount(0);
      await expect(page.getByTestId("relay-endpoint-row-relay_stored")).toContainText(
        "Renamed relay",
      );

      await page.getByTestId("relay-endpoint-toggle-relay_stored").click();
      await expect(page.getByTestId("confirm-dialog")).toContainText("Relay endpoint in use");
      await page.getByTestId("confirm-dialog-cancel").click();
      await expect(page.getByTestId("relay-endpoint-toggle-relay_stored")).toBeChecked();
      await expect(page.getByTestId("relay-endpoint-status-relay_stored")).toHaveText("Connected");
    } finally {
      await host.connection.close().catch(() => undefined);
      await host.daemon.close();
      await relay.close();
    }
  });
  test("shows the startup relay override status row and pairing link", async ({ page }) => {
    const relay = await startLocalGoRelay();
    const daemon = await startIsolatedHostDaemon("host-relay-override", {
      environment: { BYSPACE_RELAY_ENDPOINT: relay.endpoint },
    });
    const connection = await connectToDaemon<DaemonConnection>({
      connectionIdPrefix: "host-relay-override",
      port: daemon.port,
    });
    try {
      await connection.setDaemonPassword({ password: DAEMON_PASSWORD });
      await connection.close().catch(() => undefined);
      await seedSavedHostRecords(page, [
        {
          serverId: daemon.serverId,
          label: "Override Host",
          daemonPassword: DAEMON_PASSWORD,
          connections: [buildDirectTcpConnection(`127.0.0.1:${daemon.port}`)],
        },
      ]);
      await page.reload();
      await expect(page.getByTestId("sidebar-settings")).toBeVisible({ timeout: 30_000 });
      await openSettings(page);
      await openSettingsHost(page, daemon.serverId);
      await openHostSection(page, daemon.serverId, "relay");
      const overrideRow = page.getByTestId("relay-endpoint-row-relay_override");
      await expect(overrideRow).toBeVisible();
      await expect(overrideRow).toContainText("Override relay");
      await expect(overrideRow).toContainText("Launch override");
      await expect(page.getByTestId("relay-endpoint-status-relay_override")).toHaveText(
        "Connected",
        { timeout: 15_000 },
      );
      const overrideOffer = page.getByTestId("host-relay-pairing-offer-relay_override");
      await expect(overrideOffer).toBeVisible();
      await expect(overrideOffer).toContainText("Override relay");
      await expect(overrideOffer.getByRole("textbox")).toHaveValue(/#offer=/);
      await expect(page.getByTestId("relay-endpoint-status-relay_official")).toHaveText("Disabled");
    } finally {
      await connection.close().catch(() => undefined);
      await daemon.close();
      await relay.close();
    }
  });
});
