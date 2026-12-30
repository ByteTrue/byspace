import type { DaemonConnection } from "@/daemon/daemon-connection";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { interruptibleHost } from "../support/helpers/interruptible-host";
import { expect, test } from "../support/fixtures";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import {
  expectRelayConsent,
  openPairDeviceModal,
  preparePairingHost,
} from "../support/helpers/pair-device";

test("opens relay consent in browser web", async ({ page }) => {
  const daemon = await startIsolatedHostDaemon("pair-device-browser-relay-off", {
    mutableRelay: { enabled: false },
  });
  try {
    await preparePairingHost(page, daemon);
    await openPairDeviceModal(page);
    await expectRelayConsent(page);
  } finally {
    await daemon.close();
  }
});

test("waits for a fresh pairing offer when the sheet reopens after reconnect", async ({ page }) => {
  test.slow();
  const daemon = await startIsolatedHostDaemon("pair-device-reconnect", {
    mutableRelay: { enabled: true, endpoint: "127.0.0.1:9" },
  });
  let manager: DaemonConnection | undefined;
  try {
    const network = await interruptibleHost(page, daemon.port);
    manager = await connectToDaemon<DaemonConnection>({
      port: daemon.port,
      connectionIdPrefix: "manager",
    });
    await preparePairingHost(page, daemon);
    await openPairDeviceModal(page);
    const sheet = page.getByTestId("host-page-pair-device-card");
    const qr = sheet.getByRole("img", { name: "Pairing QR code" });
    const copy = sheet.getByRole("button", { name: "Copy", exact: true });
    const link = sheet.getByRole("textbox", { name: "Pairing link" });
    await expect(qr).toBeVisible();
    await expect(copy).toBeEnabled();
    await expect(link).toBeVisible();

    network.holdPairingOffer();
    await network.interrupt();
    await expect(sheet).toHaveCount(0);
    const { config } = await manager.getDaemonConfig();
    await manager.patchDaemonConfig({
      relayEndpoints: [{ ...config.relayEndpoints[0], enabled: false }],
    });
    network.resume();
    await network.releasePairingOffer(async () => {
      await expect(sheet).toBeVisible();
      await expect(qr).toHaveCount(0);
      await expect(copy).toHaveCount(0);
      await expect(link).toHaveCount(0);
      await expect(sheet.getByText("Loading pairing offer...")).toBeVisible();
    });
    await expectRelayConsent(page);
  } finally {
    await manager?.close();
    await daemon.close();
  }
});
