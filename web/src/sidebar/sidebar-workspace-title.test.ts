import { describe, expect, it } from "vitest";
import {
  resolveSidebarWorkspaceAccessibilityLabel,
  resolveSidebarWorkspacePrimaryLabel,
} from "@/sidebar/sidebar-workspace-title";

describe("resolveSidebarWorkspacePrimaryLabel", () => {
  it("uses the derived runtime workspace name directly", () => {
    expect(
      resolveSidebarWorkspacePrimaryLabel({
        workspace: { name: "feat/search" },
      }),
    ).toBe("feat/search");

    expect(
      resolveSidebarWorkspacePrimaryLabel({
        workspace: { name: "Chief" },
      }),
    ).toBe("Chief");
  });
});

describe("resolveSidebarWorkspaceAccessibilityLabel", () => {
  it("includes the visible host badge with the workspace label", () => {
    const label = resolveSidebarWorkspaceAccessibilityLabel({
      workspace: { name: "feat/search", statusBucket: "done" },
      hostBadgeLabel: "Build host",
    });

    expect(label).toBe("feat/search, Build host");
  });

  it("owns every visual row contributor in one accessible label", () => {
    const label = resolveSidebarWorkspaceAccessibilityLabel({
      workspace: {
        name: "fix/search",
        statusBucket: "running",
      },
      leadingProjectName: "Search project",
      hostBadgeLabel: "Build host",
      pullRequestLabel: "Pull request 42",
      serviceLabel: "Service web running",
    });

    expect(label).toBe(
      "Search project, fix/search, Build host, Pull request 42, Service web running, Working",
    );
  });

  it("omits the idle status from the workspace label", () => {
    const label = resolveSidebarWorkspaceAccessibilityLabel({
      workspace: { name: "fix/search", statusBucket: "done" },
      leadingProjectName: "Search project",
      hostBadgeLabel: "Build host",
    });

    expect(label).toBe("Search project, fix/search, Build host");
  });
});
