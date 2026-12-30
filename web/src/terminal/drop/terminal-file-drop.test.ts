import { describe, expect, it } from "vitest";
import {
  isTerminalDragLeaveOutside,
  isTerminalFileDrag,
  prepareDroppedPathForTerminal,
  prepareDroppedPathsForTerminal,
} from "./terminal-file-drop";

function dataTransfer(input: { types?: string[]; files?: object[] }): {
  types: string[];
  files: object[];
} {
  return {
    types: input.types ?? [],
    files: input.files ?? [],
  };
}

class FakeDropNode extends EventTarget {
  constructor(private readonly children: readonly EventTarget[] = []) {
    super();
  }

  contains(other: EventTarget | null): boolean {
    return other !== null && this.children.includes(other);
  }
}

function makeNode(children: readonly EventTarget[] = []): FakeDropNode {
  return new FakeDropNode(children);
}

describe("terminal file drop", () => {
  it("detects file drags", () => {
    expect(isTerminalFileDrag(dataTransfer({ types: ["Files"] }))).toBe(true);
    expect(isTerminalFileDrag(dataTransfer({ types: ["text/plain"] }))).toBe(false);
    expect(isTerminalFileDrag(null)).toBe(false);
  });

  it("keeps drag highlight active when moving between terminal children", () => {
    const child = makeNode();
    const outside = makeNode();
    const root = makeNode([child]);

    expect(isTerminalDragLeaveOutside({ currentTarget: root, relatedTarget: child })).toBe(false);
    expect(isTerminalDragLeaveOutside({ currentTarget: root, relatedTarget: outside })).toBe(true);
    expect(isTerminalDragLeaveOutside({ currentTarget: root, relatedTarget: null })).toBe(true);
    expect(isTerminalDragLeaveOutside({ currentTarget: null, relatedTarget: child })).toBe(true);
  });

  it("quotes host paths without changing shell metacharacters or Unicode", () => {
    expect(prepareDroppedPathForTerminal("/tmp/my image.png")).toBe("'/tmp/my image.png'");
    expect(prepareDroppedPathForTerminal("/tmp/a$(touch bad).png")).toBe(
      "'/tmp/a$(touch bad).png'",
    );
    expect(prepareDroppedPathForTerminal("/tmp/it's 雪.png")).toBe("'/tmp/it'\\''s 雪.png'");
  });

  it("preserves Windows spaces and single quotes and rejects shell-dependent expansions", () => {
    expect(prepareDroppedPathForTerminal("C:\\uploads\\it's 雪.txt")).toBe(
      `"C:\\uploads\\it's 雪.txt"`,
    );
    expect(() => prepareDroppedPathForTerminal("C:\\uploads\\%PATH%.txt")).toThrow();
    expect(() => prepareDroppedPathForTerminal("C:\\uploads\\$HOME.txt")).toThrow();
    expect(() => prepareDroppedPathForTerminal("/tmp/a\ncommand")).toThrow();
  });

  it("joins multiple dropped paths for one terminal input", () => {
    expect(prepareDroppedPathsForTerminal(["/tmp/a.png", "/tmp/b c.png"])).toBe(
      "'/tmp/a.png' '/tmp/b c.png'",
    );
  });
});
