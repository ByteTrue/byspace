import { expect, test } from "../support/fixtures";
import { gotoAppShell } from "../support/helpers/app";
import { openCommandCenter } from "../support/helpers/command-center";

test.use({ viewport: { width: 412, height: 811 }, isMobile: true, hasTouch: true });

test("compact Search fits above the keyboard with its last action reachable", async ({ page }) => {
  await gotoAppShell(page);
  await page.getByRole("button", { name: "Open menu", exact: true }).click();
  const panel = await openCommandCenter(page);
  await expect(panel.getByTestId("command-center-input")).toBeFocused();
  // Desktop Chromium doesn't show an IME. Check the browser policy and replay Gboard's resize.
  await expect(page.locator('meta[name="viewport"]')).toHaveAttribute(
    "content",
    /interactive-widget=resizes-content/,
  );
  await page.setViewportSize({ width: 412, height: 451 });
  await expect(page.getByRole("dialog")).toBeInViewport({ ratio: 1 });
  const last = panel.getByRole("option").last();
  await last.scrollIntoViewIfNeeded();
  await expect(last).toBeInViewport({ ratio: 1 });
  await expect(panel.getByTestId("command-center-input")).toBeInViewport({ ratio: 1 });
});

test("a system close request dismisses Search without navigating", async ({ page }) => {
  // Replay the native close request independently of Radix's Escape key handling.
  await page.addInitScript(() => {
    class Watcher extends EventTarget {
      constructor() {
        super();
        window.addEventListener("system-back", this.close);
      }
      close = () => {
        this.destroy();
        this.dispatchEvent(new Event("close"));
      };
      destroy() {
        window.removeEventListener("system-back", this.close);
      }
    }
    Object.defineProperty(window, "CloseWatcher", { value: Watcher });
  });
  await gotoAppShell(page);
  await page.getByRole("button", { name: "Open menu", exact: true }).click();
  const url = page.url();
  const panel = await openCommandCenter(page);
  await page.evaluate(() => window.dispatchEvent(new Event("system-back")));
  await expect(panel).toBeHidden();
  await expect(page).toHaveURL(url);
});
