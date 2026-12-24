import type { Browser, Page } from "@playwright/test";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import { encodeConnectionOffer, parseConnectionOfferFromUrl } from "@/protocol/connection-offer";
import type { DaemonPermission } from "@/protocol/daemon-permissions";
import type { RelayEndpoint } from "@/protocol/messages";
import { expect, test } from "../support/fixtures";
import { openSettings } from "../support/helpers/app";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { wsRoutePatternForPort } from "../support/helpers/daemon-port";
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

interface GuestPage {
  context: Awaited<ReturnType<Browser["newContext"]>>;
  page: Page;
}

async function openGuestPage(browser: Browser, baseURL: string): Promise<GuestPage> {
  const context = await browser.newContext({ baseURL });
  await context.addInitScript(() => {
    try {
      if (localStorage.getItem("@byspace:e2e") === null) {
        localStorage.setItem("@byspace:e2e", "1");
        localStorage.setItem("@byspace:daemon-registry", "[]");
      }
    } catch {
      // about:blank has an opaque origin; the script runs again on the app document.
    }
  });
  return { context, page: await context.newPage() };
}

async function createInviteOfferUrl(input: {
  connection: DaemonConnection;
  permissions: readonly DaemonPermission[];
  label: string;
  webOrigin: string;
}): Promise<string> {
  const offerResponse = await input.connection.getDaemonPairingOffer();
  const offer = parseConnectionOfferFromUrl(offerResponse.offers[0]?.url ?? "");
  if (!offer) throw new Error("host pairing offer missing");
  const invitation = await input.connection.createAccessInvitation({
    targetKind: "new_account",
    targetLabel: input.label,
    targetPermissions: input.permissions,
    expiresInMs: 600_000,
  });
  const invitedOffer = { ...offer, invite: invitation.token };
  return `${input.webOrigin}/#offer=${encodeConnectionOffer(invitedOffer)}`;
}

async function pairGuestWithInvite(guest: Page, inviteUrl: string): Promise<void> {
  await guest.goto("/welcome");
  await guest.getByTestId("welcome-paste-pairing-link").click();
  await guest.getByTestId("pair-link-input").fill(inviteUrl);
  await guest.getByTestId("pair-link-submit").click();
  await guest.getByTestId("host-confirmation-connect").click();
  await expect(guest.getByTestId("sidebar-settings")).toBeVisible({ timeout: 30_000 });
}

async function openGuestHostSection(
  guest: Page,
  serverId: string,
  section: "relay" | "devices",
): Promise<void> {
  await openSettings(guest);
  await openSettingsHost(guest, serverId);
  await openHostSection(guest, serverId, section);
}

interface RelayFaultControls {
  failConfig: boolean;
  failPairing: boolean;
  holdConfig: boolean;
  holdPairing: boolean;
  configHeld: boolean;
  pairingHeld: boolean;
  releaseConfig?: () => void;
  releasePairing?: () => void;
}

async function interceptHostDaemon(page: Page, port: number): Promise<RelayFaultControls> {
  const controls: RelayFaultControls = {
    failConfig: true,
    failPairing: true,
    holdConfig: true,
    holdPairing: true,
    configHeld: false,
    pairingHeld: false,
  };
  await page.routeWebSocket(wsRoutePatternForPort(String(port)), (browser) => {
    const server = browser.connectToServer();
    browser.onMessage((message) => server.send(message));
    server.onMessage(async (message) => {
      if (typeof message !== "string") {
        browser.send(message);
        return;
      }
      const envelope = JSON.parse(message) as {
        message?: { type?: string; payload?: Record<string, unknown> };
      };
      const messageType = envelope.message?.type;
      const payload = envelope.message?.payload;
      if (!payload) {
        browser.send(message);
        return;
      }
      if (messageType === "get_daemon_config_response") {
        if (controls.holdConfig && !controls.configHeld) {
          controls.configHeld = true;
          await new Promise<void>((resolve) => {
            controls.releaseConfig = resolve;
          });
        }
        if (controls.failConfig) {
          const config = payload.config as Record<string, unknown>;
          config.startAtLogin = null;
          browser.send(JSON.stringify(envelope));
          return;
        }
      }
      if (messageType === "daemon.get_pairing_offer.response") {
        if (controls.holdPairing && !controls.pairingHeld) {
          controls.pairingHeld = true;
          await new Promise<void>((resolve) => {
            controls.releasePairing = resolve;
          });
        }
        if (controls.failPairing) {
          browser.send(
            JSON.stringify({
              type: "session",
              message: {
                type: "rpc_error",
                payload: {
                  requestId: payload.requestId,
                  requestType: "daemon.get_pairing_offer.request",
                  error: "relay endpoints are invalid",
                  code: "relay_config_invalid",
                },
              },
            }),
          );
          return;
        }
      }
      browser.send(message);
    });
  });
  return controls;
}

test.describe("Host relay settings", () => {
  test.describe.configure({ timeout: 120_000 });

  test("manages endpoints, live status, pairing links, Web base URL, and copy feedback", async ({
    page,
  }) => {
    const relay = await startLocalGoRelay();
    const host = await startRelayHost({
      serverId: "host-relay-settings",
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
      await host.connection.patchDaemonConfig({ app: { baseUrl: "https://external.example" } });
      await expect(page.getByTestId("host-relay-web-base-url-input")).toHaveValue(
        "https://external.example",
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
      await page.getByTestId("relay-endpoint-form-internal-address").fill("127.0.0.1:8787");
      await expect(page.getByTestId("relay-endpoint-form-internal-use-tls")).toBeVisible();
      await page.getByTestId("relay-endpoint-form-internal-use-tls").click();
      await expect(page.getByTestId("relay-endpoint-form-internal-use-tls")).toBeChecked();
      await page.getByTestId("relay-endpoint-form-save").click();
      await expect(page.getByTestId("relay-endpoint-form-sheet")).toHaveCount(0);
      const addedRow = page
        .locator('[data-testid^="relay-endpoint-row-"]')
        .filter({ hasText: "Added" });
      await expect(addedRow).toBeVisible();
      await expect(addedRow).toContainText("Internal: wss://127.0.0.1:8787");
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

      await page.getByTestId("relay-endpoint-remove-relay_stored").click();
      await expect(page.getByTestId("confirm-dialog")).toContainText("Relay endpoint in use");
      await page.getByTestId("confirm-dialog-cancel").click();
      await expect(page.getByTestId("relay-endpoint-row-relay_stored")).toBeVisible();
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

  test("gates relay management and pairing links by permission and hides relay enable without daemon.manage", async ({
    browser,
    baseURL,
  }) => {
    const relay = await startLocalGoRelay();
    const host = await startRelayHost({
      serverId: "host-relay-permissions",
      relayEndpoints: [
        relayEndpoint({
          id: "relay_connected",
          label: "Home VPS",
          address: relay.endpoint,
          useTls: false,
          enabled: true,
        }),
      ],
    });
    const inviteUrl = await createInviteOfferUrl({
      connection: host.connection,
      permissions: ["access.manage"],
      label: "Relay viewer",
      webOrigin: baseURL ?? "http://localhost",
    });
    const guest = await openGuestPage(browser, baseURL ?? "http://localhost");
    try {
      await pairGuestWithInvite(guest.page, inviteUrl);
      await openGuestHostSection(guest.page, host.daemon.serverId, "relay");
      await expect(guest.page.getByTestId("host-relay-settings")).toBeVisible();
      await expect(guest.page.getByTestId("host-relay-manage-permission")).toBeVisible();
      await expect(guest.page.getByTestId("host-relay-endpoints-card")).toHaveCount(0);
      await expect(guest.page.getByTestId("host-relay-web-base-url-input")).toHaveCount(0);
      await expect(guest.page.getByTestId("host-relay-pairing-offer-relay_connected")).toBeVisible({
        timeout: 20_000,
      });
      await expect(
        guest.page.getByTestId("host-relay-pairing-offer-relay_connected"),
      ).toContainText("Home VPS");
      await expect(guest.page.getByTestId("host-relay-pairing-copy-relay_connected")).toBeVisible();

      // Add a direct route before turning relay off so the restricted device stays reachable.
      const endpoint = `127.0.0.1:${host.daemon.port}`;
      await guest.page.evaluate(
        ({ serverId, directEndpoint }) => {
          const key = "@byspace:daemon-registry";
          const entries = JSON.parse(localStorage.getItem(key) ?? "[]") as Array<{
            serverId: string;
            connections: Array<Record<string, unknown>>;
          }>;
          let entry: (typeof entries)[number] | undefined;
          for (const candidate of entries) {
            if (candidate.serverId === serverId) {
              entry = candidate;
              break;
            }
          }
          if (!entry) throw new Error("guest host registry entry missing");
          entry.connections.push({
            id: `direct:${directEndpoint}`,
            type: "directTcp",
            endpoint: directEndpoint,
          });
          localStorage.setItem(key, JSON.stringify(entries));
        },
        { serverId: host.daemon.serverId, directEndpoint: endpoint },
      );
      await host.connection.patchDaemonConfig({
        relayEndpoints: [
          relayEndpoint({
            id: "relay_connected",
            label: "Home VPS",
            address: relay.endpoint,
            useTls: false,
            enabled: false,
          }),
        ],
      });
      await guest.page.reload();
      await expect(guest.page.getByTestId("host-relay-settings")).toBeVisible({
        timeout: 30_000,
      });
      await openHostSection(guest.page, host.daemon.serverId, "devices");
      await guest.page.getByTestId("host-page-pair-device-row").click();
      const pairDeviceCard = guest.page.getByTestId("host-page-pair-device-card");
      await expect(pairDeviceCard).toBeVisible();
      await expect(pairDeviceCard).toContainText("Enable relay?");
      await expect(guest.page.getByTestId("pair-device-relay-permission")).toBeVisible();
      await expect(
        guest.page.getByRole("button", { name: "Enable relay", exact: true }),
      ).toHaveCount(0);
    } finally {
      await guest.context.close();
      await host.connection.close().catch(() => undefined);
      await host.daemon.close();
      await relay.close();
    }
  });

  test("lets a configuration manager edit endpoints without exposing pairing links", async ({
    browser,
    baseURL,
  }) => {
    const relay = await startLocalGoRelay();
    const host = await startRelayHost({
      serverId: "host-relay-manager",
      relayEndpoints: [
        relayEndpoint({
          id: "relay_connected",
          label: "Home VPS",
          address: relay.endpoint,
          useTls: false,
          enabled: true,
        }),
      ],
    });
    const inviteUrl = await createInviteOfferUrl({
      connection: host.connection,
      permissions: ["daemon.read", "daemon.manage"],
      label: "Relay manager",
      webOrigin: baseURL ?? "http://localhost",
    });
    const guest = await openGuestPage(browser, baseURL ?? "http://localhost");
    try {
      await pairGuestWithInvite(guest.page, inviteUrl);
      await openGuestHostSection(guest.page, host.daemon.serverId, "relay");
      await expect(guest.page.getByTestId("host-relay-endpoints-card")).toBeVisible({
        timeout: 20_000,
      });
      await expect(guest.page.getByTestId("relay-endpoint-edit-relay_connected")).toBeEnabled();
      await expect(guest.page.getByTestId("host-relay-web-base-url-input")).toBeEnabled();
      await expect(guest.page.getByTestId("host-relay-pairing-permission")).toBeVisible();
      await expect(guest.page.getByTestId("host-relay-pairing-offer-relay_connected")).toHaveCount(
        0,
      );
    } finally {
      await guest.context.close();
      await host.connection.close().catch(() => undefined);
      await host.daemon.close();
      await relay.close();
    }
  });

  test("shows loading, error, and retry states for relay config and pairing links", async ({
    page,
  }) => {
    const relay = await startLocalGoRelay();
    const host = await startRelayHost({
      serverId: "host-relay-states",
      relayEndpoints: [
        relayEndpoint({
          id: "relay_connected",
          label: "Home VPS",
          address: relay.endpoint,
          useTls: false,
          enabled: true,
        }),
      ],
    });
    try {
      const controls = await interceptHostDaemon(page, host.daemon.port);
      await seedSavedHostRecords(page, [
        {
          serverId: host.daemon.serverId,
          label: "Relay States Host",
          daemonPassword: DAEMON_PASSWORD,
          connections: [buildDirectTcpConnection(`127.0.0.1:${host.daemon.port}`)],
        },
      ]);
      await page.reload();
      await expect(page.getByTestId("sidebar-settings")).toBeVisible({ timeout: 30_000 });
      await openSettings(page);
      await openSettingsHost(page, host.daemon.serverId);
      await openHostSection(page, host.daemon.serverId, "relay");

      await expect(page.getByTestId("daemon-config-loading")).toBeVisible();
      await expect(page.getByText("Loading pairing links...")).toBeVisible();
      await expect.poll(() => typeof controls.releaseConfig).toBe("function");
      controls.releaseConfig?.();
      await expect(page.getByTestId("daemon-config-load-error")).toBeVisible();
      await expect(page.getByText("Loading pairing links...")).toBeVisible();
      await expect.poll(() => typeof controls.releasePairing).toBe("function");
      controls.releasePairing?.();
      await expect(page.getByTestId("host-relay-pairing-error")).toBeVisible();
      await expect(page.getByTestId("host-relay-pairing-error")).toContainText(
        "relay endpoints are invalid",
      );

      controls.failConfig = false;
      await page.getByTestId("daemon-config-retry").click();
      await expect(page.getByTestId("daemon-config-load-error")).toHaveCount(0);
      await expect(page.getByTestId("host-relay-endpoints-card")).toBeVisible();
      controls.failPairing = false;
      await page
        .getByTestId("host-relay-pairing-error")
        .getByRole("button", { name: "Retry" })
        .click();
      await expect(page.getByTestId("host-relay-pairing-offer-relay_connected")).toBeVisible();
    } finally {
      await host.connection.close().catch(() => undefined);
      await host.daemon.close();
      await relay.close();
    }
  });
});
