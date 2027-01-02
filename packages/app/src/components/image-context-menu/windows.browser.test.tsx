import { createBrowserObjectUrlMinter } from "@/desktop/attachments/desktop-preview-url";
import { EnrichedMarkdownText, preloadMarkdownParser } from "react-native-enriched-markdown";
import { WEB_RENDERERS } from "@/components/markdown/renderers.web";
import React from "react";
import { PortalProvider } from "@gorhom/portal";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, render } from "@testing-library/react";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";
import { CoreRegistriesProvider } from "@/core-actions/testing";
import { ToastApiProvider } from "@/contexts/toast-api-context";
import { i18n } from "@/i18n/i18next";
import { RenderedImageMenu, WindowsImageMenu } from "./windows";

beforeEach(async () => {
  await i18n.changeLanguage("en");
});
afterEach(cleanup);

function createToast() {
  return { show: () => () => {}, copied: vi.fn(), error: vi.fn() };
}
async function mount({ browser = false, markdown = false } = {}) {
  if (markdown) await preloadMarkdownParser();
  const canvas = document.createElement("canvas");
  canvas.width = 3;
  canvas.height = 2;
  const context = canvas.getContext("2d")!;
  context.fillStyle = "red";
  context.fillRect(0, 0, 3, 2);
  const action = vi.fn(async (_kind: string, _blob: Blob, _name?: string) => {});
  const client = new QueryClient();
  const toast = createToast();
  const view = render(
    <QueryClientProvider client={client}>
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

// A 1x1 GIF89a with two frames (black, white) and a comment block.
const animatedGif =
  "R0lGODlhAQABAIAAAAAAAP///yH+A2FiYwAh+QQACgAAACwAAAAAAQABAAACAkQBACH5BAAKAAAALAAAAAABAAEAAAICTAEAOw==";

async function saveIntent(src: string, snapshot = false) {
  const { view, image, action } = await mount();
  image.src = src;
  await image.decode();
  await rightClick(image);
  const item = await view.findByTestId("image-context-menu-save");
  expect(item.textContent).toContain(snapshot ? "Save PNG Snapshot" : "Save Image As");
  await act(async () => {
    await userEvent.click(item);
  });
  await expect.poll(() => action.mock.calls.length).toBe(1);
  const [intent, blob, name] = action.mock.calls[0]!;
  expect(intent).toBe("save");
  return { blob, name };
}

describe.each(["data", "blob"])("%s image source", (source) => {
  it.each(["png", "jpeg", "webp", "gif"])(
    "saves original %s bytes and extension",
    async (format) => {
      const type = "image/" + format;
      const canvas = document.createElement("canvas");
      canvas.width = 3;
      canvas.height = 2;
      const uri =
        format === "gif" ? "data:image/gif;base64," + animatedGif : canvas.toDataURL(type);
      const bytes = Uint8Array.from(atob(uri.split(",")[1]!), (c) => c.charCodeAt(0));
      const minter = createBrowserObjectUrlMinter();
      const src =
        source === "data" ? uri : minter.tryCreate({ mimeType: type, base64: uri.split(",")[1]! })!;
      try {
        const { blob, name } = await saveIntent(src);
        expect(blob.type).toBe(type);
        expect(new Uint8Array(await blob.arrayBuffer())).toEqual(bytes);
        expect(name).toBe("image." + (format === "jpeg" ? "jpg" : format));
        if (format === "gif") {
          const decoder = new ImageDecoder({ type, data: await blob.arrayBuffer() });
          try {
            await decoder.tracks.ready;
            expect(decoder.tracks.selectedTrack?.frameCount).toBe(2);
            const second = await decoder.decode({ frameIndex: 1 });
            second.image.close();
          } finally {
            decoder.close();
          }
        }
      } finally {
        if (source === "blob") minter.revoke(src);
      }
    },
  );
});

it("does not save a preview released after the menu opened", async () => {
  const minter = createBrowserObjectUrlMinter();
  const src = minter.tryCreate({ mimeType: "image/gif", base64: animatedGif })!;
  const { view, image, action, toast } = await mount();
  image.src = src;
  await image.decode();
  await rightClick(image);
  const item = await view.findByTestId("image-context-menu-save");
  minter.revoke(src);
  await act(async () => {
    await userEvent.click(item);
  });
  await expect.poll(() => toast.error.mock.calls.length).toBe(1);
  expect(action).not.toHaveBeenCalled();
});

it("labels an untracked Blob as a PNG snapshot", async () => {
  const src = URL.createObjectURL(
    new Blob([Uint8Array.from(atob(animatedGif), (c) => c.charCodeAt(0))], { type: "image/gif" }),
  );
  try {
    const { blob, name } = await saveIntent(src, true);
    expect(blob.type).toBe("image/png");
    expect(name).toBe("image-snapshot.png");
  } finally {
    URL.revokeObjectURL(src);
  }
});
it("labels a mismatched data MIME as a PNG snapshot", async () => {
  const { blob, name } = await saveIntent("data:image/png;base64," + animatedGif, true);
  expect(blob.type).toBe("image/png");
  expect(name).toBe("image-snapshot.png");
});
