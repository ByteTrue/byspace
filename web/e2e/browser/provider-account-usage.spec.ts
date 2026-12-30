import { startIsolatedHostDaemon } from "../support/helpers/isolated-host-daemon";
import { seedVisitHosts } from "../support/helpers/settings-visit";
import { seedMockAgentWorkspace, openAgentRoute } from "../support/helpers/mock-agent";
import { fillComposerDraft, expectComposerDraft, submitMessage } from "../support/helpers/composer";
import { openMobileAgentSidebar, closeMobileAgentSidebar } from "../support/helpers/sidebar";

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
  selectSettingsHost,
} from "../support/helpers/settings";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import { daemonWsRoutePattern, wsRoutePatternForPort } from "../support/helpers/daemon-port";
import { installDaemonWebSocketGate } from "../support/helpers/daemon-websocket-gate";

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

const accessTest = test.extend({
  e2eWorkerIsolation: ["host-usage-access", { scope: "worker" }],
});

accessTest(
  "Host Usage is a separate destination from the Providers list and detail",
  async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await gotoAppShell(page);
    await openSettings(page);
    const serverId = getServerId();
    await openSettingsHostSection(page, serverId, "providers");
    await expect(page.getByTestId("providers-section")).toBeVisible();
    await expect(page.getByTestId("usage-source-omp")).toHaveCount(0);
    await openProviderDetail(page, "Oh My Pi");
    await expect(page.getByTestId("usage-source-omp")).toHaveCount(0);
    await page.getByTestId("provider-detail-back").click();
    await expect(page.getByTestId("providers-section")).toBeVisible();

    const usage = page.getByTestId("settings-host-section-usage");
    await usage.focus();
    await usage.press("Enter");
    await expect(usage).toHaveAttribute("aria-current", "page");
    await expect(page).toHaveURL(new RegExp(`/settings/hosts/${serverId}/usage$`));
    await expect(page.getByTestId("usage-source-omp")).toHaveCount(1);

    await page.setViewportSize({ width: 390, height: 844 });
    await page.reload();
    await expect(page.getByText("Usage", { exact: true })).toBeVisible();
    await expect(page.getByTestId("usage-source-omp")).toBeVisible();
    await page.getByRole("button", { name: "Back", exact: true }).click();
    await expect(page.getByTestId("settings-host-section-usage")).toBeVisible();
    await openSettingsHostSection(page, serverId, "usage");
    await expect(page.getByTestId("usage-source-omp")).toHaveCount(1);
  },
);

accessTest(
  "Host Usage keeps a pending refresh scoped through a Host switch and reconnect",
  async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    const remote = await startIsolatedHostDaemon("usage-settings-b");
    const local = await installDaemonWebSocketGate(page);
    const other = await installDaemonWebSocketGate(
      page,
      wsRoutePatternForPort(String(remote.port)),
    );
    try {
      await seedVisitHosts(page, remote);
      await page.reload();
      await openSettings(page);
      await openSettingsHostSection(page, getServerId(), "usage");
      const section = page.getByTestId("host-usage-section");
      await expect(section).toContainText("Plan usage · Host A");
      const omp = section.getByTestId("usage-source-omp");
      const refresh = omp.getByRole("button", { name: "Refresh usage", exact: true });
      await expect(refresh).toBeEnabled();
      const held = local.deferServerReplies("provider.usage.list.response");
      await refresh.click();
      await expect.poll(held.count).toBe(1);

      await selectSettingsHost(page, remote.serverId);
      await expect(page).toHaveURL(new RegExp(`/settings/hosts/${remote.serverId}/usage$`));
      await expect(section).toContainText("Plan usage · Host B");
      await expect(section.getByText("No usage reports for this Host")).toBeVisible();
      held.release();
      await expect(section).not.toContainText("Fixture Plus");

      await other.drop();
      await expect(section).toContainText("Host is not connected");
      await expect(section.locator('[data-testid^="usage-source-"]')).toHaveCount(0);
      other.restore();
      await page.evaluate(() => window.dispatchEvent(new Event("online")));
      await expect(section.getByText("No usage reports for this Host")).toBeVisible({
        timeout: 30_000,
      });
      await expect(section).not.toContainText("Fixture Plus");

      await selectSettingsHost(page, getServerId());
      await expect(section).toContainText("Plan usage · Host A");
      await expect(omp).toContainText("Fixture Plus");
    } finally {
      await remote.close();
    }
  },
);

accessTest(
  "Host Usage hides cached reports when a read is denied and supports retry",
  async ({ page }) => {
    let denyReads = false;
    await page.routeWebSocket(daemonWsRoutePattern(), (socket) => {
      const daemon = socket.connectToServer();
      socket.onMessage((raw) => {
        const envelope = JSON.parse(raw.toString());
        if (denyReads && envelope.message?.type === "provider.usage.list.request") {
          socket.send(
            JSON.stringify({
              type: "session",
              message: {
                type: "status",
                payload: {
                  requestId: envelope.message.requestId,
                  status: "error",
                  error: "Permission denied for provider.usage.list.request",
                },
              },
            }),
          );
        } else {
          daemon.send(raw);
        }
      });
      daemon.onMessage((raw) => socket.send(raw));
    });

    await gotoAppShell(page);
    await openSettings(page);
    await openSettingsHostSection(page, getServerId(), "usage");
    const omp = page.getByTestId("usage-source-omp");
    await omp.getByRole("button", { name: "Refresh usage", exact: true }).click();
    await expect(omp).toContainText("Fixture Plus");

    denyReads = true;
    await page.getByRole("button", { name: "Refresh reports", exact: true }).click();
    const alert = page.getByRole("alert").filter({ hasText: "usage reports was denied" });
    await expect(alert).toBeVisible();
    await expect(omp).toHaveCount(0);
    denyReads = false;
    await alert.getByRole("button", { name: "Retry", exact: true }).click();
    await expect(alert).toHaveCount(0);
    await expect(omp).toContainText("Fixture Plus");
  },
);

test("host quota sources show reported sources and refresh only on request", async ({
  page,
}, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await gotoAppShell(page);
  await openSettings(page);
  await openSettingsHost(page, getServerId());
  await openSettingsHostSection(page, getServerId(), "usage");
  const omp = page.getByTestId("usage-source-omp");
  await expect(omp).toContainText("Not refreshed");
  await expect(page.getByTestId("usage-source-muse")).toContainText("Not refreshed");
  await omp.getByRole("button", { name: "Refresh usage", exact: true }).click();
  await expect(omp).toContainText("Fixture Plus");
  await expect(page.getByTestId("usage-source-muse")).toContainText("Not refreshed");
  const options = page.getByRole("button", { name: "Usage options", exact: true });
  await options.click();
  await page.getByRole("menuitem", { name: /^Sources/ }).press("ArrowRight");
  await expect(page.getByRole("menuitemcheckbox", { name: /^Claude/ })).toHaveCount(0);
  await expect(page.getByRole("menuitemcheckbox", { name: /^Cursor/ })).toHaveCount(0);
  await page.screenshot({ path: testInfo.outputPath("host-usage-sources-1440.png") });
  await page.getByRole("menuitemcheckbox", { name: /^Oh My Pi/ }).click();
  await page.keyboard.press("Escape");
  await expect(options).toBeFocused();
  await expect(omp).toHaveCount(0);
  await page.reload();
  await expect(page.getByTestId("usage-source-antigravity")).toBeVisible();
  await expect(omp).toHaveCount(0);
});

test("Antigravity quota remains manual-only and renders native grouped limits", async ({
  page,
}, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await gotoAppShell(page);
  await openSettings(page);
  await openSettingsHost(page, getServerId());
  await openSettingsHostSection(page, getServerId(), "usage");
  const agy = page.getByTestId("usage-source-antigravity");
  await expect(agy).toContainText("Not refreshed");
  await expect(agy.getByText("40%", { exact: true })).toHaveCount(0);
  await page.getByRole("button", { name: "Refresh reports", exact: true }).click();
  await expect(agy).toContainText("Not refreshed");
  await agy.getByRole("button", { name: "Refresh usage", exact: true }).click();
  await expect(agy.getByText("40%", { exact: true })).toBeVisible();
  await expect(agy.getByText("Claude models · Weekly Remaining", { exact: true })).toBeVisible();
  await expect(agy.getByText("Resets 2030-01-06T00:00:00Z", { exact: true })).toBeVisible();
  await expect(page.getByTestId("usage-source-muse")).toContainText("Not refreshed");
  const omp = page.getByTestId("usage-source-omp");
  await omp.getByRole("button", { name: "Refresh usage", exact: true }).click();
  await expect(omp).toContainText("37%");
  await expect(omp.getByRole("button", { name: "Refresh usage", exact: true })).toHaveAttribute(
    "title",
    /^Updated /,
  );
  await page.screenshot({ path: testInfo.outputPath("host-usage-1440.png") });
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(omp).toContainText("37%");
  await expect(omp.getByText(/^Updated /)).toBeVisible();
  await page.screenshot({ path: testInfo.outputPath("host-usage-390.png") });

  const options = page.getByRole("button", { name: "Usage options", exact: true });
  await options.click();
  const sheet = page.getByRole("dialog", { name: "Usage options" });
  await sheet.getByRole("button", { name: /^Sources/ }).click();
  await page.screenshot({ path: testInfo.outputPath("host-usage-sources-390.png") });
  await page
    .getByRole("dialog", { name: "Sources" })
    .getByRole("checkbox", { name: "Antigravity" })
    .click();
  await page.getByRole("button", { name: "Close", exact: true }).click();
  await expect(options).toBeFocused();
  await expect(agy).toHaveCount(0);
  await expect(omp).toBeVisible();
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
    await expect(page.getByTestId("provider-row-agy")).toContainText("Antigravity");
    await openSettingsHostSection(page, getServerId(), "usage");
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
      await openSettingsHostSection(page, getServerId(), "usage");
      const source = page.getByTestId(`usage-source-${provider.id}`);
      await source.getByRole("button", { name: "Refresh usage", exact: true }).click();

      await expect(source.getByText(provider.tier, { exact: true })).toBeVisible();
      for (const [label, percentage, reset] of provider.rows) {
        await expect(source.getByText(label, { exact: true })).toBeVisible();
        await expect(source.getByText(percentage, { exact: true })).toBeVisible();
        await expect(source.getByText(`Resets ${reset}`, { exact: true })).toBeVisible();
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
      await expect(source.getByText(provider.tier, { exact: true })).toBeVisible();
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
        await openSettingsHostSection(page, getServerId(), "usage");
        const source = page.getByTestId(`usage-source-${provider.id}`);
        const refresh = source.getByRole("button", { name: "Refresh usage", exact: true });
        await refresh.click();

        await expect(source.getByText(provider.tier, { exact: true })).toBeVisible();

        await connection.patchDaemonConfig({ providers: { [provider.id]: { failUsage: true } } });
        await refresh.click();

        await expect(source.getByText(provider.tier, { exact: true })).toBeVisible();
        for (const [label, percentage] of provider.rows) {
          await expect(source.getByText(label, { exact: true })).toBeVisible();
          await expect(source.getByText(percentage, { exact: true })).toBeVisible();
        }
        await expect(source).toContainText(provider.error);
        await expect(source).toContainText("Last successful observation");
        await expect(page.locator("body")).not.toContainText("fixture-secret");
        await expect(page.locator("body")).not.toContainText("C:/private/account.json");

        await connection.patchDaemonConfig({ providers: { [provider.id]: { failUsage: false } } });
        await refresh.click();
        await expect(source).not.toContainText(provider.error);
        await expect(source).toContainText(provider.tier);
      } finally {
        await connection.close();
      }
    },
  );
}

for (const compact of [false, true]) {
  test.describe(compact ? "compact usage" : "desktop usage", () => {
    test.describe.configure({ timeout: 120_000 });
    test.use({
      hasTouch: compact,
      viewport: compact ? { width: 390, height: 844 } : { width: 1340, height: 900 },
    });
    test("turn metrics and context stay with the agent", async ({ page }, testInfo) => {
      const agent = await seedMockAgentWorkspace({
        repoPrefix: "quota-turn-",
        title: "Turn metrics",
      });
      try {
        await openAgentRoute(page, agent);
        const trigger = page.getByTestId("turn-metrics-trigger");
        await expect(trigger).toHaveCount(0);
        if (compact) {
          await fillComposerDraft(page, "Report this turn");
          await page.getByRole("button", { name: "Send message", exact: true }).tap();
        } else await submitMessage(page, "Report this turn");
        await expect(page.getByText("(end of synthetic stream)", { exact: true })).toBeVisible({
          timeout: 30000,
        });
        await expect(trigger).toBeVisible();
        if (compact) await trigger.tap();
        else await trigger.focus();
        const metrics = page.getByTestId("usage-details");
        await expect(metrics).toContainText("Input tokens");
        await expect(metrics).toContainText("Output tokens");
        await expect(metrics).not.toContainText("Cost");
        await page.screenshot({ path: testInfo.outputPath("turn.png") });
        await page.keyboard.press("Escape");
        await expect(metrics).toBeHidden();
        const context = page.getByTestId("context-window-meter");
        if (compact) await context.tap();
        else await context.hover();
        await expect(metrics).toContainText("% used");
        await expect(metrics).toContainText("No account report for this agent");
        await expect(metrics).not.toContainText("Fixture Plus");
        await page.screenshot({ path: testInfo.outputPath("context.png") });
      } finally {
        await agent.cleanup();
      }
    });
    test("sidebar reports preserve conversation and draft", async ({ page }, testInfo) => {
      const agent = await seedMockAgentWorkspace({
        repoPrefix: "quota-draft-",
        title: "Quota draft",
      });
      let remote;
      try {
        remote = await startIsolatedHostDaemon("usage-isolated-b");
        await seedVisitHosts(page, remote);
        await openAgentRoute(page, agent);
        await fillComposerDraft(page, "Keep my quota draft");
        const url = page.url();
        if (compact) await openMobileAgentSidebar(page);
        const trigger = page.getByTestId("sidebar-usage");
        await expect(trigger).toBeVisible();
        await trigger.click();
        const dialog = page.getByRole("dialog", { name: "Usage", exact: true });
        await expect(dialog).toBeVisible();
        if (compact) await expect(dialog).toHaveAttribute("data-side", "bottom");
        else {
          await expect
            .poll(async () => Math.round((await dialog.boundingBox())?.width ?? 0))
            .toBe(640);
        }
        await expect(dialog.getByRole("combobox")).toHaveCount(0);
        await expect(dialog.getByTestId("usage-modal-host")).toContainText("Host A");
        await expect(dialog.getByTestId("usage-source-cursor")).toHaveCount(0);
        await expect(dialog.getByTestId("usage-source-copilot")).toHaveCount(0);
        const omp = dialog.getByTestId("usage-source-omp");
        await omp.getByRole("button", { name: "Refresh usage", exact: true }).click();
        await expect(omp).toContainText("Fixture Plus");
        await expect(omp).toContainText("2030-01-01T00:00:00Z");
        await expect(omp).toContainText("$12.50");
        if (!compact) {
          const control = await connectToDaemon<DaemonConnection>({
            connectionIdPrefix: "sidebar-usage-failure",
          });
          try {
            await control.patchDaemonConfig({ providers: { omp: { failUsage: true } } });
            await omp.getByRole("button", { name: "Refresh usage", exact: true }).click();
            await expect(omp).toContainText("OMP usage command failed");
            await expect(omp).toContainText("Last successful observation");
            await expect(omp).toContainText("37%");
            await expect(omp).not.toContainText("fixture-secret");
            await page.screenshot({ path: testInfo.outputPath("retained.png") });
          } finally {
            await control.patchDaemonConfig({ providers: { omp: { failUsage: false } } });
            await control.close();
          }
          await dialog.getByRole("button", { name: "Refresh all" }).click();
          await expect(omp).not.toContainText("OMP usage command failed");
          await expect(omp).toContainText("37%");
        }
        const agy = dialog.getByTestId("usage-source-antigravity");
        await agy.getByRole("button", { name: "Refresh usage", exact: true }).click();
        await expect(agy).toContainText("Claude models · Weekly Remaining");
        await expect(agy).toContainText("40%");
        const unpin = omp.getByRole("button", { name: /^Unpin .*5 hour/ });
        await unpin.click();
        await omp.getByRole("button", { name: /^Pin .*5 hour/ }).click();
        const handle = agy.getByRole("button", { name: /^Reorder / });
        await handle.scrollIntoViewIfNeeded();
        await handle.press("Space");
        await handle.press("ArrowDown");
        await handle.press("Space");
        const cards = dialog.locator("section[data-testid^=usage-source-]");
        await expect(cards.nth(1)).toHaveAttribute("data-testid", "usage-source-antigravity");
        await unpin.scrollIntoViewIfNeeded();
        await page.screenshot({ path: testInfo.outputPath("reports.png") });
        await dialog.getByRole("button", { name: "Close", exact: true }).click();
        await expect(trigger).toBeFocused();
        await expect(trigger).toContainText("37%");
        await expect(trigger).toContainText("40%");
        if (!compact) {
          const rail = page.getByTestId("left-sidebar-rail");
          const box = await rail.boundingBox();
          if (!box) throw new Error("Missing sidebar resize handle");
          await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
          await page.mouse.down();
          await page.mouse.move(box.x - 54, box.y + box.height / 2, { steps: 6 });
          await page.mouse.up();
          await expect(trigger).toContainText("37%");
          await expect(trigger).toContainText("40%");
        }
        await page.screenshot({ path: testInfo.outputPath("pins.png") });
        await trigger.click();
        await expect(cards.nth(1)).toHaveAttribute("data-testid", "usage-source-antigravity");
        const pickUsageHost = async (serverId: string) => {
          await dialog.getByTestId("usage-options-menu").click();
          const host = page.getByTestId("usage-options-host");
          if (compact) await host.click();
          else await host.hover();
          await page.getByTestId("usage-options-host-" + serverId).click();
        };
        await pickUsageHost(remote.serverId);
        await expect(dialog.getByTestId("usage-modal-host")).toContainText("Host B");
        await expect(dialog.getByText("No usage reports for this Host")).toBeVisible();
        await expect(dialog.locator("section[data-testid^=usage-source-]")).toHaveCount(0);
        await expect(dialog).not.toContainText("Fixture Plus");
        await expect(trigger).not.toContainText("37%");
        await pickUsageHost(getServerId());
        await expect(omp).toContainText("Fixture Plus");
        await unpin.click();
        await dialog.getByRole("button", { name: "Close", exact: true }).click();
        await expect(trigger).not.toContainText("37%");
        await expect(trigger).toContainText("40%");
        if (compact) await closeMobileAgentSidebar(page);
        await expect(page).toHaveURL(url);
        await expectComposerDraft(page, "Keep my quota draft");
      } finally {
        await remote?.close();
        await agent.cleanup();
      }
    });
  });
}

test("compact usage for an attached Muse Agent stays separate from unknown context", async ({
  page,
}, testInfo) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const workspace = await seedWorkspace({ repoPrefix: "usage-context-" });
  try {
    const agent = await workspace.connection.agent.createAgent({
      provider: "muse",
      cwd: workspace.repoPath,
      workspaceId: workspace.workspaceId,
      title: "Context quota",
    });
    await workspace.connection.agent.sendAgentMessage(agent.id, "attach local fixture");
    await workspace.connection.agent.waitForFinish(agent.id);
    const reader = await connectToDaemon<DaemonConnection>({ connectionIdPrefix: "usage-fixture" });
    try {
      await reader.listProviderAccountUsage({ sourceId: "muse", refresh: true });
    } finally {
      await reader.close();
    }
    await openAgentRoute(page, { workspaceId: workspace.workspaceId, agentId: agent.id });
    await page.getByTestId("context-window-meter").click({ timeout: 15000 });
    const details = page.getByTestId("usage-details");
    await expect(details).toContainText("Context usage unavailable");
    await expect(details).toContainText("Fixture Muse Pro");
    await expect(details).not.toContainText("Fixture Plus");
    await details.getByRole("button", { name: "Refresh usage" }).click();
    await expect(details).toContainText("61%");
    await page.screenshot({ path: testInfo.outputPath("agent.png") });
  } finally {
    await workspace.cleanup();
  }
});
