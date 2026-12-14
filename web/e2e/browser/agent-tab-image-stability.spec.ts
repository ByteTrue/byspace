import { copyFile, mkdir, rmdir, unlink } from "node:fs/promises";
import path from "node:path";
import { closeWorkspaceAgentTab } from "../support/helpers/archive-tab";
import { daemonWsRoutePattern } from "../support/helpers/daemon-port";
import { composerLocator, expectComposerDraft } from "../support/helpers/composer";
import { expect, test as base } from "../support/fixtures";
import {
  appendSettledTimelineTurns,
  createNearTenMegabyteAssistantPng,
  createSettledMockAgent,
  createSmallAssistantPng,
  emitSettledAssistantImage,
  expectAssistantImageNotMounted,
  expectAssistantImageRendered,
  openAssistantImageTimeline,
  openExistingImageAgentTabs,
  remountAndRecoverAssistantImageFromHistory,
  sendFollowUpAndExpectVisibleResponse,
  switchAwayAndBackWithoutImageInstability,
  userPagesUntilAssistantImageRenders,
} from "../support/helpers/assistant-images";
import { expectAgentReadyToInterrupt } from "../support/helpers/agent-stream";
import { seedWorkspace, type SeededWorkspace } from "../support/helpers/seed-connection";

const test = base.extend<{ imageWorkspace: SeededWorkspace }>({
  imageWorkspace: async ({ page: _page }, provide) => {
    const workspace = await seedWorkspace({ repoPrefix: "agent-tab-image-stability-" });
    try {
      await provide(workspace);
    } finally {
      await workspace.cleanup();
    }
  },
});

test("switching between settled agent tabs keeps a real assistant PNG rendered", async ({
  imageWorkspace: workspace,
  page,
}) => {
  test.setTimeout(120_000);
  const image = await createSmallAssistantPng(workspace, {
    alt: "Real file image",
    fileName: "assistant-preview.png",
  });
  const imageAgent = await createSettledMockAgent(workspace, "Image timeline");
  const otherAgent = await createSettledMockAgent(workspace, "Other timeline");
  await emitSettledAssistantImage(workspace.connection, imageAgent, image);

  await openExistingImageAgentTabs(page, { imageAgent, otherAgent });
  await expectAssistantImageRendered(page, image);
  await switchAwayAndBackWithoutImageInstability(page, { image, imageAgent, otherAgent });
});

test("renders an assistant PNG referenced by its absolute path", async ({
  imageWorkspace: workspace,
  page,
}) => {
  const image = await createSmallAssistantPng(workspace, {
    alt: "Absolute preview",
    fileName: "absolute-preview.png",
  });
  const agent = await createSettledMockAgent(workspace, "Absolute image timeline");
  await emitSettledAssistantImage(workspace.connection, agent, {
    ...image,
    relativePath: encodeURI(path.join(workspace.repoPath, image.relativePath)),
  });
  await openAssistantImageTimeline(page, agent);
  await expectAssistantImageRendered(page, image);
});

test("opens a timeline image in a zoomable lightbox", async ({
  imageWorkspace: workspace,
  page,
}) => {
  test.setTimeout(120_000);
  const image = await createSmallAssistantPng(workspace, {
    alt: "Zoomable timeline image",
    fileName: "zoomable-timeline-image.png",
  });
  const imageAgent = await createSettledMockAgent(workspace, "Zoomable image timeline");
  await emitSettledAssistantImage(workspace.connection, imageAgent, image);
  await openAssistantImageTimeline(page, imageAgent);
  await expectAssistantImageRendered(page, image);

  await page.getByRole("button", { name: "Open image attachment" }).click();
  const lightboxImage = page.getByTestId("attachment-lightbox-image");
  const canvas = page.getByTestId("attachment-lightbox-canvas");
  await expect(lightboxImage).toBeVisible();
  await canvas.hover();
  const transformedContent = canvas.locator(":scope > div").first();
  const initialBox = await transformedContent.boundingBox();
  const canvasBox = await canvas.boundingBox();
  expect(initialBox).not.toBeNull();
  expect(canvasBox).not.toBeNull();
  expect(initialBox!.width).toBeLessThan(canvasBox!.width);
  const zoomIn = page.getByRole("button", { name: "Zoom in", exact: true });
  await zoomIn.click();
  await zoomIn.click();
  await zoomIn.click();
  await zoomIn.click();
  await expect
    .poll(async () => (await transformedContent.boundingBox())?.width ?? 0)
    .toBeGreaterThan(canvasBox!.width);

  await canvas.dblclick({ position: { x: canvasBox!.width / 2, y: canvasBox!.height / 2 } });
  await expect
    .poll(async () => Math.round((await transformedContent.boundingBox())?.width ?? 0))
    .toBe(Math.round(initialBox!.width));

  await workspace.connection.sendAgentMessage(
    imageAgent.id,
    "Stay running while the assistant image lightbox is closed.",
  );
  await expectAgentReadyToInterrupt(page);

  await page.keyboard.press("Escape");
  await expect(lightboxImage).toHaveCount(0);
  await expectAgentReadyToInterrupt(page);
});

async function readableBlobBytes(url: string) {
  try {
    const response = await fetch(url);
    const blob = await response.blob();
    return blob.size;
  } catch (error) {
    if (!(error instanceof TypeError)) throw error;
    return 0;
  }
}

test("inactive preview URLs release old blobs without invalidating an open lightbox", async ({
  imageWorkspace: workspace,
  page,
}, testInfo) => {
  test.setTimeout(180_000);
  // Keep every image mounted together until closing the tab, independent of virtualization.
  await page.setViewportSize({ width: 1100, height: 5400 });
  const image = await createNearTenMegabyteAssistantPng(workspace, {
    alt: "Screenshot 0",
    fileName: "screenshot-0.png",
  });
  const imageAgent = await createSettledMockAgent(workspace, "Large screenshots");
  const otherAgent = await createSettledMockAgent(workspace, "Keep workspace open");
  await emitSettledAssistantImage(workspace.connection, imageAgent, image);
  await openExistingImageAgentTabs(page, { imageAgent, otherAgent });
  await expectAssistantImageRendered(page, image);
  await page.getByRole("button", { name: "Open image attachment" }).click();
  const lightbox = page.getByTestId("attachment-lightbox-image");
  await expect(lightbox).toBeVisible();
  const first = await lightbox.evaluate((img: HTMLImageElement) => img.src);
  const previews = page.getByTestId("agent-chat-scroll").locator('img[src^="blob:"]');
  for (let i = 1; i < 7; i++) {
    const relativePath = `screenshot-${i}.png`;
    await copyFile(
      path.join(workspace.repoPath, image.relativePath),
      path.join(workspace.repoPath, relativePath),
    );
    await emitSettledAssistantImage(workspace.connection, imageAgent, {
      ...image,
      alt: `Screenshot ${i}`,
      relativePath,
    });
    await expect(previews).toHaveCount(i + 1);
  }
  const urls = await previews.evaluateAll((images: HTMLImageElement[]) =>
    images.map((img) => img.src),
  );
  expect(new Set(urls).size).toBe(7);
  await expect(lightbox).toHaveAttribute("src", first);
  expect(urls[0]).toBe(first);
  expect(await page.evaluate(readableBlobBytes, first)).toBe(image.size);
  await page.keyboard.press("Escape");
  await closeWorkspaceAgentTab(page, imageAgent.id);
  await expect(previews).toHaveCount(0);
  const sizes: number[] = [];
  for (const url of urls) sizes.push(await page.evaluate(readableBlobBytes, url));
  const metrics = { sizes, retainedBytes: sizes.reduce((sum, size) => sum + size, 0) };
  await testInfo.attach("preview-blob-bytes", {
    body: JSON.stringify(metrics),
    contentType: "application/json",
  });
  expect(sizes, JSON.stringify(metrics)).toEqual([0, ...Array(6).fill(image.size)]);
});

test("reloading a timeline anchors near-tail assistant image growth", async ({
  imageWorkspace: workspace,
  page,
}) => {
  test.setTimeout(120_000);
  const image = await createSmallAssistantPng(workspace, {
    alt: "Reload geometry image",
    fileName: "reload-geometry-image.png",
  });
  const imageAgent = await createSettledMockAgent(workspace, "Reload image geometry");
  await emitSettledAssistantImage(workspace.connection, imageAgent, image);
  await appendSettledTimelineTurns(workspace.connection, imageAgent, 3);

  await page.addInitScript(
    ({ accessibleName }) => {
      interface ImageGeometryEvent {
        atMs: number;
        complete: boolean;
        height: number;
        naturalHeight: number;
        naturalWidth: number;
        scrollTop: number;
        width: number;
      }
      const state = {
        accessibleName,
        events: [] as ImageGeometryEvent[],
        mutationObserver: null as MutationObserver | null,
        resizeObserver: null as ResizeObserver | null,
        target: null as Element | null,
      };
      const record = () => {
        const target = state.target;
        if (!target) return;
        const imageElement =
          target instanceof HTMLImageElement ? target : target.querySelector("img");
        const scroll = target.closest('[data-testid="agent-chat-scroll"]');
        const rect = target.getBoundingClientRect();
        const event: ImageGeometryEvent = {
          atMs: performance.now(),
          complete: imageElement?.complete ?? false,
          height: rect.height,
          naturalHeight: imageElement?.naturalHeight ?? 0,
          naturalWidth: imageElement?.naturalWidth ?? 0,
          scrollTop: scroll instanceof HTMLElement ? scroll.scrollTop : -1,
          width: rect.width,
        };
        const previous = state.events.at(-1);
        if (
          !previous ||
          previous.complete !== event.complete ||
          previous.height !== event.height ||
          previous.naturalHeight !== event.naturalHeight ||
          previous.naturalWidth !== event.naturalWidth ||
          previous.scrollTop !== event.scrollTop ||
          previous.width !== event.width
        ) {
          state.events.push(event);
        }
      };
      const inspect = () => {
        const target = Array.from(document.querySelectorAll('[role="img"]')).find(
          (element) => element.getAttribute("aria-label") === accessibleName,
        );
        if (!target || target === state.target) {
          record();
          return;
        }
        state.target = target;
        state.resizeObserver?.disconnect();
        state.resizeObserver = new ResizeObserver(record);
        state.resizeObserver.observe(target);
        record();
      };
      const start = () => {
        state.mutationObserver = new MutationObserver(inspect);
        state.mutationObserver.observe(document.documentElement, {
          attributes: true,
          attributeFilter: ["src", "style"],
          childList: true,
          subtree: true,
        });
        inspect();
      };
      if (document.readyState === "loading") {
        document.addEventListener("DOMContentLoaded", start, { once: true });
      } else {
        start();
      }
      (
        window as unknown as {
          __byspaceReloadImageGeometry?: typeof state;
        }
      ).__byspaceReloadImageGeometry = state;
    },
    { accessibleName: image.alt },
  );

  await openAssistantImageTimeline(page, imageAgent);
  await expectAssistantImageRendered(page, image);
  await page.reload();
  await expectAssistantImageRendered(page, image);
  await page.waitForTimeout(500);

  const events = await page.evaluate(() => {
    const state = (
      window as unknown as {
        __byspaceReloadImageGeometry?: { events: Array<unknown> };
      }
    ).__byspaceReloadImageGeometry;
    if (!state) throw new Error("Reload image geometry observer was not installed");
    return state.events;
  });
  const geometryEvents = events as Array<{ height: number; scrollTop: number }>;
  const initialGeometry = geometryEvents.find((event) => event.height > 0);
  if (!initialGeometry)
    throw new Error(`Image geometry was never measurable: ${JSON.stringify(events)}`);
  const expandedGeometry = geometryEvents.find((event) => event.height > initialGeometry.height);
  if (!expandedGeometry)
    throw new Error(`Image geometry never expanded: ${JSON.stringify(events)}`);
  expect(expandedGeometry.scrollTop, JSON.stringify(events)).toBeGreaterThan(
    initialGeometry.scrollTop,
  );
});

test("a real assistant PNG remains reachable through pagination and remount", async ({
  imageWorkspace: workspace,
  page,
}) => {
  test.setTimeout(120_000);
  const image = await createSmallAssistantPng(workspace, {
    alt: "Paginated real file image",
    fileName: "paginated-assistant-preview.png",
  });
  const imageAgent = await createSettledMockAgent(workspace, "Paginated image timeline");
  await emitSettledAssistantImage(workspace.connection, imageAgent, image);
  await appendSettledTimelineTurns(workspace.connection, imageAgent, 40);

  await openAssistantImageTimeline(page, imageAgent);
  await expectAssistantImageNotMounted(page, image);
  await userPagesUntilAssistantImageRenders(page, image);
  await remountAndRecoverAssistantImageFromHistory(page, image);
});

test("simultaneous previews share a large PNG transfer while the composer accepts input", async ({
  imageWorkspace: workspace,
  page,
}, testInfo) => {
  test.setTimeout(120_000);
  const image = await createNearTenMegabyteAssistantPng(workspace, {
    alt: "First screenshot",
    fileName: "shared-preview.png",
  });
  const copy = { ...image, alt: "Second screenshot" };
  const agent = await createSettledMockAgent(workspace, "Repeated screenshots");
  await emitSettledAssistantImage(workspace.connection, agent, image);
  await emitSettledAssistantImage(workspace.connection, agent, copy);

  let transfers = 0;
  let bytes = 0;
  let encodedBytes = 0;
  const start = Promise.withResolvers<void>();
  const ready = Promise.withResolvers<void>();
  await page.routeWebSocket(daemonWsRoutePattern(), (browser) => {
    const server = browser.connectToServer();
    browser.onMessage(async (message) => {
      if (typeof message === "string") {
        const request = JSON.parse(message).message;
        if (
          request?.type === "file_explorer_request" &&
          request.mode === "file" &&
          request.path === image.relativePath
        ) {
          ready.resolve();
          await start.promise;
        }
      }
      server.send(message);
    });
    server.onMessage((message) => {
      if (typeof message === "string" && message.includes("file_explorer_response")) {
        const response = JSON.parse(message).message;
        if (
          response?.type === "file_explorer_response" &&
          response.payload.file?.path === image.relativePath
        ) {
          transfers++;
          encodedBytes += response.payload.file.content.length;
          bytes += Buffer.byteLength(response.payload.file.content, "base64");
        }
      }
      browser.send(message);
    });
  });
  await openAssistantImageTimeline(page, agent);
  await ready.promise;
  await composerLocator(page).focus();
  start.resolve();
  const before = performance.now();
  await page.keyboard.type("draft");
  await expectComposerDraft(page, "draft");
  const draftMs = performance.now() - before;
  await expectAssistantImageRendered(page, image);
  await expectAssistantImageRendered(page, copy);
  const metrics = { transfers, bytes, encodedBytes, draftMs, viewport: page.viewportSize() };
  await testInfo.attach("image-transfers", {
    body: Buffer.from(JSON.stringify(metrics)),
    contentType: "application/json",
  });
  expect({ transfers, bytes }, JSON.stringify(metrics)).toEqual({
    transfers: 1,
    bytes: image.size,
  });
});

test("a new preview shows rewritten bytes before the closed Agent’s response arrives", async ({
  imageWorkspace: workspace,
  page,
}) => {
  test.setTimeout(120_000);
  const input = { alt: "Reopened screenshot", fileName: "reopened.png" };
  const image = await createSmallAssistantPng(workspace, input);
  const agent = await createSettledMockAgent(workspace, "Reopen held screenshot");
  const otherAgent = await createSettledMockAgent(workspace, "Keep workspace open");
  await emitSettledAssistantImage(workspace.connection, agent, image);
  const held = Promise.withResolvers<void>();
  const replies: Array<() => void> = [];
  let hold = true;
  await page.routeWebSocket(daemonWsRoutePattern(), (browser) => {
    const server = browser.connectToServer();
    server.onMessage((message) => {
      if (hold && typeof message === "string" && message.includes("file_explorer_response")) {
        const response = JSON.parse(message).message;
        if (response?.payload?.file?.path === image.relativePath) {
          replies.push(browser.send.bind(browser, message));
          held.resolve();
          return;
        }
      }
      browser.send(message);
    });
  });
  await openExistingImageAgentTabs(page, { imageAgent: agent, otherAgent });
  await held.promise;
  await closeWorkspaceAgentTab(page, agent.id);
  const replacement = await createNearTenMegabyteAssistantPng(workspace, input);
  hold = false;
  await emitSettledAssistantImage(workspace.connection, otherAgent, replacement);
  await expectAssistantImageRendered(page, replacement);
  for (const deliver of replies) deliver();
  await expectAssistantImageRendered(page, replacement);
  await expect(page.getByText("Unable to load image preview.", { exact: true })).toHaveCount(0);
});

test("a remounted preview transfers only cold, rewritten and evicted bytes", async ({
  imageWorkspace: workspace,
  page,
}, testInfo) => {
  test.setTimeout(120_000);
  const input = { alt: "Versioned screenshot", fileName: "versions.png" };
  const image = await createNearTenMegabyteAssistantPng(workspace, input);
  const agent = await createSettledMockAgent(workspace, "Revisit screenshots");
  await emitSettledAssistantImage(workspace.connection, agent, image);
  const payloads: number[] = [];
  page.on("websocket", (socket) => {
    socket.on("framereceived", ({ payload }) => {
      if (typeof payload !== "string" || !payload.includes("file_explorer_response")) return;
      const message = JSON.parse(payload).message;
      if (message?.type !== "file_explorer_response" || message.payload.path !== input.fileName)
        return;
      const file = message.payload.file;
      if (file?.kind !== "image") return;
      payloads.push(
        file.encoding === "none" && file.imageDigest
          ? 0
          : Buffer.byteLength(file.content, "base64"),
      );
    });
  });
  await openAssistantImageTimeline(page, agent);
  await expectAssistantImageRendered(page, image);
  const cold = payloads.splice(0);
  await page.reload();
  await expectAssistantImageRendered(page, image);
  const warm = payloads.splice(0);
  const replacement = await createSmallAssistantPng(workspace, input);
  await page.reload();
  await expectAssistantImageRendered(page, replacement);
  const rewritten = payloads.splice(0);
  // Simulate browser storage pressure without dropping the Host or the conversation.
  await page.evaluate(async () => {
    await new Promise<void>((resolve, reject) => {
      const request = indexedDB.deleteDatabase("byspace-attachment-bytes");
      request.addEventListener("success", () => resolve());
      request.addEventListener("error", () => reject(request.error));
    });
  });
  await page.reload();
  await expectAssistantImageRendered(page, replacement);
  const evicted = payloads.splice(0);
  const metrics = { cold, warm, rewritten, evicted, viewport: page.viewportSize() };
  await testInfo.attach("remount-transfers", {
    body: Buffer.from(JSON.stringify(metrics)),
    contentType: "application/json",
  });
  // Restoring the timeline can remount the same occurrence more than once.
  // Each mount must validate, but only responses carrying bytes are transfers.
  expect(warm.length, JSON.stringify(metrics)).toBeGreaterThan(0);
  expect(warm.filter(Boolean), JSON.stringify(metrics)).toEqual([]);
  expect(cold.filter(Boolean), JSON.stringify(metrics)).toEqual([image.size]);
  expect(rewritten.filter(Boolean), JSON.stringify(metrics)).toEqual([replacement.size]);
  expect(evicted.filter(Boolean), JSON.stringify(metrics)).toEqual([replacement.size]);
});

test("reconnecting after deletion hides the old preview and recovers the replacement", async ({
  imageWorkspace: workspace,
  page,
}) => {
  test.setTimeout(120_000);
  const input = { alt: "Restored screenshot", fileName: "restore.png" };
  const image = await createSmallAssistantPng(workspace, input);
  const agent = await createSettledMockAgent(workspace, "Reconnect image");
  await emitSettledAssistantImage(workspace.connection, agent, image);
  let disconnect: () => Promise<void>;
  await page.routeWebSocket(daemonWsRoutePattern(), (browser) => {
    browser.connectToServer();
    disconnect = () => browser.close({ code: 1012, reason: "Reconnect image preview" });
  });
  await openAssistantImageTimeline(page, agent);
  await expectAssistantImageRendered(page, image);
  await unlink(path.join(workspace.repoPath, input.fileName));
  await disconnect!();
  await expectAssistantImageNotMounted(page, image);
  await expect(page.getByText("Unable to load image preview.", { exact: true })).toBeVisible({
    timeout: 20000,
  });
  await expect(page.getByText(/restore\.png.*(not find|no such file|cannot find)/i)).toHaveCount(0);
  const replacement = await createNearTenMegabyteAssistantPng(workspace, input);
  await disconnect!();
  await expectAssistantImageRendered(page, replacement);
});

test("a failed preview leaves other images usable and the same file can be retried", async ({
  imageWorkspace: workspace,
  page,
}) => {
  const agent = await createSettledMockAgent(workspace, "Retry a screenshot");
  const image = await createSmallAssistantPng(workspace, {
    alt: "Available screenshot",
    fileName: "available.png",
  });
  const fileName = "retry.png";
  const target = path.join(workspace.repoPath, fileName);
  await mkdir(target);
  await emitSettledAssistantImage(workspace.connection, agent, {
    ...image,
    alt: "Unavailable screenshot",
    relativePath: fileName,
  });
  await emitSettledAssistantImage(workspace.connection, agent, image);
  await openAssistantImageTimeline(page, agent);
  await expect(page.getByText("Unable to load image preview.", { exact: true })).toBeVisible();
  await expect(page.getByText("Requested path is not a file", { exact: true })).toHaveCount(0);
  await expectAssistantImageRendered(page, image);
  await rmdir(target);
  const retry = await createSmallAssistantPng(workspace, { alt: "Recovered screenshot", fileName });
  await emitSettledAssistantImage(workspace.connection, agent, retry);
  await expectAssistantImageRendered(page, retry);
});

test("a near-10 MiB real assistant PNG renders and the app remains responsive", async ({
  imageWorkspace: workspace,
  page,
}) => {
  test.setTimeout(180_000);
  const image = await createNearTenMegabyteAssistantPng(workspace, {
    alt: "Large real file image",
    fileName: "large-assistant-preview.png",
  });
  const imageAgent = await createSettledMockAgent(workspace, "Large image timeline");
  await emitSettledAssistantImage(workspace.connection, imageAgent, image);

  await openAssistantImageTimeline(page, imageAgent);
  await expectAssistantImageRendered(page, image);
  await sendFollowUpAndExpectVisibleResponse(page, {
    prompt: "confirm responsiveness: emit 1 coalesced agent stream updates",
    response: "stress-update-0",
  });
});
