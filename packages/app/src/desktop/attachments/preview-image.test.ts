import { expect, it } from "vitest";
import { fitsOriginalBudget, originalPreview } from "./preview-image";

it("counts decoded bytes at 16 MiB without allocating a large image", () => {
  const limit = 16 * 1024 * 1024;
  for (const bytes of [limit - 1, limit, limit + 1, limit + 2, limit + 3]) {
    const chars = 4 * Math.ceil(bytes / 3);
    const padding = (3 - (bytes % 3)) % 3;
    expect(fitsOriginalBudget(chars, padding)).toBe(bytes <= limit);
    expect(fitsOriginalBudget(chars - padding, 0)).toBe(bytes <= limit);
  }
});

it("rejects invalid sizes and misplaced padding", () => {
  for (const [length, padding] of [
    [0, 0],
    [-4, 0],
    [1, 0],
    [3, 1],
    [4, 3],
    [4, -1],
    [4.5, 0],
  ] as const) {
    expect(fitsOriginalBudget(length, padding)).toBe(false);
  }
});

const prefix = "data:image/gif;base64,";
const gif = "R0lGODlhAQABAAAAACH5BAEKAAEALAAAAAABAAEAAAICTAEAOw==";

it("keeps valid padded and unpadded data bytes", async () => {
  for (const payload of [gif, gif.slice(0, -2), gif.slice(0, 16) + " \n" + gif.slice(16)]) {
    const result = originalPreview(prefix + payload);
    expect(result?.name).toBe("image.gif");
    expect(new Uint8Array(await result!.blob().arrayBuffer())).toEqual(
      Uint8Array.from(atob(gif), (c) => c.charCodeAt(0)),
    );
  }
});

it("rejects malformed input even after a valid image header", () => {
  for (const tail of ["A", "A===", "AA=A", "?AAA", "AA#A", "AA=", "A=AA", "===="]) {
    expect(originalPreview(prefix + gif.slice(0, 16) + tail)).toBeNull();
  }
});
