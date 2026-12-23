import type { DaemonConnection } from "@/daemon/daemon-connection";
import { expect, test, type Page } from "../support/fixtures";
import { openSettings } from "../support/helpers/app";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { getE2EDaemonPort } from "../support/helpers/daemon-port";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import { getServerId } from "../support/helpers/server-id";
import {
  fillDirectHostUri,
  openAddHostFlow,
  openDeviceHostSettings,
  seedSavedHostRecords,
  selectDirectConnectionMode,
  selectHostConnectionType,
} from "../support/helpers/settings";

async function openHostConnections(page: Page, serverId: string) {
  await expect(page.getByTestId("sidebar-settings")).toBeVisible({ timeout: 30_000 });
  await openSettings(page);
  await openDeviceHostSettings(page, serverId);
  await expect(page.getByTestId("host-page-connections-card")).toBeVisible();
}

async function storedHost(page: Page, serverId: string) {
  const stored = await page.evaluate(() => localStorage.getItem("@byspace:daemon-registry"));
  const entries = JSON.parse(stored ?? "[]") as Array<{
    serverId: string;
    pinnedConnectionId?: string | null;
    connections: Array<Record<string, unknown>>;
  }>;
  return entries.find((entry) => entry.serverId === serverId) ?? null;
}

test.describe("Host connections settings", () => {
  test.describe.configure({ timeout: 120_000 });

  test("pins and unpins a route and preserves the saved route order", async ({ page }) => {
    const daemon = await startIsolatedHostDaemon("host-connections-pin", {});
    try {
      const directId = `direct:localhost:${daemon.port}`;
      const deadId = "direct:localhost:1";
      const socketId = "socket:/tmp/byspace-e2e-missing.sock";
      await seedSavedHostRecords(page, [
        {
          serverId: daemon.serverId,
          label: "Connections Host",
          connections: [
            { id: directId, type: "directTcp", endpoint: `127.0.0.1:${daemon.port}` },
            { id: deadId, type: "directTcp", endpoint: "127.0.0.1:1" },
            { id: socketId, type: "directSocket", path: "/tmp/byspace-e2e-missing.sock" },
          ],
        },
      ]);
      await page.reload();
      await openHostConnections(page, daemon.serverId);

      const rows = page.getByTestId("host-page-connections-card").locator("[data-connection-id]");
      await expect(rows).toHaveCount(3);
      await expect(rows.nth(0)).toHaveAttribute("data-connection-id", directId);
      await expect(rows.nth(1)).toHaveAttribute("data-connection-id", deadId);
      await expect(rows.nth(2)).toHaveAttribute("data-connection-id", socketId);

      await expect(page.getByTestId("host-connections-selection-mode")).toHaveText("Automatic");
      await page.getByTestId(`host-route-pin-${deadId}`).click();
      await expect(page.getByTestId("host-connections-selection-mode")).toHaveText(
        "Pinned to TCP (localhost:1)",
      );
      await expect(page.getByTestId(`host-route-pinned-${deadId}`)).toHaveText("Pinned");
      await expect
        .poll(async () => (await storedHost(page, daemon.serverId))?.pinnedConnectionId)
        .toBe(deadId);

      await page.getByTestId(`host-route-pin-${deadId}`).click();
      await expect(page.getByTestId("host-connections-selection-mode")).toHaveText("Automatic");
      await expect(page.getByTestId(`host-route-pinned-${deadId}`)).toHaveCount(0);
      await expect
        .poll(async () => (await storedHost(page, daemon.serverId))?.pinnedConnectionId)
        .toBeNull();
    } finally {
      await daemon.close();
    }
  });

  test("shows relay route labels, status, latency, failure details, and manual test action", async ({
    page,
  }) => {
    const daemon = await startIsolatedHostDaemon("host-connections-status", {});
    try {
      const directId = `direct:localhost:${daemon.port}`;
      const deadId = "direct:localhost:1";
      const labelledRelayId = "relay:wss:relay-a.example.com:443";
      const fallbackRelayId = "relay:relay-b.example.com:8080";
      await seedSavedHostRecords(page, [
        {
          serverId: daemon.serverId,
          label: "Status Host",
          connections: [
            { id: directId, type: "directTcp", endpoint: `127.0.0.1:${daemon.port}` },
            { id: deadId, type: "directTcp", endpoint: "127.0.0.1:1" },
            {
              id: labelledRelayId,
              type: "relay",
              relayEndpoint: "relay-a.example.com:443",
              useTls: true,
              daemonPublicKeyB64: "pk_a",
              label: "Home VPS",
            },
            {
              id: fallbackRelayId,
              type: "relay",
              relayEndpoint: "relay-b.example.com:8080",
              daemonPublicKeyB64: "pk_b",
            },
          ],
        },
      ]);
      await page.reload();
      await openHostConnections(page, daemon.serverId);

      await expect(page.getByTestId(`host-connection-${labelledRelayId}`)).toContainText(
        "Relay (Home VPS)",
      );
      await expect(page.getByTestId(`host-connection-${fallbackRelayId}`)).toContainText(
        "Relay (relay-b.example.com:8080)",
      );
      await expect(page.getByTestId(`host-route-active-${directId}`)).toHaveText("Active");
      await expect(page.getByTestId(`host-route-status-${directId}`)).toHaveText("Available", {
        timeout: 15_000,
      });
      await expect(page.getByTestId(`host-route-latency-${directId}`)).toHaveText(/\d+(?:µs|ms)/);
      await expect(page.getByTestId(`host-route-status-${deadId}`)).toHaveText(
        /Connection (closed|refused)/,
        { timeout: 15_000 },
      );
      await expect(page.getByTestId(`host-connection-failure-${deadId}`)).toContainText(
        /Transport closed|ECONNREFUSED/,
      );
      await page.getByTestId(`host-route-test-${deadId}`).click();
      await expect(page.getByTestId(`host-route-status-${deadId}`)).toHaveText(
        /Connection (closed|refused)/,
        { timeout: 15_000 },
      );
    } finally {
      await daemon.close();
    }
  });

  test("lists the daemon relay endpoints and adds a route only when asked", async ({ page }) => {
    const daemon = await startIsolatedHostDaemon("host-connections-relayList", {});
    const setup = await connectToDaemon<DaemonConnection>({
      connectionIdPrefix: "host-connections-relayList",
      port: daemon.port,
    });
    let authenticated: DaemonConnection | null = null;
    try {
      await setup.setDaemonPassword({ password: "{{SECRET_conn_relay_pw}}" });
      await setup.close().catch(() => undefined);
      authenticated = await connectToDaemon<DaemonConnection>({
        connectionIdPrefix: "host-connections-relayList-config",
        port: daemon.port,
        password: "{{SECRET_conn_relay_pw}}",
      });
      await authenticated.patchDaemonConfig({
        relayEndpoints: [
          {
            id: "relay_home",
            label: "Home VPS",
            address: "127.0.0.1:1",
            useTls: false,
            internalAddress: null,
            internalUseTls: null,
            enabled: true,
          },
          {
            id: "relay_work",
            label: "Work",
            address: "127.0.0.1:2",
            useTls: false,
            internalAddress: null,
            internalUseTls: null,
            enabled: true,
          },
        ],
      });
      await seedSavedHostRecords(page, [
        {
          serverId: daemon.serverId,
          label: "Relay List Host",
          daemonPassword: "{{SECRET_conn_relay_pw}}",
          connections: [
            {
              id: `direct:127.0.0.1:${daemon.port}`,
              type: "directTcp",
              endpoint: `127.0.0.1:${daemon.port}`,
            },
          ],
        },
      ]);
      await page.reload();
      await openHostConnections(page, daemon.serverId);

      await expect(page.getByTestId("host-relay-endpoint-relay_home")).toContainText("Home VPS");
      await expect(page.getByTestId("host-relay-endpoint-relay_work")).toContainText("Work");
      const before = await storedHost(page, daemon.serverId);
      expect(before?.connections).toHaveLength(1);

      await page.getByTestId("host-relay-endpoint-add-relay_work").click();
      await expect(page.getByTestId("host-relay-endpoint-add-relay_work")).toHaveText("Added", {
        timeout: 15_000,
      });
      await expect
        .poll(async () => (await storedHost(page, daemon.serverId))?.connections.length)
        .toBe(2);
      const after = await storedHost(page, daemon.serverId);
      expect(after?.connections[1]).toMatchObject({
        type: "relay",
        relayEndpoint: "127.0.0.1:2",
        label: "Work",
      });

      // Removing the route returns the one-action row to its add state without a reload.
      const relayRow = page.getByTestId("host-connection-relay:127.0.0.1:2");
      await expect(relayRow).toBeVisible();
      await relayRow.getByRole("button", { name: "Remove", exact: true }).click();
      await page.getByTestId("remove-connection-confirm").click();
      await expect(relayRow).toHaveCount(0);
      const addButton = page.getByTestId("host-relay-endpoint-add-relay_work");
      await expect(addButton).toHaveText("Add route");
      await expect(addButton).toBeEnabled();
    } finally {
      await authenticated?.close().catch(() => undefined);
      await setup.close().catch(() => undefined);
      await daemon.close();
    }
  });
  test("asks for confirmation before replacing a saved host identity from relay:// or #connect= links", async ({
    page,
  }) => {
    const oldConnection = {
      id: "relay:wss:relay-old.example.com:443",
      type: "relay" as const,
      relayEndpoint: "relay-old.example.com:443",
      useTls: true,
      daemonPublicKeyB64: "old_key",
    };
    await seedSavedHostRecords(page, [
      {
        serverId: getServerId(),
        label: "Local host",
        connections: [
          {
            id: `direct:127.0.0.1:${getE2EDaemonPort()}`,
            type: "directTcp",
            endpoint: `127.0.0.1:${getE2EDaemonPort()}`,
          },
        ],
      },
      {
        serverId: "srv_identity",
        label: "Old Identity Host",
        connections: [oldConnection],
      },
    ]);
    await page.reload();
    await expect(page.getByTestId("sidebar-settings")).toBeVisible({ timeout: 30_000 });
    await openSettings(page);
    await openAddHostFlow(page);
    await selectHostConnectionType(page, "direct");
    await selectDirectConnectionMode(page, "uri");

    const relayUri =
      "relay://relay-new.example.com:443/srv_identity?key=new_key&ssl=true&label=New%20relay";
    await fillDirectHostUri(page, relayUri);
    await page.getByTestId("direct-host-submit").click();
    const confirmation = page.getByTestId("host-confirmation");
    await expect(confirmation).toContainText("Host identity changed");
    await expect(confirmation).toContainText("Old Identity Host");
    await confirmation.getByRole("button", { name: "Cancel", exact: true }).click();
    await expect(confirmation).toHaveCount(0);

    await page.getByTestId("direct-mode-uri").click();
    await fillDirectHostUri(page, `https://app.example/#connect=${encodeURIComponent(relayUri)}`);
    await page.getByTestId("direct-host-submit").click();
    await expect(confirmation).toContainText("Host identity changed");
    await confirmation.getByTestId("host-confirmation-connect").click();
    await expect(confirmation).toHaveCount(0);
    await expect
      .poll(async () => {
        const stored = await storedHost(page, "srv_identity");
        return stored?.connections[0]?.daemonPublicKeyB64;
      })
      .toBe("new_key");
  });
});
