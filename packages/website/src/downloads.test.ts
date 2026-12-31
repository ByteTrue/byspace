import { describe, expect, it } from "vitest";
import { sourceUrl, windowsGuide } from "./downloads";

describe("BySpace local builds", () => {
  it("links only to this project and its own instructions", () => {
    expect(sourceUrl).toBe("https://github.com/ByteTrue/byspace");
    expect(windowsGuide("en").href).toBe("/docs/installation");
    expect(windowsGuide("zh-CN").href).toBe("/zh-CN/docs/installation");
  });
});
