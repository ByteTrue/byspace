import { writeFile } from "node:fs/promises";
import type { Locator } from "@playwright/test";
import { expect, test, type Page } from "../support/fixtures";
import { expectComposerVisible } from "../support/helpers/composer";
import { openAgentRoute, seedMockAgentWorkspace } from "../support/helpers/mock-agent";
import { BOTTOM_SHEET_HANDLE } from "../support/helpers/app";

async function captureProviderOverlayFailure(page: Page): Promise<void> {
  // Capture the assertion state before project cleanup can replace the failing UI.
  const screenshotPath = test.info().outputPath("overlay-before-cleanup.png");
  const accessibilityPath = test.info().outputPath("overlay-accessibility-before-cleanup.txt");
  const focusPath = test.info().outputPath("overlay-focus-before-cleanup.json");
  await Promise.allSettled([
    page
      .screenshot({ path: screenshotPath })
      .then(() =>
        test
          .info()
          .attach("overlay-before-cleanup", { path: screenshotPath, contentType: "image/png" }),
      ),
    page
      .locator("body")
      .ariaSnapshot()
      .then(async (body) => {
        await writeFile(accessibilityPath, body);
        return test.info().attach("overlay-accessibility-before-cleanup", {
          path: accessibilityPath,
          contentType: "text/plain",
        });
      }),
    page
      .evaluate(() => ({
        focused: document.activeElement?.outerHTML,
        selectors: Array.from(
          document.querySelectorAll(
            '[data-testid="combobox-desktop-container"], [data-testid="agent-controls-model-sheet"], [data-testid="provider-detail-sheet"]',
          ),
        ).map((element) => ({
          testId: element.getAttribute("data-testid"),
          containsFocus: element.contains(document.activeElement),
          text: element.textContent,
        })),
      }))
      .then(async (state) => {
        await writeFile(focusPath, JSON.stringify(state));
        return test.info().attach("overlay-focus-before-cleanup", {
          path: focusPath,
          contentType: "application/json",
        });
      }),
  ]);
}

const MOBILE_VIEWPORT = { width: 390, height: 844 };

test.use({
  e2eDaemonConfig: {
    version: 1,
    daemon: {
      update: { autoCheck: false, autoDownload: false, idleAutoRestart: false },
      relay: { enabled: false },
      tunnel: { enabled: false },
    },
  },
});

async function openMockAgentAtMobileBreakpoint(page: Page) {
  await page.setViewportSize(MOBILE_VIEWPORT);
  const session = await seedMockAgentWorkspace({
    repoPrefix: "provider-sheet-stack-",
    title: "Provider sheet stack e2e",
  });
  await openAgentRoute(page, session);
  await expectComposerVisible(page);
  await expect(page.getByRole("button", { name: /Select model/ })).toBeVisible({
    timeout: 30_000,
  });
  return session;
}

async function openProviderSettingsFromModelSelector(page: Page) {
  await page.getByRole("button", { name: /Select model/ }).click();
  const configuration = page.getByTestId("agent-controls-model-sheet");
  await expect(configuration).toBeVisible({ timeout: 10_000 });
  await page.getByTestId("agent-controls-model").click();

  await expect(page.getByTestId("model-search-all-input")).toBeVisible({ timeout: 10_000 });
  await expect(page.getByRole("button", { name: /Open .* settings/ })).toBeVisible();

  await page.getByRole("button", { name: /Open .* settings/ }).click();
  await expect(page.getByTestId("provider-detail-sheet")).toBeVisible({ timeout: 10_000 });
}

async function expectModelBrowserVisible(page: Page) {
  await expect(page.getByTestId("model-search-all-input")).toBeVisible({ timeout: 10_000 });
  await expect(page.getByRole("button", { name: /Open .* settings/ })).toBeVisible();
}

async function closeTopSheet(page: Page) {
  const closeTarget = page.getByRole("button", { name: "Close", exact: true }).last();
  if (await closeTarget.isVisible().catch(() => false)) {
    await closeTarget.click({ force: true });
    return;
  }

  const handle = page.locator(BOTTOM_SHEET_HANDLE).last();
  const handleBox = await handle.boundingBox();
  if (!handleBox) {
    throw new Error("Bottom sheet handle was not measurable");
  }
  const startX = handleBox.x + handleBox.width / 2;
  const startY = handleBox.y + handleBox.height / 2;
  await page.mouse.move(startX, startY);
  await page.mouse.down();
  await page.mouse.move(startX, startY + 400, { steps: 8 });
  await page.mouse.up();
}

// A dialog closes from its Close button; a phone's drawer has none.
async function closeSheetByHeaderButton(page: Page, testId: string) {
  const sheet = page.getByTestId(testId);
  const close = sheet.getByRole("button", { name: "Close", exact: true });
  if (await close.isVisible().catch(() => false)) {
    await close.click();
  } else {
    // A phone's drawer has no Close button; Escape closes the top one only, once it has slid in.
    // An Escape during the slide-in reaches the drawer under it too: the new drawer has not yet
    // registered as the top layer.
    await sheet.evaluate(waitForAnimations);
    await page.keyboard.press("Escape");
  }
  await expect(sheet).not.toBeVisible({ timeout: 10_000 });
}

async function expectOverlayAbove(page: Page, frontTestId: string, backTestId: string) {
  // Polled: the dialog is still zooming in when it first becomes visible.
  await expect.poll(() => isOverlayAbove(page, frontTestId, backTestId)).toBe(true);
}

async function isOverlayAbove(page: Page, frontTestId: string, backTestId: string) {
  return page.evaluate(
    ({ frontTestId: frontId, backTestId: backId }) => {
      const front = document.querySelector(`[data-testid="${frontId}"]`);
      const back = document.querySelector(`[data-testid="${backId}"]`);
      if (!(front instanceof HTMLElement) || !(back instanceof HTMLElement)) return false;

      const frontRect = front.getBoundingClientRect();
      const backRect = back.getBoundingClientRect();
      const left = Math.max(frontRect.left, backRect.left);
      const right = Math.min(frontRect.right, backRect.right);
      const top = Math.max(frontRect.top, backRect.top);
      const bottom = Math.min(frontRect.bottom, backRect.bottom);
      if (left >= right || top >= bottom) return false;

      const topElement = document.elementFromPoint((left + right) / 2, (top + bottom) / 2);
      return topElement != null && front.contains(topElement);
    },
    { frontTestId, backTestId },
  );
}

async function hasFocusWithin(locator: Locator): Promise<boolean> {
  return locator.evaluate((element) => element.contains(document.activeElement));
}

async function expectProviderSettingsVisible(page: Page) {
  await expect(page.getByTestId("provider-detail-sheet")).toBeVisible({ timeout: 10_000 });
  await expect(page.getByRole("button", { name: "Add model" })).toBeVisible();
  await expect(page.getByTestId("provider-open-diagnostic")).toBeVisible();
}

async function exerciseProviderSettingsStack(page: Page) {
  await expectProviderSettingsVisible(page);

  await page.getByRole("button", { name: "Add model" }).click();
  await expect(page.getByTestId("add-custom-model-sheet")).toBeVisible({ timeout: 10_000 });
  await closeSheetByHeaderButton(page, "add-custom-model-sheet");
  await expect(page.getByPlaceholder("e.g. openai/gpt-5")).not.toBeVisible({ timeout: 10_000 });
  await expectProviderSettingsVisible(page);

  await page.getByTestId("provider-open-diagnostic").click();
  await expect(page.getByTestId("provider-diagnostic-sheet")).toBeVisible({ timeout: 10_000 });
  await page.getByRole("button", { name: /Refresh diagnostic/ }).click();
  await expect(page.getByTestId("provider-diagnostic-sheet")).toBeVisible({ timeout: 10_000 });
  await closeSheetByHeaderButton(page, "provider-diagnostic-sheet");
  await expectProviderSettingsVisible(page);

  await page.getByTestId("provider-refresh").first().click();
  await expectProviderSettingsVisible(page);
}

// Both run in the page (locator.evaluate), so each stands alone. A cancelled animation rejects
// `finished`; that one is over too.
function waitForAnimations(element: Element): Promise<unknown> {
  return Promise.all(
    element.getAnimations().map((animation) => animation.finished.catch(() => undefined)),
  );
}

function waitForDialogAnimations(element: Element): Promise<unknown> {
  const dialog = element.closest('[role="dialog"]') ?? element;
  return Promise.all(
    dialog.getAnimations().map((animation) => animation.finished.catch(() => undefined)),
  );
}

test.describe("provider settings overlay stack", () => {
  test("provider settings covers the desktop model selector without closing it", async ({
    page,
  }) => {
    const session = await seedMockAgentWorkspace({
      repoPrefix: "provider-modal-layer-",
      title: "Provider modal layer e2e",
    });

    try {
      await openAgentRoute(page, session);
      await expectComposerVisible(page);

      await page.getByRole("button", { name: /Select model/ }).click();
      const selector = page.getByTestId("combobox-desktop-container");
      await expect(selector).toBeVisible({ timeout: 10_000 });
      const searchInput = page.getByRole("textbox", { name: /search models/i });
      await expect(searchInput).toBeFocused();
      await page.keyboard.press("Shift+Tab");
      await expect.poll(() => hasFocusWithin(selector)).toBe(true);

      await page.keyboard.press("Shift+?");
      const shortcuts = page.getByTestId("keyboard-shortcuts-dialog");
      await expect(shortcuts).toBeVisible({ timeout: 10_000 });
      await expect(page.getByPlaceholder("Search shortcuts")).toBeFocused();
      await page.keyboard.press("Escape");
      await expect(shortcuts).not.toBeVisible({ timeout: 10_000 });
      await expect(selector).toBeVisible();

      await page.keyboard.press("ControlOrMeta+K");
      const commandCenter = page.getByTestId("command-center-panel");
      await expect(commandCenter).toBeVisible({ timeout: 10_000 });
      await expect(commandCenter.getByTestId("command-center-input")).toBeFocused();
      // Escape once the dialog has finished opening, as a person's would land.
      await commandCenter.evaluate(waitForDialogAnimations);
      await page.keyboard.press("Escape");
      await expect(commandCenter).not.toBeVisible({ timeout: 10_000 });
      await expect(selector).toBeVisible();

      await page.keyboard.press("ControlOrMeta+K");
      await expect(commandCenter).toBeVisible({ timeout: 10_000 });
      await commandCenter.getByTestId("command-center-input").fill("add project");
      await commandCenter.getByText("Add project", { exact: true }).click();
      const addProject = page.getByTestId("add-project-flow");
      await expect(addProject).toBeVisible({ timeout: 10_000 });
      await page.keyboard.press("Escape");
      await expect(addProject).not.toBeVisible({ timeout: 10_000 });
      await expect(selector).toBeVisible();

      const settingsButton = page.getByTestId("selector-header-settings-mock");
      await settingsButton.click();

      const settings = page.getByTestId("provider-detail-sheet");
      await expect(settings).toBeVisible({ timeout: 10_000 });
      await expectOverlayAbove(page, "provider-detail-sheet", "combobox-desktop-container");

      await page.keyboard.press("Escape");
      await expect(settings).not.toBeVisible({ timeout: 10_000 });
      await expect(selector).toBeVisible();
      await expect(settingsButton).toBeFocused();
    } catch (error) {
      await captureProviderOverlayFailure(page);
      throw error;
    } finally {
      await session.cleanup();
    }
  });

  test("provider settings and children close back through the model browser to configuration", async ({
    page,
  }) => {
    test.setTimeout(180_000);

    const session = await openMockAgentAtMobileBreakpoint(page);

    try {
      await openProviderSettingsFromModelSelector(page);
      await exerciseProviderSettingsStack(page);
      await closeSheetByHeaderButton(page, "provider-detail-sheet");

      await expectModelBrowserVisible(page);
      await page.getByRole("button", { name: /Open .* settings/ }).click();
      await expect(page.getByTestId("provider-detail-sheet")).toBeVisible({ timeout: 10_000 });
      await exerciseProviderSettingsStack(page);
      await closeSheetByHeaderButton(page, "provider-detail-sheet");

      await expectModelBrowserVisible(page);
      await page.keyboard.press("Escape");
      await expect(page.getByTestId("model-search-all-input")).not.toBeVisible();
      await expect(page.getByTestId("agent-controls-settings-list")).toBeVisible();
      await expect(page.getByTestId("agent-controls-model-sheet")).toBeVisible();
      await closeTopSheet(page);
      await expect(page.getByTestId("agent-controls-model-sheet")).not.toBeVisible({
        timeout: 10_000,
      });
    } catch (error) {
      await captureProviderOverlayFailure(page);
      throw error;
    } finally {
      await session.cleanup();
    }
  });
});
