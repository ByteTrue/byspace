import { expect } from "@playwright/test";
import { buildSettingsSectionRoute } from "../../src/utils/host-routes";
import { test } from "../support/fixtures";
import { openSettings } from "../support/helpers/app";
import { installDaemonWebSocketGate } from "../support/helpers/daemon-websocket-gate";
import { getE2EDaemonPort } from "../support/helpers/daemon-port";
import { TEST_HOST_LABEL } from "../support/helpers/daemon-registry";
import { expectRefusedAs, removeRefusedHost } from "../support/helpers/host-refusal";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import { expectAppRoute } from "../support/helpers/route-assertions";
import { getServerId } from "../support/helpers/server-id";
import {
  expectNoHostRefusalSheet,
  expectNoSettingsHost,
  selectSettingsHost,
  seedSavedSettingsHosts,
  submitHostRefusalPassword,
} from "../support/helpers/settings";

// A failed sign-in keeps the sheet open by itself, so removing the host has to close it.
test("removes a host that never connected and became unreachable during sign-in", async ({
  page,
}) => {
  const password = "refusal remove password";
  const daemon = await startIsolatedHostDaemon("refusal-remove-unreachable", {
    environment: { PASEO_PASSWORD: password },
  });
  try {
    const network = await installDaemonWebSocketGate(page, { port: daemon.port });
    await seedSavedSettingsHosts(page, [
      {
        serverId: getServerId(),
        label: TEST_HOST_LABEL,
        endpoint: `127.0.0.1:${getE2EDaemonPort()}`,
      },
      { serverId: daemon.serverId, label: "Password host", endpoint: `127.0.0.1:${daemon.port}` },
    ]);
    await page.reload();
    await openSettings(page);
    await selectSettingsHost(page, daemon.serverId);
    await expectRefusedAs(page, "Password required");

    await network.drop();
    await submitHostRefusalPassword(page, password);
    await expect(page.getByTestId("host-password-field-error")).toBeVisible({ timeout: 30_000 });
    await removeRefusedHost(page);

    await expectAppRoute(page, buildSettingsSectionRoute("general"));
    await expectNoSettingsHost(page, daemon.serverId);
    await expectNoHostRefusalSheet(page);
  } finally {
    await daemon.close();
  }
});
