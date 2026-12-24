import { describe, expect, it } from "vitest";
import {
  describeWorkspaceFilePath,
  selectWorkspaceFileSearchEntries,
  workspaceFileSearchQueryKey,
  type WorkspaceFileSearchResult,
} from "./workspace-file-search-model";

describe("describeWorkspaceFilePath", () => {
  it("separates a workspace-relative file into its row labels", () => {
    expect(describeWorkspaceFilePath("src/components/message.tsx")).toEqual({
      path: "src/components/message.tsx",
      name: "message.tsx",
      directory: "src/components",
    });
  });

  it("normalizes Windows separators before opening or presenting a file", () => {
    expect(describeWorkspaceFilePath("src\\components\\message.tsx")).toEqual({
      path: "src/components/message.tsx",
      name: "message.tsx",
      directory: "src/components",
    });
  });

  it("keeps root files free of a redundant directory label", () => {
    expect(describeWorkspaceFilePath("package.json")).toEqual({
      path: "package.json",
      name: "package.json",
      directory: "",
    });
  });
});

describe("workspace file search identity", () => {
  const serverId = "server-1";
  const cwd = "/tmp/repo";
  const entries = [
    describeWorkspaceFilePath("src/needle.ts"),
    describeWorkspaceFilePath("docs/needle-guide.md"),
    describeWorkspaceFilePath("src/other.ts"),
  ];
  const result: WorkspaceFileSearchResult = { serverId, cwd, epoch: 4, entries };

  it("keys file searches by server and directory without workspace or connection epoch", () => {
    expect(workspaceFileSearchQueryKey(serverId, cwd, "needle")).toEqual([
      "command-center-files",
      serverId,
      cwd,
      "needle",
    ]);
    expect(workspaceFileSearchQueryKey(serverId, "/tmp/other", "needle")).not.toEqual(
      workspaceFileSearchQueryKey(serverId, cwd, "needle"),
    );
    expect(workspaceFileSearchQueryKey("server-2", cwd, "needle")).not.toEqual(
      workspaceFileSearchQueryKey(serverId, cwd, "needle"),
    );
    expect(workspaceFileSearchQueryKey(serverId, cwd, "other")).not.toEqual(
      workspaceFileSearchQueryKey(serverId, cwd, "needle"),
    );
  });

  it("returns matching entries for the current server, directory and connection epoch", () => {
    expect(
      selectWorkspaceFileSearchEntries({
        active: true,
        failed: false,
        loading: false,
        serverId,
        cwd,
        epoch: 4,
        query: "needle",
        data: result,
      }),
    ).toEqual(entries);
  });

  it("drops results from another server, directory or connection epoch", () => {
    const base = {
      active: true,
      failed: false,
      loading: false,
      serverId,
      cwd,
      epoch: 4,
      query: "needle",
      data: result,
    };
    expect(selectWorkspaceFileSearchEntries({ ...base, serverId: "server-2" })).toEqual([]);
    expect(selectWorkspaceFileSearchEntries({ ...base, cwd: "/tmp/other" })).toEqual([]);
    expect(selectWorkspaceFileSearchEntries({ ...base, epoch: 5 })).toEqual([]);
    expect(selectWorkspaceFileSearchEntries({ ...base, cwd: null })).toEqual([]);
    expect(selectWorkspaceFileSearchEntries({ ...base, data: null })).toEqual([]);
  });

  it("keeps only matching rows while loading and hides failed or inactive results", () => {
    const base = {
      active: true,
      failed: false,
      loading: false,
      serverId,
      cwd,
      epoch: 4,
      query: "needle",
      data: result,
    };
    expect(selectWorkspaceFileSearchEntries({ ...base, loading: true })).toEqual([
      entries[0],
      entries[1],
    ]);
    expect(selectWorkspaceFileSearchEntries({ ...base, failed: true })).toEqual([]);
    expect(selectWorkspaceFileSearchEntries({ ...base, active: false })).toEqual([]);
  });
});
