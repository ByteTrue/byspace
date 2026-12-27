import { describe, expect, it } from "vitest";
import { keyboardShortcutsAvailable } from "./keyboard-availability";

describe("keyboardShortcutsAvailable", () => {
  it("matches the environments where the shortcut dispatcher runs", () => {
    expect(keyboardShortcutsAvailable(false)).toBe(true);
    expect(keyboardShortcutsAvailable(true)).toBe(false);
  });
});
