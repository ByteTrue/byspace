import assert from "node:assert/strict";
import type { Locator } from "@playwright/test";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import { expect, test, type Page } from "../fixtures";
import { connectToDaemon } from "./daemon-connection-loader";
import { buildDirectTcpConnection } from "./daemon-registry";
import { startIsolatedHostDaemon } from "./isolated-host-daemon";
import {
  seedSavedHostRecords,
  selectHostConnectionType,
  selectDirectConnectionMode,
  fillDirectHostUri,
} from "./settings";

const bluePixel =
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGNQbf4HAAJ3Aac7wfmRAAAAAElFTkSuQmCC";

// Capture even short-lived swaps between Playwright assertions, including an image arriving late.
async function observeAccountChanges(page: Page) {
  return page.evaluateHandle(() => {
    const mismatches = new Set<string>();
    const observer = new MutationObserver(() => {
      const card = document.querySelector('[data-testid="host-page-account-card"]');
      if (!card) return;
      const text = card.textContent ?? "";
      const path = location.pathname;
      const hasSouthIdentity = text.includes("Birch South") && !card.querySelector("img");
      const hasNorthIdentity = text.includes("Aster North") && !text.includes("Birch South");
      const isWrongSouth = path.endsWith("/account-south") && !hasSouthIdentity;
      const isWrongNorth = path.endsWith("/account-north") && !hasNorthIdentity;
      if (isWrongSouth) mismatches.add(`South: ${text}`);
      if (isWrongNorth) mismatches.add(`North: ${text}`);
    });
    observer.observe(document.body, {
      childList: true,
      subtree: true,
      characterData: true,
      attributes: true,
      attributeFilter: ["src"],
    });
    return () => {
      observer.disconnect();
      return [...mismatches];
    };
  });
}

export async function checkSavedHostAccount(page: Page, back: Locator) {
  const host = await startIsolatedHostDaemon("account-north");
  try {
    const connection = await connectToDaemon<DaemonConnection>({
      connectionIdPrefix: host.serverId,
      port: host.port,
    });
    try {
      await connection.updateAccessAccount({ label: "Aster North" });
      await connection.setAccessAccountAvatar({ source: { type: "upload", data: bluePixel } });
    } finally {
      await connection.close();
    }
    await seedSavedHostRecords(page, [
      {
        serverId: host.serverId,
        label: "North",
        connections: [buildDirectTcpConnection(`127.0.0.1:${host.port}`)],
      },
    ]);
    await page.goto("/settings/hosts");
    const changes = await observeAccountChanges(page);
    await page.getByTestId(`client-host-row-${host.serverId}`).click();
    const connections = page.getByTestId("host-page-connections-card");
    await expect(connections).toBeVisible();
    const card = page.getByTestId("host-page-account-card");
    await expect(card).toContainText("Aster North");
    await expect(card.getByText("Owner", { exact: true })).toBeVisible();
    await expect(card.locator("img")).toHaveAttribute("src", `data:image/png;base64,${bluePixel}`);
    expect(await card.evaluate((el) => el.getBoundingClientRect().bottom)).toBeLessThan(
      await connections.evaluate((el) => el.getBoundingClientRect().top),
    );
    await expect(page.getByTestId("host-appearance-preview")).toBeVisible();
    await expect(page.getByTestId("host-page-remove-host-button")).toBeVisible();
    await page.screenshot({ path: test.info().outputPath("owner.png") });
    await back.click();
    const guest = await startIsolatedHostDaemon("account-south");
    try {
      const admin = await connectToDaemon<DaemonConnection>({
        connectionIdPrefix: guest.serverId,
        port: guest.port,
      });
      try {
        const invitation = await admin.createAccessInvitation({
          targetKind: "new_account",
          targetLabel: "Birch South",
          targetPermissions: ["daemon.read"],
          expiresInMs: 600000,
        });
        await page.getByTestId("client-hosts-add-button").click();
        await selectHostConnectionType(page, "direct");
        await selectDirectConnectionMode(page, "uri");
        await fillDirectHostUri(page, `tcp://127.0.0.1:${guest.port}?invite=${invitation.token}`);
        await page.getByTestId("direct-host-submit").click();
        await expect(page.getByTestId("add-host-modal")).toHaveCount(0);
      } finally {
        await admin.close();
      }
      await expect(page).toHaveURL(new RegExp(`/settings/device-hosts/${guest.serverId}$`));
      await expect(card).toContainText("Birch South");
      await expect(card.getByText("Collaborator", { exact: true })).toBeVisible();
      await expect(card.getByText("B", { exact: true })).toBeVisible();
      await expect(card.locator("img")).toHaveCount(0);
      await page.screenshot({ path: test.info().outputPath("collaborator.png") });
      await back.click();
      await page.getByTestId(`client-host-row-${host.serverId}`).click();
      await expect(card).toContainText("Aster North");
      await expect(card.locator("img")).toBeVisible();
      const previousCard = await card.elementHandle();
      assert.ok(previousCard, "Expected the Owner card before restarting North");
      await Promise.all([host.restart(), previousCard.waitForElementState("hidden")]);
      await expect(card).toContainText("Aster North", { timeout: 30000 });
      await expect(card.locator("img")).toHaveAttribute(
        "src",
        `data:image/png;base64,${bluePixel}`,
      );
      expect(await changes.evaluate((finish) => finish())).toEqual([]);
    } finally {
      await guest.close();
    }
  } finally {
    await host.close();
  }
}
