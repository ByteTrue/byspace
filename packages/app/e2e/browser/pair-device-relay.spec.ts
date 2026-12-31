import { createHostClient } from "@byspace/client/node";
import { gotoAppShell, openSettings } from "../support/helpers/app";
import {
  addDirectHostFromSettings,
  openSettingsHostSection,
  selectSettingsHost,
} from "../support/helpers/settings";
import { test } from "../support/fixtures";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import { expectTailscaleUpdateRequired } from "../support/helpers/pair-device";

/** A connection a host lets in only while it asks for nothing. */
function connectionWithoutSignIn(port: number, clientType: "mobile" | "cli" | "mcp", name = "") {
  return createHostClient(`127.0.0.1:${port}`, {
    clientId: `cid_e2e_without_sign_in_${clientType}_${name}`,
    clientType,
    ...(name ? { clientInfo: { name } } : {}),
    reconnect: { enabled: false },
  });
}

test("asks for a host update when Tailscale controls are unavailable", async ({ page }) => {
  const daemon = await startIsolatedHostDaemon("pair-device-browser-old-host", {
    publishedVersion: "0.13.0-beta.2",
  });
  try {
    await gotoAppShell(page);
    await openSettings(page);
    await addDirectHostFromSettings(page, { host: "127.0.0.1", port: daemon.port });
    await selectSettingsHost(page, daemon.serverId);
    await openSettingsHostSection(page, daemon.serverId, "devices");
    await expectTailscaleUpdateRequired(page);
  } finally {
    await daemon.close();
  }
});
