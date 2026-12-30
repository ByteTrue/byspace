import { describe, expect, it } from "vitest";
import { createHardwareKeyboardPresence } from "./keyboard-availability";

describe("hardware keyboard presence", () => {
  it("makes a fine-pointer browser eligible independently of layout width", () => {
    const pointer = { matches: true, addEventListener() {}, removeEventListener() {} };
    expect(createHardwareKeyboardPresence(pointer, null).getSnapshot()).toBe(true);
  });

  it("keeps a touch browser in multiline mode until hardware is observed", () => {
    expect(createHardwareKeyboardPresence(null, null).getSnapshot()).toBe(false);
  });
});
