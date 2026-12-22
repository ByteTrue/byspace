import type { DaemonConnection } from "@/daemon/daemon-connection";
import { expect, test } from "../support/fixtures";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { buildSeededHost } from "../support/helpers/daemon-registry";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";

const DAEMON_PASSWORD = "hunter2-correct";

test("asks for the host password, reports a wrong one inline, then connects", async ({ page }) => {
  const daemon = await startIsolatedHostDaemon("host-password-refusal", {});
  const connection = await connectToDaemon<DaemonConnection>({
    connectionIdPrefix: "host-password-refusal",
    port: daemon.port,
  });
  try {
    await connection.patchDaemonConfig({ auth: { password: DAEMON_PASSWORD } });
    await connection.close().catch(() => undefined);

    const host = buildSeededHost({
      serverId: daemon.serverId,
      endpoint: `127.0.0.1:${daemon.port}`,
      label: "Password Host",
      nowIso: new Date().toISOString(),
    });
    await page.goto("/");
    await page.evaluate((seededHost) => {
      const nonce = window.localStorage.getItem("@byspace:e2e-seed-nonce");
      if (!nonce)
        throw new Error("Expected the e2e seed nonce before replacing the host registry.");
      window.localStorage.setItem("@byspace:daemon-registry", JSON.stringify([seededHost]));
      window.localStorage.setItem("@byspace:e2e-disable-default-seed-once", nonce);
    }, host);
    await page.reload();

    await expect(page.getByTestId("host-refusal-sheet")).toBeVisible({ timeout: 30_000 });
    await page.getByTestId("host-refusal-password-input").fill("wrong-password");
    await page.getByTestId("host-refusal-primary").click();
    await expect(page.getByTestId("host-refusal-error")).toContainText("Incorrect password");

    await page.getByTestId("host-refusal-password-input").fill(DAEMON_PASSWORD);
    await page.getByTestId("host-refusal-primary").click();
    await expect(page.getByTestId("host-refusal-sheet")).toHaveCount(0, { timeout: 15_000 });
    await expect(page.getByTestId("sidebar-settings")).toBeVisible({ timeout: 30_000 });
  } finally {
    await connection.close().catch(() => undefined);
    await daemon.close();
  }
});
