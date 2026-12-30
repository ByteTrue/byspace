import { describe, expect, it, vi } from "vitest";
import { resolveTerminalWorkspaceLink } from "./resolve-terminal-workspace-link";

function access() {
  return {
    listDirectory: vi.fn().mockResolvedValue({ entries: [] }),
    getDirectorySuggestions: vi.fn().mockResolvedValue({ entries: [] }),
  };
}

describe("Terminal Workspace links", () => {
  it("resolves the exact nested directory when a same-name sibling exists", async () => {
    const connection = access();
    connection.listDirectory.mockResolvedValue({
      entries: [
        { path: "folder", kind: "directory" },
        { path: "parent/folder", kind: "directory" },
      ],
    });
    await expect(
      resolveTerminalWorkspaceLink({
        source: { path: "./parent/folder/", text: "./parent/folder/" },
        cwd: "/workspace",
        connection,
      }),
    ).resolves.toEqual({ path: "parent/folder", kind: "directory" });
    expect(connection.listDirectory).toHaveBeenCalledExactlyOnceWith("/workspace", "parent");
    expect(connection.getDirectorySuggestions).not.toHaveBeenCalled();
  });

  it("keeps the exact file line range", async () => {
    const connection = access();
    connection.listDirectory.mockResolvedValue({
      entries: [{ path: "src/file.ts", kind: "file" }],
    });
    await expect(
      resolveTerminalWorkspaceLink({
        source: {
          path: "/workspace/src/file.ts",
          text: "/workspace/src/file.ts:2-5",
          lineStart: 2,
          lineEnd: 5,
        },
        cwd: "/workspace",
        connection,
      }),
    ).resolves.toEqual({ path: "/workspace/src/file.ts", kind: "file", lineStart: 2, lineEnd: 5 });
  });

  it("rejects an ambiguous suffix and does not probe outside the Workspace", async () => {
    const connection = access();
    connection.getDirectorySuggestions.mockResolvedValue({
      entries: [
        { path: "a/file.ts", kind: "file" },
        { path: "b/file.ts", kind: "file" },
      ],
    });
    await expect(
      resolveTerminalWorkspaceLink({
        source: { path: "file.ts", text: "file.ts:2", lineStart: 2 },
        cwd: "/workspace",
        connection,
      }),
    ).resolves.toBeNull();
    expect(connection.listDirectory).toHaveBeenCalledTimes(1);
    await expect(
      resolveTerminalWorkspaceLink({
        source: { path: "/outside/file.ts", text: "/outside/file.ts" },
        cwd: "/workspace",
        connection,
      }),
    ).resolves.toBeNull();
    expect(connection.listDirectory).toHaveBeenCalledTimes(1);
  });

  it("keeps a missing explicit path or refused listing from falling through to a suffix match", async () => {
    const connection = access();
    connection.getDirectorySuggestions.mockResolvedValue({
      entries: [{ path: "other/src/file.ts", kind: "file" }],
    });
    await expect(
      resolveTerminalWorkspaceLink({
        source: { path: "src/file.ts", text: "src/file.ts" },
        cwd: "/workspace",
        connection,
      }),
    ).resolves.toBeNull();

    connection.listDirectory.mockRejectedValueOnce(new Error("refused"));
    await expect(
      resolveTerminalWorkspaceLink({
        source: { path: "file.ts", text: "file.ts:2", lineStart: 2 },
        cwd: "/workspace",
        connection,
      }),
    ).resolves.toBeNull();
    expect(connection.getDirectorySuggestions).not.toHaveBeenCalled();
  });

  it("drops the resolution if the input scope changes while the Host looks up the path", async () => {
    const connection = access();
    const reply = Promise.withResolvers<{ entries: { path: string; kind: "directory" }[] }>();
    connection.listDirectory.mockReturnValue(reply.promise);
    const attempt = new AbortController();
    const target = resolveTerminalWorkspaceLink({
      source: { path: "./folder/", text: "./folder/" },
      cwd: "/workspace",
      connection,
      isCurrent: () => !attempt.signal.aborted,
    });
    attempt.abort();
    reply.resolve({ entries: [{ path: "folder", kind: "directory" }] });
    await expect(target).resolves.toBeNull();
    expect(connection.getDirectorySuggestions).not.toHaveBeenCalled();
  });
});
