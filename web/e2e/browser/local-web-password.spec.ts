import type { DaemonConnection } from "@/daemon/daemon-connection";
import { expect, test } from "../support/fixtures";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";

const DAEMON_PASSWORD = "{{SECRET_x2a4vf3d}}";

test("Local Web asks for the host password and connects after it is entered", async ({ page }) => {
  const daemon = await startIsolatedHostDaemon("local-web-password", {});
  const connection = await connectToDaemon<DaemonConnection>({
    connectionIdPrefix: "local-web-password",
    port: daemon.port,
  });
  try {
    await connection.setDaemonPassword({ password: DAEMON_PASSWORD });
    await connection.close();

    await page.goto(`http://127.0.0.1:${daemon.port}/`);
    // The e2e fixture seeds the static test daemon in localStorage on every navigation. Clear that
    // for the Local Web origin and disable the seed once so the page boots from the daemon's own
    // injected hint instead.
    await page.evaluate(() => {
      const nonce = localStorage.getItem("@byspace:e2e-seed-nonce");
      if (!nonce) throw new Error("Expected e2e seed nonce before overriding Local Web storage.");
      localStorage.setItem("@byspace:e2e-disable-default-seed-once", nonce);
      localStorage.removeItem("@byspace:e2e");
      localStorage.removeItem("@byspace:daemon-registry");
    });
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
