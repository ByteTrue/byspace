import { expect, test, type Page } from "../support/fixtures";
import { gotoAppShell, openSettings } from "../support/helpers/app";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";
import { getServerId } from "../support/helpers/server-id";
import { connectNewWorkspaceDaemonConnection } from "../support/helpers/new-workspace";
import {
  expectSettingsHeader,
  openHostSection,
  openSettingsHost,
} from "../support/helpers/settings";

async function openIdleRuntimeCleanupSettings(page: Page): Promise<void> {
  const serverId = getServerId();
  await gotoAppShell(page);
  await openSettings(page);
  await openSettingsHost(page, serverId);
  await openHostSection(page, serverId, "tools");
  await expectSettingsHeader(page, "Tools & skills");
  await expect(page.getByTestId("idle-runtime-cleanup-card")).toBeVisible();
}

function readConnectionRequest(
  message: string | Buffer,
): { type?: string; requestId?: unknown } | null {
  if (typeof message !== "string") {
    return null;
  }
  try {
    const parsed = JSON.parse(message) as {
      type?: string;
      message?: { type?: string; requestId?: unknown };
    };
    return parsed.type === "session" ? (parsed.message ?? null) : null;
  } catch {
    return null;
  }
}

test("turns idle runtime cleanup off and keeps it off across a reload", async ({ page }) => {
  const connection = await connectNewWorkspaceDaemonConnection({ ownProjects: false });
  const previous = (await connection.getDaemonConfig()).config.idleRuntimeCleanup;

  try {
    await connection.patchDaemonConfig({ idleRuntimeCleanup: true });
    await openIdleRuntimeCleanupSettings(page);
    const toggle = page.getByTestId("idle-runtime-cleanup-switch");
    await expect(toggle).toHaveAttribute("aria-checked", "true");

    await toggle.click();

    await expect(toggle).toHaveAttribute("aria-checked", "false");
    await expect
      .poll(async () => (await connection.getDaemonConfig()).config.idleRuntimeCleanup)
      .toBe(false);

    await page.reload();

    await expect(page.getByTestId("idle-runtime-cleanup-switch")).toHaveAttribute(
      "aria-checked",
      "false",
    );
  } finally {
    try {
      await connection.patchDaemonConfig({ idleRuntimeCleanup: previous });
    } finally {
      await connection.close().catch(() => undefined);
    }
  }
});

test("keeps the persisted value and shows the reason when the daemon refuses the write", async ({
  page,
}) => {
  const connection = await connectNewWorkspaceDaemonConnection({ ownProjects: false });
  const previous = (await connection.getDaemonConfig()).config.idleRuntimeCleanup;
  const refusal = "agents.idleRuntimeCleanup: must be a boolean";

  try {
    await connection.patchDaemonConfig({ idleRuntimeCleanup: true });
    const unchanged = (await connection.getDaemonConfig()).config;

    // Everything reaches the real daemon except this one write, which is answered
    // the way the daemon answers a patch it refuses: unchanged config plus a reason.
    await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
      const server = ws.connectToServer();
      ws.onMessage((message) => {
        const request = readConnectionRequest(message);
        if (
          request?.type === "set_daemon_config_request" &&
          typeof request.requestId === "string"
        ) {
          ws.send(
            JSON.stringify({
              type: "session",
              message: {
                type: "set_daemon_config_response",
                payload: { requestId: request.requestId, config: unchanged, error: refusal },
              },
            }),
          );
          return;
        }
        server.send(message);
      });
      server.onMessage((message) => {
        ws.send(message);
      });
    });

    await openIdleRuntimeCleanupSettings(page);
    const toggle = page.getByTestId("idle-runtime-cleanup-switch");
    await expect(toggle).toHaveAttribute("aria-checked", "true");

    await toggle.click();

    const alert = page.getByTestId("idle-runtime-cleanup-save-error");
    await expect(alert).toBeVisible();
    await expect(alert).toContainText(refusal);
    await expect(toggle).toHaveAttribute("aria-checked", "true");
    await expect
      .poll(async () => (await connection.getDaemonConfig()).config.idleRuntimeCleanup)
      .toBe(true);
  } finally {
    try {
      await connection.patchDaemonConfig({ idleRuntimeCleanup: previous });
    } finally {
      await connection.close().catch(() => undefined);
    }
  }
});
