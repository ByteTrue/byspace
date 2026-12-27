import path from "node:path";
import { statSync } from "node:fs";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { expect, test } from "../support/fixtures";
import { gotoAppShell, openSettings } from "../support/helpers/app";
import { getServerId } from "../support/helpers/server-id";
import {
  openProviderDetail,
  openSettingsHost,
  openSettingsHostSection,
} from "../support/helpers/settings";
import { seedWorkspace } from "../support/helpers/seed-connection";

const command = [process.execPath, path.resolve("e2e/fixtures/codex-account-usage.mjs")];
for (const file of command) {
  if (!path.isAbsolute(file) || !statSync(file).isFile())
    throw new Error(`Unverified quota fixture: ${file}`);
}
if (command.some((arg) => arg.trim().length === 0)) throw new Error("Blank quota fixture argument");

test.use({
  e2eDaemonConfig: {
    version: 1,
    agents: {
      providers: {
        codex: {
          command,
          enabled: true,
        },
      },
    },
  },
});

test("Codex settings keep native account observations separate and show last-good quota", async ({
  page,
}, testInfo) => {
  const session = await seedWorkspace({ repoPrefix: "codex-quota-" });
  const connection = await connectToDaemon<DaemonConnection>({ connectionIdPrefix: "codex-quota" });
  try {
    const first = await session.connection.agent.createAgent({
      provider: "codex",
      cwd: session.repoPath,
      workspaceId: session.workspaceId,
      title: "Quota A",
    });
    const second = await session.connection.agent.createAgent({
      provider: "codex",
      cwd: session.repoPath,
      workspaceId: session.workspaceId,
      title: "Quota B",
    });
    await session.connection.agent.sendAgentMessage(first.id, "account-a");
    await session.connection.agent.sendAgentMessage(second.id, "account-b");
    await expect
      .poll(async () => {
        const result = await connection.listProviderAccountUsage();
        return result.providers.filter(
          (report) => report.providerId === "codex" && report.status === "available",
        ).length;
      })
      .toBe(2);

    await gotoAppShell(page);
    await openSettings(page);
    await openSettingsHost(page, getServerId());
    await openSettingsHostSection(page, getServerId(), "providers");
    await openProviderDetail(page, "Codex");
    const firstCard = page.locator(
      `[data-testid="provider-account-usage-codex"][data-agent-id="${first.id}"]`,
    );
    const secondCard = page.locator(
      `[data-testid="provider-account-usage-codex"][data-agent-id="${second.id}"]`,
    );
    await expect(firstCard).toContainText("Fixture Plus");
    await expect(firstCard).toContainText("37%");
    await expect(firstCard).toContainText("61%");
    await expect(firstCard).toContainText("2030-01-01T00:00:00Z");
    await expect(firstCard).toContainText("12.5 credits");
    await expect(firstCard).toContainText("Code review · Primary limit");
    await expect(firstCard).toContainText("19%");
    await expect(secondCard).toContainText("Fixture Team");
    await expect(secondCard).toContainText("70%");
    await expect(secondCard).not.toContainText("37%");
    await page.screenshot({
      path: testInfo.outputPath("codex-native-extra-limits.png"),
      fullPage: true,
    });

    await session.connection.agent.sendAgentMessage(first.id, "unavailable");
    await expect
      .poll(async () => {
        const result = await connection.listProviderAccountUsage();
        return result.providers.find((report) => report.agentId === first.id)?.status;
      })
      .toBe("unavailable");
    await page.getByRole("button", { name: "Refresh usage", exact: true }).click();
    await expect(firstCard).toContainText("Last successful observation:");
    await expect(firstCard).toContainText("37%");
    await expect(secondCard).not.toContainText("Last successful observation:");

    await session.connection.agent.sendAgentMessage(first.id, "change-account");
    await expect
      .poll(async () => {
        const result = await connection.listProviderAccountUsage();
        return result.providers.find((report) => report.agentId === first.id)?.lastSuccessful;
      })
      .toBeUndefined();
    await page.getByRole("button", { name: "Refresh usage", exact: true }).click();
    await expect(firstCard).not.toContainText("37%");
    await expect(firstCard).toContainText("No quota reported by the native provider.");
    await expect(secondCard).toContainText("70%");
  } finally {
    await connection.close();
    await session.cleanup();
  }
});
