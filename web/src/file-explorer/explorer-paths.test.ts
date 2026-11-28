import { describe, expect, it } from "vitest";
import { buildAbsoluteExplorerPath } from "./explorer-paths";

describe("buildAbsoluteExplorerPath", () => {
  it("builds a POSIX absolute path from a relative explorer path", () => {
    expect(
      buildAbsoluteExplorerPath({
        workspaceRoot: "/workspaces/byspace",
        entryPath: "packages/app/src/file-explorer/file-explorer-pane.tsx",
      }),
    ).toBe("/workspaces/byspace/packages/app/src/file-explorer/file-explorer-pane.tsx");
  });

  it("returns workspace root when entry path points to explorer root", () => {
    expect(
      buildAbsoluteExplorerPath({
        workspaceRoot: "/workspaces/byspace",
        entryPath: ".",
      }),
    ).toBe("/workspaces/byspace");
  });

  it("trims trailing separators from workspace root before joining", () => {
    expect(
      buildAbsoluteExplorerPath({
        workspaceRoot: "/workspaces/byspace/",
        entryPath: "README.md",
      }),
    ).toBe("/workspaces/byspace/README.md");
  });

  it("builds a Windows absolute path with backslash separators", () => {
    expect(
      buildAbsoluteExplorerPath({
        workspaceRoot: "C:\\repo\\byspace",
        entryPath: "packages/app/src/file-explorer/file-explorer-pane.tsx",
      }),
    ).toBe("C:\\repo\\byspace\\packages\\app\\src\\file-explorer\\file-explorer-pane.tsx");
  });

  it("passes through an already-absolute entry path", () => {
    expect(
      buildAbsoluteExplorerPath({
        workspaceRoot: "/workspaces/byspace",
        entryPath: "/tmp/another/location.txt",
      }),
    ).toBe("/tmp/another/location.txt");
  });
});
