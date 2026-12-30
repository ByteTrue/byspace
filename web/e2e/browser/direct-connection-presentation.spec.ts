import { expect, test } from "@playwright/test";
import { wsRoutePatternForPort } from "../support/helpers/daemon-port";

test.use({ viewport: { width: 1440, height: 900 } });

test.beforeEach(async ({ page }) => {
  await page.routeWebSocket(wsRoutePatternForPort("6777"), (socket) => socket.close());
});

test("Direct connection has a full-width keyboard-operable Form and URI selector", async ({
  page,
}) => {
  await page.goto("/welcome");
  await page.getByTestId("welcome-direct-connection").click();

  const modal = page.getByRole("dialog", { name: "Direct connection" });
  const form = modal.getByRole("tab", { name: "Form", selected: true });
  const uri = modal.getByRole("tab", { name: "URI" });
  const connect = modal.getByRole("button", { name: "Connect", exact: true });
  const host = modal.getByRole("textbox", { name: "Host", exact: true });
  const port = modal.getByRole("textbox", { name: "Port", exact: true });
  // Wait for the opening zoom to settle before reading viewport coordinates.
  await modal.scrollIntoViewIfNeeded();
  const selector = await modal.getByRole("tablist").boundingBox();
  const hostBox = await host.boundingBox();
  const portBox = await port.boundingBox();
  expect(selector!.x).toBeCloseTo(hostBox!.x, 0);
  expect(selector!.x + selector!.width).toBeCloseTo(portBox!.x + portBox!.width, 0);

  await host.fill("127.0.0.1");
  await port.fill("16419");
  await modal.getByRole("checkbox", { name: "Use SSL" }).check();
  const connectY = (await connect.boundingBox())!.y;
  await form.press("ArrowRight");

  await expect(uri).toBeFocused();
  await expect(uri).toHaveAttribute("aria-selected", "true");
  await expect(modal.getByRole("textbox", { name: "Connection URI" })).toHaveValue(
    "tcp://127.0.0.1:16419?ssl=true",
  );

  expect((await connect.boundingBox())!.y).toBeCloseTo(connectY, 0);

  await uri.press("ArrowLeft");
  await expect(form).toBeFocused();
  await expect(host).toHaveValue("127.0.0.1");
  await expect(port).toHaveValue("16419");
  await expect(modal.getByRole("checkbox", { name: "Use SSL" })).toBeChecked();

  await port.fill("65536");
  await connect.click();
  await expect(modal.getByText("Port must be between 1 and 65535")).toBeVisible();
});
