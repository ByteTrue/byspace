import { expect, test as base } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import {
  addConnectedHostAndReload,
  chooseHostBadgeDisplay,
  chooseHostColor,
  chooseHostIcon,
  expectHostAppearancePreview,
  expectHostBadgeIconOnly,
  expectHostBadgeName,
  expectHostBadgeTinted,
  expectNoHostBadge,
  leaveHostAppearanceSettings,
  openHostAppearanceSettings,
  reloadPreservingHostRegistry,
  renameHostFromSettings,
  waitForConnectedHost,
} from "../support/helpers/hosts";
import {
  type IsolatedHostDaemon,
  startIsolatedHostDaemon,
} from "../support/helpers/isolated-host-daemon";
import { seedWorkspace, type SeededWorkspace } from "../support/helpers/seed-connection";
import { getServerId } from "../support/helpers/server-id";
import { clickSettingsBackToWorkspace } from "../support/helpers/settings";
import { waitForSidebarHydration } from "../support/helpers/workspace-ui";

const PRIMARY_HOST_LABEL = "Primary Host";
const SECONDARY_HOST_LABEL = "Secondary Host";

interface TwoHostSidebar {
  primaryServerId: string;
  primaryWorkspaceId: string;
  singleHostWorkspaceId: string;
  secondaryServerId: string;
  secondaryWorkspaceId: string;
}

const SHARED_PROJECT_ORIGIN = "https://github.com/byspace/host-appearance.git";
const SINGLE_HOST_PROJECT_ORIGIN = "https://github.com/byspace/host-appearance-single.git";

// Two real daemons with the same synthetic origin exercise project-scoped automatic labels. A
// separate project on the primary host proves that another project's host does not trigger it.
const test = base.extend<{ twoHostSidebar: TwoHostSidebar }>({
  twoHostSidebar: async ({ page }, provide) => {
    const secondaryHost: IsolatedHostDaemon = await startIsolatedHostDaemon(
      "host-appearance-secondary",
    );
    let primary: SeededWorkspace | null = null;
    let singleHost: SeededWorkspace | null = null;
    let secondary: SeededWorkspace | null = null;

    try {
      primary = await seedWorkspace({
        repoPrefix: "host-appearance-primary-",
        repo: { originUrl: SHARED_PROJECT_ORIGIN },
      });
      singleHost = await seedWorkspace({
        repoPrefix: "host-appearance-single-",
        repo: { originUrl: SINGLE_HOST_PROJECT_ORIGIN },
      });
      secondary = await seedWorkspace({
        repoPrefix: "host-appearance-secondary-",
        port: secondaryHost.port,
        repo: { originUrl: SHARED_PROJECT_ORIGIN },
      });

      await gotoAppShell(page);
      await addConnectedHostAndReload(page, {
        serverId: secondaryHost.serverId,
        label: SECONDARY_HOST_LABEL,
        port: secondaryHost.port,
        primaryLabel: PRIMARY_HOST_LABEL,
      });
      await waitForConnectedHost(page, {
        serverId: secondaryHost.serverId,
        endpoint: `localhost:${secondaryHost.port}`,
      });
      await waitForSidebarHydration(page);

      await provide({
        primaryServerId: getServerId(),
        primaryWorkspaceId: primary.workspaceId,
        singleHostWorkspaceId: singleHost.workspaceId,
        secondaryServerId: secondaryHost.serverId,
        secondaryWorkspaceId: secondary.workspaceId,
      });
    } finally {
      await primary?.cleanup().catch(() => undefined);
      await singleHost?.cleanup().catch(() => undefined);
      await secondary?.cleanup().catch(() => undefined);
      await secondaryHost.close().catch(() => undefined);
    }
  },
});

test.describe("Host appearance", () => {
  test.describe.configure({ timeout: 180_000 });

  test("automatic badges are scoped to each project", async ({
    page,
    twoHostSidebar,
  }, testInfo) => {
    const expectAutomaticBadgeContract = async () => {
      await expectHostBadgeName(page, {
        serverId: twoHostSidebar.primaryServerId,
        workspaceId: twoHostSidebar.primaryWorkspaceId,
        hostName: PRIMARY_HOST_LABEL,
      });
      await expectHostBadgeName(page, {
        serverId: twoHostSidebar.secondaryServerId,
        workspaceId: twoHostSidebar.secondaryWorkspaceId,
        hostName: SECONDARY_HOST_LABEL,
      });
      await expectNoHostBadge(page, {
        serverId: twoHostSidebar.primaryServerId,
        workspaceId: twoHostSidebar.singleHostWorkspaceId,
        hostName: PRIMARY_HOST_LABEL,
      });
    };

    await expectAutomaticBadgeContract();
    await page.screenshot({ path: testInfo.outputPath("automatic-project-host-badges.png") });
  });

  test("renaming a host renames its sidebar badge", async ({ page, twoHostSidebar }) => {
    const badge = {
      serverId: twoHostSidebar.secondaryServerId,
      workspaceId: twoHostSidebar.secondaryWorkspaceId,
    };
    await expectHostBadgeName(page, { ...badge, hostName: SECONDARY_HOST_LABEL });

    await openHostAppearanceSettings(page, twoHostSidebar.secondaryServerId);
    await renameHostFromSettings(page, "Build Box");
    await leaveHostAppearanceSettings(page);

    await expectHostBadgeName(page, { ...badge, hostName: "Build Box" });
  });

  test("host names use the available metadata width", async ({ page, twoHostSidebar }) => {
    // Long enough to pass the old 96px cap, short enough for shadcn's 16rem sidebar on Linux fonts.
    const hostName = "Developer MacBook Pro";
    const workspaceKey = `${twoHostSidebar.secondaryServerId}:${twoHostSidebar.secondaryWorkspaceId}`;

    await openHostAppearanceSettings(page, twoHostSidebar.secondaryServerId);
    await renameHostFromSettings(page, hostName);
    await leaveHostAppearanceSettings(page);

    const row = page.getByTestId(`sidebar-workspace-row-${workspaceKey}`);
    const badge = row.getByTestId(`host-badge-${twoHostSidebar.secondaryServerId}`);
    await expect(badge).toHaveText(hostName);
    const [badgeBox, rowBox] = await Promise.all([badge.boundingBox(), row.boundingBox()]);

    expect(badgeBox).not.toBeNull();
    expect(rowBox).not.toBeNull();
    expect(badgeBox!.width).toBeGreaterThan(96);
    expect(badgeBox!.x + badgeBox!.width).toBeLessThanOrEqual(rowBox!.x + rowBox!.width);
    const labelWidths = await badge.getByText(hostName, { exact: true }).evaluate((label) => ({
      clientWidth: label.clientWidth,
      scrollWidth: label.scrollWidth,
    }));
    expect(labelWidths.scrollWidth).toBeLessThanOrEqual(labelWidths.clientWidth);
  });

  test("picking a color identifies the badge", async ({ page, twoHostSidebar }) => {
    const badge = {
      serverId: twoHostSidebar.secondaryServerId,
      workspaceId: twoHostSidebar.secondaryWorkspaceId,
      hostName: SECONDARY_HOST_LABEL,
    };

    await openHostAppearanceSettings(page, twoHostSidebar.secondaryServerId);
    await chooseHostColor(page, "Teal");
    await leaveHostAppearanceSettings(page);

    await expectHostBadgeTinted(page, { ...badge, color: "teal" });
  });

  test("icon only keeps the badge and drops the name", async ({ page, twoHostSidebar }) => {
    const badge = {
      serverId: twoHostSidebar.secondaryServerId,
      workspaceId: twoHostSidebar.secondaryWorkspaceId,
      hostName: SECONDARY_HOST_LABEL,
    };

    await openHostAppearanceSettings(page, twoHostSidebar.secondaryServerId);
    await chooseHostBadgeDisplay(page, "Icon only");
    await leaveHostAppearanceSettings(page);

    await expectHostBadgeIconOnly(page, badge);
  });

  test("hiding one host leaves the other host's badge visible", async ({
    page,
    twoHostSidebar,
  }) => {
    await openHostAppearanceSettings(page, twoHostSidebar.secondaryServerId);
    await chooseHostBadgeDisplay(page, "Hidden");
    await leaveHostAppearanceSettings(page);

    await expectNoHostBadge(page, {
      serverId: twoHostSidebar.secondaryServerId,
      workspaceId: twoHostSidebar.secondaryWorkspaceId,
      hostName: SECONDARY_HOST_LABEL,
    });
    await expectHostBadgeName(page, {
      serverId: twoHostSidebar.primaryServerId,
      workspaceId: twoHostSidebar.primaryWorkspaceId,
      hostName: PRIMARY_HOST_LABEL,
    });
  });

  test("an icon override and its reset survive reconnecting to the same host", async ({
    page,
    twoHostSidebar,
  }, testInfo) => {
    const serverId = twoHostSidebar.secondaryServerId;
    const icon = page.getByTestId("host-appearance-icon");
    const reopen = async () => {
      await leaveHostAppearanceSettings(page);
      await reloadPreservingHostRegistry(page);
      await waitForSidebarHydration(page);
      await openHostAppearanceSettings(page, serverId);
    };
    await openHostAppearanceSettings(page, serverId);
    await expect(icon).toHaveText(/^Auto\b/);
    await chooseHostColor(page, "Amber");
    await chooseHostIcon(page, "Cloud");
    await expect(icon).toHaveText("Cloud");
    await reopen();
    await expect(icon).toHaveText("Cloud");
    await page.screenshot({ path: testInfo.outputPath("host-icon-override.png") });

    await chooseHostIcon(page, /^Auto\b/);
    await expect(icon).toHaveText(/^Auto\b/);
    await reopen();
    await expect(icon).toHaveText(/^Auto\b/);
    // Losing the whole appearance record would also restore Auto, but would lose the color.
    await expect(page.getByRole("button", { name: "Color, Amber" })).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("host-icon-automatic.png") });
  });

  test("a failed icon write keeps the old selection and can be retried", async ({
    page,
    twoHostSidebar,
  }) => {
    await openHostAppearanceSettings(page, twoHostSidebar.secondaryServerId);
    await chooseHostColor(page, "Amber");
    const icon = page.getByTestId("host-appearance-icon");
    await expect(icon).toHaveText(/^Auto\b/);
    // Fill this test origin's real storage, without replacing the API or the app's writer.
    const keys = await page.evaluate(() => {
      const added: string[] = [];
      for (let size = 2 ** 23; size >= 1; size /= 2) {
        const key = `quota-${size}`;
        try {
          localStorage.setItem(key, "x".repeat(size));
          added.push(key);
        } catch (error) {
          if (!(error instanceof DOMException && error.name === "QuotaExceededError")) throw error;
        }
      }
      return added;
    });
    try {
      await chooseHostIcon(page, "Workstation");
      await expect(page.getByText("Unable to save", { exact: true })).toBeVisible();
      await expect(icon).toHaveText(/^Auto\b/);
    } finally {
      await page.evaluate((added) => {
        for (const key of added) localStorage.removeItem(key);
      }, keys);
    }
    await chooseHostIcon(page, "Workstation");
    await expect(icon).toHaveText("Workstation");
  });

  test("name, color, and display survive a reload", async ({ page, twoHostSidebar }) => {
    await openHostAppearanceSettings(page, twoHostSidebar.secondaryServerId);
    await renameHostFromSettings(page, "Build Box");
    await chooseHostColor(page, "Amber");
    await chooseHostBadgeDisplay(page, "Icon only");
    await leaveHostAppearanceSettings(page);

    await reloadPreservingHostRegistry(page);
    await waitForSidebarHydration(page);

    await expectHostBadgeIconOnly(page, {
      serverId: twoHostSidebar.secondaryServerId,
      workspaceId: twoHostSidebar.secondaryWorkspaceId,
      hostName: "Build Box",
    });
  });

  test("the settings preview shows the badge as configured", async ({ page, twoHostSidebar }) => {
    await openHostAppearanceSettings(page, twoHostSidebar.secondaryServerId);
    await expect(
      page
        .getByTestId("host-appearance-preview")
        .getByTestId(`host-badge-${twoHostSidebar.secondaryServerId}`),
    ).toHaveText(SECONDARY_HOST_LABEL);

    await renameHostFromSettings(page, "Build Box");
    await chooseHostColor(page, "Emerald");
    await chooseHostBadgeDisplay(page, "Name");

    await expectHostAppearancePreview(page, {
      serverId: twoHostSidebar.secondaryServerId,
      hostName: "Build Box",
      color: "emerald",
    });
  });
});

base(
  "activates Add host from the sidebar host picker via click and Arrow+Enter",
  async ({ page }) => {
    await gotoAppShell(page);
    const trigger = page.getByTestId("sidebar-hosts-trigger");
    await expect(trigger).toBeVisible();

    const directConnectionOption = page.getByRole("button", {
      name: "Direct connection",
      exact: true,
    });
    await trigger.click();
    const addHostOption = page.getByRole("option", { name: "Add host", exact: true });
    await expect(addHostOption).toBeVisible();
    await addHostOption.click();
    await expect(directConnectionOption).toBeVisible();
    await directConnectionOption.click();
    await expect(page.getByText("Add connection", { exact: true })).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(directConnectionOption).toBeHidden();
    await clickSettingsBackToWorkspace(page);

    await trigger.click();
    await expect(addHostOption).toBeVisible();
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("ArrowDown");
    await page.keyboard.press("Enter");
    await expect(directConnectionOption).toBeVisible();
  },
);
