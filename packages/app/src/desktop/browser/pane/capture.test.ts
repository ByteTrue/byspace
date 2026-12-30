import { expect, it, vi } from "vitest";
import { captureMode, copyVisiblePage } from "./capture";

it("prefers element selection and requires explicit confirmation for visible-page copy", async () => {
  const capture = vi.fn(async () => "PNG");
  const write = vi.fn();
  expect(captureMode(true, capture)).toBe("element");
  expect(captureMode(false, undefined)).toBeNull();
  expect(captureMode(false, capture)).toBe("page");
  await copyVisiblePage(async () => false, capture, write);
  expect(capture).not.toHaveBeenCalled();
  expect(write).not.toHaveBeenCalled();
  await copyVisiblePage(async () => true, capture, write);
  expect(write).toHaveBeenCalledWith("PNG");
});
