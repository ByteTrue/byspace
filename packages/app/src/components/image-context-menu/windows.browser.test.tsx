import { EnrichedMarkdownText, preloadMarkdownParser } from "react-native-enriched-markdown";
import { WEB_RENDERERS } from "@/components/markdown/renderers.web";
import React from "react";
import { PortalProvider } from "@gorhom/portal";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, render } from "@testing-library/react";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";
import { CoreRegistriesProvider } from "@/core-actions/testing";
import { ToastApiProvider } from "@/contexts/toast-api-context";
import { i18n } from "@/i18n/i18next";
import { RenderedImageMenu, WindowsImageMenu } from "./windows";

beforeEach(async () => {
  await i18n.changeLanguage("en");
});
afterEach(cleanup);

async function mount({ browser = false, markdown = false } = {}) {
  if (markdown) await preloadMarkdownParser();
  const canvas = document.createElement("canvas");
  canvas.width = 3;
  canvas.height = 2;
  const context = canvas.getContext("2d")!;
  context.fillStyle = "red";
  context.fillRect(0, 0, 3, 2);
  const action = vi.fn(async (_kind: string, _blob: Blob) => {});
  const toast = { show: () => () => {}, copied: vi.fn(), error: vi.fn() };
  const view = render(
    <QueryClientProvider client={new QueryClient()}>
      <CoreRegistriesProvider>
        <I18nextProvider i18n={i18n}>
          <ToastApiProvider api={toast}>
            <PortalProvider>
              {markdown ? (
                <EnrichedMarkdownText
                  markdown={"![sample](" + canvas.toDataURL() + ")"}
                  flavor="github"
                  renderers={WEB_RENDERERS}
                />
              ) : (
                <img alt="sample" width={90} height={60} src={canvas.toDataURL()} />
              )}
              <p>ordinary text</p>
              {browser ? <WindowsImageMenu /> : <RenderedImageMenu onAction={action} />}
            </PortalProvider>
          </ToastApiProvider>
        </I18nextProvider>
      </CoreRegistriesProvider>
    </QueryClientProvider>,
  );
  const image = (await view.findByAltText("sample")) as HTMLImageElement;
  await image.decode();
  return { view, image, action, toast };
}
async function rightClick(target: HTMLElement) {
  await act(async () => {
    await userEvent.click(target, { button: "right" });
  });
}
it("leaves ordinary web images to the browser", async () => {
  const { view, image } = await mount({ browser: true });
  const observed = vi.fn((e: Event) => e.defaultPrevented);
  window.addEventListener("contextmenu", observed, { once: true });
  await rightClick(image);
  expect(observed).toHaveReturnedWith(false);
  expect(view.queryByTestId("image-context-menu")).toBeNull();
});
it("ignores other targets and synthetic events, opens on right click and cancels on Escape", async () => {
  const { view, image, action } = await mount();
  await rightClick(view.getByText("ordinary text"));
  image.addEventListener("contextmenu", (e) => e.preventDefault(), { once: true });
  await rightClick(image);
  expect(
    image.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true })),
  ).toBe(true);
  expect(view.queryByTestId("image-context-menu")).toBeNull();
  await rightClick(image);
  await view.findByText("Copy Image");
  await view.findByText("Save Image As\u2026");
  await act(async () => {
    await userEvent.keyboard("{Escape}");
  });
  await expect.poll(() => view.queryByTestId("image-context-menu")).toBeNull();
  expect(action).not.toHaveBeenCalled();
});
it.each(["copy", "save"])(
  "delivers Markdown image %s intent with decoded PNG pixels only",
  async (kind) => {
    const { view, image, action } = await mount({ markdown: true });
    await rightClick(image);
    const item = await view.findByTestId("image-context-menu-" + kind);
    await act(async () => {
      await userEvent.click(item);
    });
    await expect.poll(() => action.mock.calls.length).toBe(1);
    const [intent, blob] = action.mock.calls[0]!;
    expect(intent).toBe(kind);
    expect(blob.type).toBe("image/png");
    const bitmap = await createImageBitmap(blob);
    expect([bitmap.width, bitmap.height]).toEqual([3, 2]);
    const ctx = document.createElement("canvas").getContext("2d")!;
    ctx.drawImage(bitmap, 0, 0);
    bitmap.close();
    expect([...ctx.getImageData(0, 0, 1, 1).data]).toEqual([255, 0, 0, 255]);
    await expect.poll(() => view.queryByTestId("image-context-menu")).toBeNull();
  },
);
it("reports a stale selection instead of delivering replacement pixels", async () => {
  const { view, image, action, toast } = await mount();
  await rightClick(image);
  const item = await view.findByTestId("image-context-menu-save");
  image.src = document.createElement("canvas").toDataURL();
  await image.decode();
  await act(async () => {
    await userEvent.click(item);
  });
  await expect.poll(() => toast.error.mock.calls.length).toBe(1);
  expect(action).not.toHaveBeenCalled();
});

it("accepts a same-origin object URL and dismisses on an outside click", async () => {
  const { view, image, action } = await mount();
  const canvas = document.createElement("canvas");
  const blob = await new Promise<Blob>((resolve) => canvas.toBlob((value) => resolve(value!)));
  const src = URL.createObjectURL(blob);
  try {
    image.src = src;
    await image.decode();
    await rightClick(image);
    await view.findByText("Copy Image");
    await act(async () => {
      await userEvent.click(view.getByTestId("image-context-menu-backdrop"));
    });
    await expect.poll(() => view.queryByTestId("image-context-menu")).toBeNull();
    expect(action).not.toHaveBeenCalled();
  } finally {
    URL.revokeObjectURL(src);
  }
});
