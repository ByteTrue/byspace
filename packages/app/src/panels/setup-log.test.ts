import { describe, expect, it } from "vitest";
import { processCarriageReturns } from "./setup-log";

describe("workspace setup output", () => {
  it("retains command output and blank lines from a Windows shell", () => {
    expect(processCarriageReturns("ready\r\n\r\nsecond\r\n")).toBe("ready\n\nsecond\n");
  });

  it("keeps the last progress update before each newline", () => {
    expect(processCarriageReturns("10%\r90%\r100%\r\nok\nx\ry")).toBe("100%\nok\ny");
  });
});
