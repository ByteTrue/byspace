import { describe, expect, it, vi } from "vitest";
import * as Clipboard from "expo-clipboard";
import { copyToClipboard } from "./copy-to-clipboard";

vi.mock("expo-clipboard", () => ({ setStringAsync: vi.fn() }));

describe("copyToClipboard", () => {
  it("resolves only after the platform confirms the write", async () => {
    vi.mocked(Clipboard.setStringAsync).mockResolvedValueOnce(true);
    await expect(copyToClipboard("sample")).resolves.toBeUndefined();
    expect(Clipboard.setStringAsync).toHaveBeenCalledWith("sample");
  });
  it("does not retry a browser refusal via the legacy copy path", async () => {
    const writeText = vi.fn().mockRejectedValue(new Error("denied"));
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    const platform = vi.mocked(Clipboard.setStringAsync);
    platform.mockClear();
    try {
      await expect(copyToClipboard("sample")).rejects.toThrow("denied");
      expect(platform).not.toHaveBeenCalled();
    } finally {
      vi.unstubAllGlobals();
    }
  });
  it("reports a refused WebView write without echoing the text", async () => {
    vi.mocked(Clipboard.setStringAsync).mockResolvedValueOnce(false);
    await expect(copyToClipboard("sample")).rejects.toThrow(/^Clipboard write failed$/);
  });
  it("propagates an unavailable clipboard", async () => {
    vi.mocked(Clipboard.setStringAsync).mockRejectedValueOnce(new Error("unavailable"));
    await expect(copyToClipboard("sample")).rejects.toThrow("unavailable");
  });
});
