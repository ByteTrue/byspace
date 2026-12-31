import { expect, it, vi } from "vitest";
import { captureMode, copyVisiblePage } from "./capture";

const edit = async (png: string) => png + "-edited";

it("prefers element selection and requires explicit confirmation for visible-page copy", async () => {
  const capture = vi.fn(async () => "PNG");
  const write = vi.fn();
  expect(captureMode(true, capture)).toBe("element");
  expect(captureMode(false, undefined)).toBeNull();
  expect(captureMode(false, capture)).toBe("page");
  await expect(copyVisiblePage(async () => false, capture, write, edit)).resolves.toBe("cancelled");
  expect(capture).not.toHaveBeenCalled();
  expect(write).not.toHaveBeenCalled();
  await expect(copyVisiblePage(async () => true, capture, write, edit)).resolves.toBe("copied");
  expect(write).toHaveBeenCalledWith("PNG-edited");
  write.mockClear();
  await expect(
    copyVisiblePage(
      async () => true,
      capture,
      write,
      async () => null,
    ),
  ).resolves.toBe("cancelled");
  expect(write).not.toHaveBeenCalled();
});

it("distinguishes missing image data, failed capture and denied clipboard writes", async () => {
  const confirm = async () => true;
  const fail = async () => {
    throw new Error("fixture");
  };
  const write = vi.fn();
  await expect(copyVisiblePage(confirm, fail, write, edit)).resolves.toBe("captureFailed");
  await expect(copyVisiblePage(confirm, async () => "", write, edit)).resolves.toBe(
    "captureFailed",
  );
  expect(write).not.toHaveBeenCalled();
  await expect(copyVisiblePage(confirm, async () => "PNG", fail, edit)).resolves.toBe(
    "writeFailed",
  );
});
