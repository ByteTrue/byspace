import { browserTest, expect, test, type Page } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import { expectComposerDraft, fillComposerDraft } from "../support/helpers/composer";
import { openAgentRoute, seedMockAgentWorkspace } from "../support/helpers/mock-agent";
import { seedWorkspace } from "../support/helpers/seed-connection";
import { getServerId } from "../support/helpers/server-id";
import { openSettingsSection } from "../support/helpers/settings";
import { expectSidebarWorkspaceSelected } from "../support/helpers/workspace-ui";

const appearanceRoute = "/settings/appearance";

async function savedTheme(page: Page) {
  return page.evaluate(
    () => JSON.parse(localStorage.getItem("@byspace:app-settings") ?? "{}").theme,
  );
}

for (const viewport of [
  { width: 1440, height: 900 },
  { width: 390, height: 844 },
]) {
  browserTest(
    `applies and saves all theme previews at ${viewport.width}px`,
    async ({ page }, testInfo) => {
      await page.setViewportSize(viewport);
      await page.emulateMedia({ colorScheme: "dark" });
      await page.addInitScript(() => {
        const key = "@byspace:app-settings";
        if (!localStorage.getItem(key)) {
          localStorage.setItem(key, JSON.stringify({ theme: "pureBlack", contentWidth: "wide" }));
        }
      });
      await page.goto(appearanceRoute);
      await expect(page.getByText("Theme", { exact: true }).first()).toBeVisible();
      await expect(page.locator("html")).toHaveClass(/theme-pure-black/);
      await page.screenshot({ path: testInfo.outputPath("initial-pure-black.png") });

      const picker = page.getByRole("radiogroup", { name: "Theme", exact: true });
      const options = picker.getByRole("radio");
      await expect(options).toHaveCount(9);
      await expect(options).toHaveText([
        "Light",
        "Dark",
        "System",
        "Zinc",
        "Midnight",
        "Claude",
        "Ghostty",
        "Nikus",
        "Pure black",
      ]);
      const pureBlack = picker.getByRole("radio", { name: "Pure black" });
      await expect(pureBlack).toBeChecked();
      const tiles = await options.evaluateAll((elements) =>
        elements.map((el) => el.getBoundingClientRect().top),
      );
      expect(tiles.filter((top) => top === tiles[0])).toHaveLength(viewport.width === 390 ? 3 : 5);
      expect(await page.locator("html").evaluate((el) => el.scrollWidth)).toBe(viewport.width);

      const nikus = picker.getByRole("radio", { name: "Nikus" });
      await expect(nikus.getByTestId("theme-preview")).toHaveCSS(
        "background-color",
        "rgb(34, 34, 34)",
      );
      await pureBlack.focus();
      await page.keyboard.down("ArrowLeft");
      await expect(nikus).toBeFocused();
      await page.keyboard.up("ArrowLeft");
      await expect(nikus).toBeChecked();
      await expect(page.locator("html")).toHaveClass(/theme-nikus/);
      await expect(page.locator("body")).toHaveCSS("background-color", "rgb(34, 34, 34)");
      await expect.poll(() => savedTheme(page)).toBe("nikus");
      await page.screenshot({ path: testInfo.outputPath("nikus-keyboard.png") });
      await page.reload();
      await expect(nikus).toBeChecked();
      await expect(page.locator("html")).toHaveClass(/theme-nikus/);
      await expect(page.getByRole("radio", { name: "Wide" })).toBeChecked();
      await page.emulateMedia({ colorScheme: "light" });
      await expect(page.locator("html")).toHaveCSS("color-scheme", "dark");
      await expect.poll(() => savedTheme(page)).toBe("nikus");

      const content =
        viewport.width === 390 ? page.locator("main > .bg-background") : page.getByRole("main");
      const settingsSidebar = page
        .locator(".bg-sidebar")
        .filter({
          has: page.getByTestId("settings-sidebar"),
        })
        .last();
      const connectionDialog = page.getByTestId("add-host-method-modal");
      async function compareSurfaces(
        label: string,
        palette: { content: string; sidebar: string; dialog: string },
      ) {
        await expect(content).toHaveCSS("background-color", palette.content);
        if (viewport.width === 390) {
          await page.getByRole("button", { name: "Back", exact: true }).click();
        }
        await expect(settingsSidebar).toHaveCSS("background-color", palette.sidebar);
        if (viewport.width === 390) {
          await page.screenshot({ path: testInfo.outputPath(`${label}-sidebar.png`) });
        }
        await page.getByTestId("settings-add-host").click();
        await expect(connectionDialog).toHaveCSS("background-color", palette.dialog);
        await expect(connectionDialog).toBeVisible();
        await page.screenshot({
          path: testInfo.outputPath(`${label}-dialog.png`),
          animations: "disabled",
        });
        await page.keyboard.press("Escape");
        await expect(connectionDialog).toBeHidden();
        if (viewport.width === 390) {
          await openSettingsSection(page, "appearance");
        }
      }
      const darkSurfaces = {
        content: "rgb(23, 23, 23)",
        sidebar: "rgb(10, 10, 10)",
        dialog: "rgb(31, 31, 31)",
      };

      const system = picker.getByRole("radio", { name: "System" });
      await system.click();
      await expect.poll(() => savedTheme(page)).toBe("auto");
      await expect(page.locator("html")).toHaveCSS("color-scheme", "light");
      await page.screenshot({ path: testInfo.outputPath("system-light.png") });
      await compareSurfaces("system-light", {
        content: "rgb(255, 255, 255)",
        sidebar: "rgb(250, 250, 250)",
        dialog: "rgb(255, 255, 255)",
      });
      await page.emulateMedia({ colorScheme: "dark" });
      await expect(page.locator("html")).toHaveCSS("color-scheme", "dark");
      await expect.poll(() => savedTheme(page)).toBe("auto");
      await page.screenshot({ path: testInfo.outputPath("system-dark.png") });
      await compareSurfaces("system-dark", darkSurfaces);
      await page.reload();
      await expect(system).toBeChecked();

      const dark = picker.getByRole("radio", { name: "Dark", exact: true });
      await dark.click();
      await expect.poll(() => savedTheme(page)).toBe("dark");
      await expect(page.locator("html")).toHaveCSS("color-scheme", "dark");
      await page.screenshot({ path: testInfo.outputPath("explicit-dark.png") });
      await compareSurfaces("explicit-dark", darkSurfaces);
      await page.emulateMedia({ colorScheme: "light" });
      await expect(page.locator("html")).toHaveCSS("color-scheme", "dark");
      await page.reload();
      await expect(dark).toBeChecked();

      for (const [label, preference, background] of [
        ["Light", "light", "rgb(255, 255, 255)"],
        ["Zinc", "zinc", "rgb(24, 24, 27)"],
        ["Midnight", "midnight", "rgb(22, 24, 32)"],
        ["Claude", "claude", "rgb(31, 31, 30)"],
        ["Ghostty", "ghostty", "rgb(40, 44, 52)"],
        ["Pure black", "pureBlack", "rgb(0, 0, 0)"],
      ]) {
        const option = picker.getByRole("radio", { name: label, exact: true });
        await expect(option.getByTestId("theme-preview")).toHaveCSS("background-color", background);
        await option.click();
        await expect(option).toBeChecked();
        await expect(page.locator("body")).toHaveCSS("background-color", background);
        await expect.poll(() => savedTheme(page)).toBe(preference);
      }
    },
  );
}

test("System and explicit Dark use the same workspace surfaces and keep the chat draft", async ({
  page,
}, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.emulateMedia({ colorScheme: "dark" });
  const agent = await seedMockAgentWorkspace({
    repoPrefix: "theme-workspace-",
    title: "Theme check",
  });
  try {
    await openAgentRoute(page, agent);
    await testInfo.attach("workspace-route", {
      body: new URL(page.url()).pathname,
      contentType: "text/plain",
    });
    const workspace = page.getByRole("main");
    const sidebar = page.locator('[data-slot="sidebar-inner"]');
    await fillComposerDraft(page, "Theme preview draft");
    await expect(workspace).toHaveCSS("background-color", "rgb(23, 23, 23)");
    await expect(sidebar).toHaveCSS("background-color", "rgb(10, 10, 10)");
    await page.screenshot({ path: testInfo.outputPath("workspace-system-dark.png") });

    await page.keyboard.press("ControlOrMeta+Comma");
    await openSettingsSection(page, "appearance");
    await page
      .getByRole("radiogroup", { name: "Theme", exact: true })
      .getByRole("radio", { name: "Dark", exact: true })
      .click();
    await expect.poll(() => savedTheme(page)).toBe("dark");
    await page.keyboard.press("ControlOrMeta+Comma");
    await expectComposerDraft(page, "Theme preview draft");
    await expect(workspace).toHaveCSS("background-color", "rgb(23, 23, 23)");
    await expect(sidebar).toHaveCSS("background-color", "rgb(10, 10, 10)");
    await page.screenshot({ path: testInfo.outputPath("workspace-explicit-dark.png") });
  } finally {
    await agent.cleanup();
  }
});

test("keeps the selected workspace visible in Light", async ({ page }, testInfo) => {
  const workspace = await seedWorkspace({
    repoPrefix: "light-selected-workspace-",
  });

  try {
    await page.addInitScript(() => {
      localStorage.setItem("@byspace:app-settings", JSON.stringify({ theme: "light" }));
    });
    await gotoAppShell(page);

    const row = page.getByTestId(`sidebar-workspace-row-${getServerId()}:${workspace.workspaceId}`);
    await expect(row).toBeVisible({ timeout: 30_000 });
    await row.click();

    await expectSidebarWorkspaceSelected({
      page,
      serverId: getServerId(),
      workspaceId: workspace.workspaceId,
    });
    // Selection is a 2px leading bar, not a fill (the row still carries hover's tint from the
    // click). The bar is the ::before of shadcn's SidebarMenuButton.
    await expect
      .poll(() => row.evaluate((el) => getComputedStyle(el, "::before").opacity))
      .toBe("1");
    await page.screenshot({
      path: testInfo.outputPath("light-selected-workspace.png"),
      fullPage: true,
    });
  } finally {
    await workspace.cleanup();
  }
});

test("keeps the selected workspace visible in Pure black", async ({ page }, testInfo) => {
  const workspace = await seedWorkspace({
    repoPrefix: "pure-black-selected-workspace-",
  });

  try {
    await page.addInitScript(() => {
      localStorage.setItem("@byspace:app-settings", JSON.stringify({ theme: "pureBlack" }));
    });
    await gotoAppShell(page);

    const row = page.getByTestId(`sidebar-workspace-row-${getServerId()}:${workspace.workspaceId}`);
    await expect(row).toBeVisible({ timeout: 30_000 });
    await row.click();

    await expectSidebarWorkspaceSelected({
      page,
      serverId: getServerId(),
      workspaceId: workspace.workspaceId,
    });
    await expect
      .poll(() => row.evaluate((el) => getComputedStyle(el, "::before").opacity))
      .toBe("1");
    await page.screenshot({
      path: testInfo.outputPath("pure-black-selected-workspace.png"),
      fullPage: true,
    });
  } finally {
    await workspace.cleanup();
  }
});

test("applies the interface font size to settings text", async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem("@byspace:app-settings", JSON.stringify({ uiBaseFontSize: 21 }));
  });
  await page.goto("/settings");
  await expect(page.getByTestId("settings-sidebar")).toBeVisible();
  await openSettingsSection(page, "appearance");

  const sectionTitle = page.getByText("Theme", { exact: true }).first();
  await expect(sectionTitle).toHaveCSS("font-size", "18px");

  const interfaceSizeInput = page.getByLabel("Interface font size");
  const contentSizeInput = page.getByLabel("Content font size");
  await expect(interfaceSizeInput).toHaveValue("21");
  // Content font size is an independent setting (default 15): seeding the interface size must
  // not move it, and changing the interface size below must leave it alone.
  await expect(contentSizeInput).toHaveValue("15");
  await interfaceSizeInput.fill("12");
  await interfaceSizeInput.press("Tab");

  await expect(interfaceSizeInput).toHaveValue("12");
  await expect(contentSizeInput).toHaveValue("15");
  await expect(sectionTitle).toHaveCSS("font-size", "10px");
});
