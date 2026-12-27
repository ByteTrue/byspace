import { readFile } from "node:fs/promises";
import { statSync } from "node:fs";
import path from "node:path";
import type { DaemonConnection } from "@/daemon/daemon-connection";
import { expect, test } from "../support/fixtures";
import { gotoAppShell, openSettings } from "../support/helpers/app";
import { getServerId } from "../support/helpers/server-id";
import {
  openAddProviderArea,
  openProviderDetail,
  openSettingsHost,
  openSettingsHostSection,
} from "../support/helpers/settings";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";

import { seedWorkspace } from "../support/helpers/seed-connection";

const helper = path.resolve("e2e/fixtures/provider-account-usage.mjs");
for (const file of [process.execPath, helper]) {
  if (!path.isAbsolute(file) || !statSync(file).isFile())
    throw new Error(`Unverified quota fixture: ${file}`);
}
function quotaCommand(provider: string, args: string[]): string[] {
  const command = [process.execPath, helper, "--provider", provider, ...args];
  if (command.some((arg) => arg.trim().length === 0))
    throw new Error("Blank quota fixture argument");
  return command;
}
const providers = ["omp", "muse", "antigravity"] as const;
const nativeArgs = { omp: ["--mode", "rpc-ui"], muse: [], antigravity: ["acp"] };
if (!process.execPath) throw new Error("The controlled provider executable must be nonempty");
const antigravityConfig = {
  extends: "acp",
  command: quotaCommand("antigravity", ["acp"]),
  enabled: true,
};

test.use({
  e2eDaemonConfig: {
    version: 1,
    agents: {
      providers: Object.fromEntries(
        providers.map((provider) => [
          provider,
          {
            ...(provider === "antigravity" ? { extends: "acp" } : {}),
            command: quotaCommand(provider, nativeArgs[provider]),
            enabled: true,
          },
        ]),
      ),
    },
  },
});

const attachedMuseTest = test.extend<{ attachedMuseQuota: void }>({
  attachedMuseQuota: [
    async ({ page: _page }, provide) => {
      const workspace = await seedWorkspace({ repoPrefix: "muse-quota-" });
      try {
        const agent = await workspace.connection.agent.createAgent({
          provider: "muse",
          cwd: workspace.repoPath,
          workspaceId: workspace.workspaceId,
          title: "Attached quota peer",
        });
        await workspace.connection.agent.sendAgentMessage(agent.id, "attach controlled peer");
        const result = await workspace.connection.agent.waitForFinish(agent.id);
        expect(result.status).toBe("idle");
        await provide();
      } finally {
        await workspace.cleanup();
      }
    },
    { auto: true },
  ],
});

const providersForDisplay = [
  {
    id: "omp",
    title: "Oh My Pi",
    tier: "Fixture Plus",
    error: "OMP usage command failed; check the configured launch and sign-in, then retry.",
    rows: [["5 hour", "37%", "2030-01-01T00:00:00Z"]],
  },
  {
    id: "muse",
    title: "Muse Code",
    tier: "Fixture Muse Pro",
    error: "Muse usage command failed; check the configured launch and sign-in, then retry.",
    rows: [
      ["Current window", "42%", "2030-01-01T01:00:00Z"],
      ["Weekly", "61%", "2030-01-06T00:00:00Z"],
    ],
  },
] as const;

test("host quota sources distinguish unsupported and missing and refresh only on request", async ({
  page,
}) => {
  await gotoAppShell(page);
  await openSettings(page);
  await openSettingsHost(page, getServerId());
  await openSettingsHostSection(page, getServerId(), "providers");
  await expect(page.getByTestId("usage-source-claude")).toContainText("No account report");
  await expect(page.getByTestId("usage-source-codex")).toContainText("No account report");
  const omp = page.getByTestId("usage-source-omp");
  await expect(omp).toContainText("Not refreshed");
  await expect(page.getByTestId("usage-source-muse")).toContainText("Not refreshed");
  await omp.getByRole("button", { name: "Refresh usage", exact: true }).click();
  await expect(omp).toContainText("Fixture Plus");
  await expect(page.getByTestId("usage-source-muse")).toContainText("Not refreshed");
  await omp.getByRole("switch").click();
  await expect(omp.getByText("Fixture Plus", { exact: true })).toHaveCount(0);
  await page.reload();
  await expect(page.getByTestId("usage-source-omp").getByRole("switch")).not.toBeChecked();
});

test("Antigravity quota remains manual-only and renders native grouped limits", async ({
  page,
}) => {
  await gotoAppShell(page);
  await openSettings(page);
  await openSettingsHost(page, getServerId());
  await openSettingsHostSection(page, getServerId(), "providers");
  const agy = page.getByTestId("usage-source-antigravity");
  await expect(agy).toContainText("Not refreshed");
  await expect(agy.getByText("40%", { exact: true })).toHaveCount(0);
  await agy.getByRole("button", { name: "Refresh usage", exact: true }).click();
  await expect(agy.getByText("40%", { exact: true })).toBeVisible();
  await expect(agy.getByText("Claude models · Weekly Remaining", { exact: true })).toBeVisible();
  await expect(agy.getByText("2030-01-06T00:00:00Z", { exact: true })).toBeVisible();
  await expect(page.getByTestId("usage-source-muse")).toContainText("Not refreshed");
});

test("catalog Antigravity preset refreshes only explicitly through its ACP launch", async ({
  page,
}, testInfo) => {
  test.setTimeout(120_000);
  const command = quotaCommand("agy", ["acp"]);
  expect(command[0]).not.toBe("");
  const connection = await connectToDaemon<DaemonConnection>({
    connectionIdPrefix: "agy-preset-usage",
  });
  const dispatchPath = path.join(process.env.E2E_BYSPACE_HOME!, "usage-dispatch.jsonl");
  const calls = async () => {
    try {
      return (await readFile(dispatchPath, "utf8")).split("\n").filter((line) => line === "agy")
        .length;
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code === "ENOENT") return 0;
      throw error;
    }
  };
  try {
    await connection.patchDaemonConfig({ removeProviders: ["antigravity"] });
    // Preserve the real form's ID, ACP base, label and environment. Replace only
    // the executable before the daemon can see it; never run the host's agy CLI.
    let bound = false;
    await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
      const server = ws.connectToServer();
      ws.onMessage((raw) => {
        const envelope = JSON.parse(raw.toString());
        const preset = envelope.message?.config?.providers?.agy;
        if (
          envelope.type === "session" &&
          envelope.message?.type === "daemon.config.set.request" &&
          preset
        ) {
          expect(preset).toMatchObject({
            extends: "acp",
            label: "Antigravity",
            command: ["agy", "acp"],
            env: {},
          });
          preset.command = command;
          bound = true;
          server.send(JSON.stringify(envelope));
        } else {
          server.send(raw);
        }
      });
      server.onMessage((raw) => ws.send(raw));
    });
    await gotoAppShell(page);
    await openSettings(page);
    await openSettingsHost(page, getServerId());
    await openSettingsHostSection(page, getServerId(), "providers");
    await openAddProviderArea(page);
    await page.getByRole("textbox", { name: "Search providers" }).fill("Antigravity");
    await page.getByRole("button", { name: "Add Antigravity", exact: true }).click();
    await expect.poll(() => bound).toBe(true);
    await expect(page.getByRole("button", { name: "Remove Antigravity", exact: true })).toBeVisible(
      { timeout: 30_000 },
    );
    const source = page.getByTestId("usage-source-antigravity");
    await expect(source).toContainText("Not refreshed");
    expect(await calls()).toBe(0);
    await source.getByRole("button", { name: "Refresh usage", exact: true }).click();
    await expect(source.getByText("40%", { exact: true })).toBeVisible();
    await expect(source).toContainText("Claude models · Weekly Remaining");
    expect(await calls()).toBe(1);
    const alias = await connection.listProviderAccountUsage({ sourceId: "agy" });
    expect(alias.providers).toHaveLength(1);
    expect(alias.providers[0]).toMatchObject({ sourceId: "antigravity", status: "available" });
    await expect(page.getByTestId("usage-source-agy")).toHaveCount(0);
    await page.reload();
    await expect(source.getByText("40%", { exact: true })).toBeVisible();
    expect(await calls()).toBe(1);
    await connection.patchDaemonConfig({ providers: { agy: { failUsage: true } } });
    await source.getByRole("button", { name: "Refresh usage", exact: true }).click();
    await expect(source).toContainText(
      "Antigravity usage command failed; check Google sign-in and retry.",
    );
    await expect(source.getByText("40%", { exact: true })).toBeVisible();
    await expect(source).not.toContainText("fixture-secret");
    await expect(source).not.toContainText("C:/private/account.json");
    expect(await calls()).toBe(2);
    await page.screenshot({ path: testInfo.outputPath("catalog-preset-usage.png") });
    await connection.patchDaemonConfig({ providers: { agy: { failUsage: false } } });
    await source.getByRole("button", { name: "Refresh usage", exact: true }).click();
    await expect(source).not.toContainText("Antigravity usage command failed");
    await expect(source.getByText("40%", { exact: true })).toBeVisible();
    expect(await calls()).toBe(3);
  } finally {
    try {
      await connection.patchDaemonConfig({
        removeProviders: ["agy"],
        providers: { antigravity: antigravityConfig },
      });
    } finally {
      await connection.close();
    }
  }
});

for (const provider of providersForDisplay) {
  const providerTest = provider.id === "muse" ? attachedMuseTest : test;
  providerTest(
    `${provider.title} account usage shows native quota windows and reset times`,
    async ({ page }, testInfo) => {
      await gotoAppShell(page);
      await openSettings(page);
      await openSettingsHost(page, getServerId());
      await openSettingsHostSection(page, getServerId(), "providers");
      await openProviderDetail(page, provider.title);
      await page.getByRole("button", { name: "Refresh usage", exact: true }).click();

      await expect(page.getByText(provider.tier, { exact: true })).toBeVisible();
      for (const [label, percentage, reset] of provider.rows) {
        await expect(page.getByText(label, { exact: true })).toBeVisible();
        await expect(page.getByText(percentage, { exact: true })).toBeVisible();
        await expect(page.getByText(reset, { exact: true })).toBeVisible();
      }
      if (provider.id === "omp") {
        await expect(
          page.getByText("Used: 20 / 80 requests · Remaining: 60 requests", { exact: true }),
        ).toBeVisible();
        await expect(page.getByText("Remaining: $12.50", { exact: true })).toBeVisible();
      }
      await page.screenshot({
        path: testInfo.outputPath(`${provider.id}-native-quota-wide.png`),
        fullPage: true,
      });
      await page.setViewportSize({ width: 390, height: 844 });
      await expect(page.getByText(provider.tier, { exact: true })).toBeVisible();
      await page.screenshot({
        path: testInfo.outputPath(`${provider.id}-native-quota-compact.png`),
        fullPage: true,
      });
    },
  );

  providerTest(
    `${provider.title} account usage keeps the last successful report after refresh failure`,
    async ({ page }) => {
      const connection = await connectToDaemon<{
        connect(): Promise<void>;
        close(): Promise<void>;
        patchDaemonConfig(config: {
          providers: Record<string, { failUsage: boolean }>;
        }): Promise<unknown>;
      }>({ connectionIdPrefix: `provider-usage-${provider.id}` });

      try {
        await gotoAppShell(page);
        await openSettings(page);
        await openSettingsHost(page, getServerId());
        await openSettingsHostSection(page, getServerId(), "providers");
        await openProviderDetail(page, provider.title);
        await page.getByRole("button", { name: "Refresh usage", exact: true }).click();

        await expect(page.getByText(provider.tier, { exact: true })).toBeVisible();

        await connection.patchDaemonConfig({ providers: { [provider.id]: { failUsage: true } } });
        await page.getByTestId("provider-detail-back").click();
        await openProviderDetail(page, provider.title);
        await page.getByRole("button", { name: "Refresh usage", exact: true }).click();

        await expect(page.getByText(provider.tier, { exact: true })).toBeVisible();
        for (const [label, percentage] of provider.rows) {
          await expect(page.getByText(label, { exact: true })).toBeVisible();
          await expect(page.getByText(percentage, { exact: true })).toBeVisible();
        }
        await expect(page.getByText(provider.error, { exact: true })).toBeVisible();
        await expect(page.locator("body")).not.toContainText("fixture-secret");
        await expect(page.locator("body")).not.toContainText("C:/private/account.json");
      } finally {
        await connection.close();
      }
    },
  );
}
