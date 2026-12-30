import { expect, test } from "@playwright/test";
import { wsRoutePatternForPort } from "../support/helpers/daemon-port";

test.use({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true });

test.beforeEach(async ({ page }) => {
  await page.routeWebSocket(wsRoutePatternForPort("6777"), (socket) => socket.close());
});

test("Direct connection keeps Close above the scrolling compact form and restores focus", async ({
  page,
}) => {
  await page.goto("/welcome");
  const opener = page.getByTestId("welcome-direct-connection");
  await opener.focus();
  await opener.tap();

  const modal = page.getByRole("dialog", { name: "Direct connection" });
  const close = modal.getByRole("button", { name: "Close", exact: true });
  await expect(close).toBeInViewport({ ratio: 1, timeout: 4000 });
  const sheetHeight = await modal.evaluate((element) => element.getBoundingClientRect().height);
  expect(sheetHeight).toBeGreaterThanOrEqual(844 * 0.79);

  const host = modal.getByRole("textbox", { name: "Host", exact: true });
  await host.tap();
  await expect(host).toBeFocused();
  await host.fill("127.0.0.1");
  await modal.getByRole("tab", { name: "URI" }).tap();
  await expect(modal.getByRole("textbox", { name: "Connection URI" })).toHaveValue(
    "tcp://127.0.0.1:6777",
  );
  await modal.getByRole("tab", { name: "Form" }).tap();

  const password = modal.getByLabel("Password", { exact: true });
  await password.tap();
  await password.fill("disposable-draft");
  await expect(password).toBeFocused();
  await page.setViewportSize({ width: 390, height: 365 });
  await password.scrollIntoViewIfNeeded();
  await expect(close).toBeInViewport({ ratio: 1 });
  await close.tap();
  await expect(modal).toBeHidden();
  await expect(opener).toBeFocused();

  await page.setViewportSize({ width: 390, height: 844 });
  await opener.tap();
  await expect(host).toHaveValue("");
  await expect(password).toHaveValue("");
});

test("Back from a focused Direct connection draft returns to Add connection", async ({ page }) => {
  await page.goto("/welcome");
  await page.getByTestId("welcome-open-settings").tap();
  const addHost = page.getByTestId("settings-add-host");
  await addHost.focus();
  await addHost.tap();

  const direct = page.getByTestId("add-host-method-direct");
  await direct.tap();
  const modal = page.getByRole("dialog", { name: "Direct connection" });
  const host = modal.getByRole("textbox", { name: "Host", exact: true });
  await host.tap();
  await host.fill("127.0.0.1");
  await expect(host).toBeFocused();

  await page.setViewportSize({ width: 390, height: 365 });
  const back = modal.getByRole("button", { name: "Back", exact: true });
  await expect(back).toBeInViewport({ ratio: 1 });
  await back.tap();
  await expect(modal).toBeHidden();
  await expect(direct).toBeFocused();

  await page.setViewportSize({ width: 390, height: 844 });
  await direct.tap();
  await expect(host).toHaveValue("");
  await modal.getByRole("button", { name: "Close", exact: true }).tap();
  await expect(modal).toBeHidden();
  await expect(addHost).toBeFocused();
});
