import { describe, expect, it } from "vitest";
import {
  resolveWorkingDiffComparisonFromState,
  selectWorkingDiffComparisonInState,
  workingDiffComparisonKey,
} from "./state";

const checkout = { serverId: "server-1", workspaceId: "workspace-1", cwd: "/repo" };

describe("working diff comparison", () => {
  it("scopes selection to the workspace and host rather than a panel", () => {
    const otherWorkspace = { ...checkout, workspaceId: "workspace-2" };
    const otherHost = { ...checkout, serverId: "server-2" };
    const initial = { overrides: {} };
    expect(resolveWorkingDiffComparisonFromState(initial, checkout)).toBe("all");

    const selected = selectWorkingDiffComparisonInState(initial, {
      ...checkout,
      comparison: "base",
    });
    expect(resolveWorkingDiffComparisonFromState(selected, checkout)).toBe("base");
    expect(resolveWorkingDiffComparisonFromState(selected, otherWorkspace)).toBe("all");
    expect(resolveWorkingDiffComparisonFromState(selected, otherHost)).toBe("all");
    expect(workingDiffComparisonKey({ ...checkout, workspaceId: null, cwd: "/repo/" })).toBe(
      "working-diff:server=server-1:cwd=%2Frepo",
    );
  });
});
