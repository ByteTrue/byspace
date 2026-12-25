import { i18n } from "@/i18n/i18next";
import { createRoot, type Root } from "react-dom/client";
import { flushSync } from "react-dom";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { page } from "vitest/browser";
import { ToastApiProvider } from "@/contexts/toast-context";
import type { ToastApi } from "@/widgets/toast-host";
import { WebAppProvider, WebAppActions, webEntryChanged } from "./web-app";

let root: Root;
let container: HTMLDivElement;
const toast = {
  show: vi.fn(),
  dismiss: vi.fn(),
  error: vi.fn(),
  copied: vi.fn(),
  whenIdle: ({ callback }) => callback(),
} satisfies ToastApi;
beforeEach(() => {
  void i18n.changeLanguage("en");
  container = document.createElement("div");
  document.body.append(container);
  root = createRoot(container);
  flushSync(() =>
    root.render(
      <ToastApiProvider api={toast}>
        <WebAppProvider>
          <WebAppActions />
        </WebAppProvider>
      </ToastApiProvider>,
    ),
  );
});
afterEach(() => {
  root.unmount();
  container.remove();
  vi.restoreAllMocks();
});

it("uses the browser install prompt once, clearing stale prompts after installation", async () => {
  const prompt = vi.fn(async () => ({ outcome: "dismissed" }));
  const offer = () =>
    window.dispatchEvent(
      Object.assign(new Event("beforeinstallprompt", { cancelable: true }), { prompt }),
    );
  const install = page.getByRole("button", { name: "Install", exact: true });
  expect(offer()).toBe(false);
  await install.click();
  expect(prompt).toHaveBeenCalledTimes(1);
  await expect.element(install).not.toBeInTheDocument();
  offer();
  await expect.element(install).toBeVisible();
  window.dispatchEvent(new Event("appinstalled"));
  await expect.element(install).not.toBeInTheDocument();
});

it("disables update checks while offline and clears the warning on reconnect", async () => {
  const online = vi.spyOn(navigator, "onLine", "get").mockReturnValue(false);
  window.dispatchEvent(new Event("offline"));
  const check = page.getByRole("button", { name: "Check for updates" });
  await expect.element(check).toBeDisabled();
  expect(toast.show).toHaveBeenCalledWith(
    expect.stringContaining("offline"),
    expect.objectContaining({ id: "web-offline" }),
  );
  online.mockReturnValue(true);
  window.dispatchEvent(new Event("online"));
  await expect.element(check).toBeEnabled();
  expect(toast.dismiss).toHaveBeenCalledWith("web-offline");
});

it("identifies a new Vite entry, ignoring markup changes and rejecting non-app responses", () => {
  const markup = '<script type="module" src="/assets/index-old.js"></script>';
  const current = document.createElement("template");
  current.innerHTML = markup;
  expect(webEntryChanged(current.content, "<title>New</title>" + markup)).toBe(false);
  expect(webEntryChanged(current.content, markup.replace("old", "new"))).toBe(true);
  expect(() => webEntryChanged(current.content, "<title>Unavailable</title>")).toThrow();
});
