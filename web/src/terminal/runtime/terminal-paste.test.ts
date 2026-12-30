import { describe, expect, it } from "vitest";

import { encodeTerminalPaste } from "./terminal-paste";

describe("terminal paste encoding", () => {
  it("sends pasted text unchanged when bracketed paste mode is off", () => {
    expect(encodeTerminalPaste({ text: "echo hello\n", bracketedPaste: false })).toEqual(
      "echo hello\n",
    );
  });

  it("wraps pasted text when bracketed paste mode is on", () => {
    expect(encodeTerminalPaste({ text: "echo hello\n", bracketedPaste: true })).toEqual(
      "\x1b[200~echo hello\n\x1b[201~",
    );
  });

  it("neutralizes embedded bracketed paste end markers before wrapping", () => {
    expect(
      encodeTerminalPaste({
        text: "echo safe\x1b[201~echo unsafe\n",
        bracketedPaste: true,
      }),
    ).toEqual("\x1b[200~echo safe[201~echo unsafe\n\x1b[201~");
  });
});
