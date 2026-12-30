import { describe, expect, it } from "vitest";
import type { WorkspaceLabelDefinition } from "@/protocol/workspace-labels";
import type { PrHint } from "@/git/pr-hint";
import { DEFAULT_SIDEBAR_CHECKS_DISPLAY } from "@/sidebar/display-preferences/checks-display";
import { DEFAULT_SIDEBAR_ROW_ITEMS } from "@/sidebar/display-preferences/row-items";
const projectVisible = { ...DEFAULT_SIDEBAR_ROW_ITEMS, project: true };
import { selectMetaRowItems } from "./meta-items";
import type { WorkspaceServiceSummary } from "./service-summary";

const PR_HINT: PrHint = {
  url: "https://github.com/acme/app/pull/7",
  number: 7,
  state: "open",
  forge: "github",
  checksStatus: "success",
};

const SERVICE: WorkspaceServiceSummary = { name: "web", health: null };

const LABELS: WorkspaceLabelDefinition[] = [{ name: "Urgent", color: "red" }];

function select(overrides: Partial<Parameters<typeof selectMetaRowItems>[0]> = {}) {
  return selectMetaRowItems({
    projectName: "BySpace",
    hasHostBadge: true,
    prHint: PR_HINT,
    serviceSummary: SERVICE,
    labels: LABELS,
    visible: projectVisible,
    checksDisplay: DEFAULT_SIDEBAR_CHECKS_DISPLAY,
    ...overrides,
  });
}

const kinds = (items: ReturnType<typeof selectMetaRowItems>) => items.map((item) => item.kind);

describe("selectMetaRowItems", () => {
  it("toggles branch and project independently", () => {
    expect(
      kinds(select({ visible: DEFAULT_SIDEBAR_ROW_ITEMS, currentBranch: "main" })),
    ).not.toContain("project");
    expect(
      select({ visible: { ...DEFAULT_SIDEBAR_ROW_ITEMS, branch: true }, currentBranch: "main" })[0],
    ).toEqual({ kind: "branch", name: "main" });
  });
  it("puts the project item first when a project name is provided", () => {
    expect(kinds(select())).toEqual([
      "project",
      "host",
      "changeRequest",
      "checks",
      "services",
      "labels",
    ]);
  });

  it("reads identity, then the change, then its state, then what is running, then labels", () => {
    expect(kinds(select({ projectName: null }))).toEqual([
      "host",
      "changeRequest",
      "checks",
      "services",
      "labels",
    ]);
  });

  it("omits what the workspace does not have", () => {
    expect(
      kinds(
        select({
          projectName: null,
          hasHostBadge: false,
          prHint: null,
          serviceSummary: null,
          labels: [],
        }),
      ),
    ).toEqual([]);
  });

  it("carries every label as one item, so the line keeps one separator however many there are", () => {
    const labels: WorkspaceLabelDefinition[] = [
      { name: "Urgent", color: "red" },
      { name: "Backend", color: "sky" },
    ];
    expect(select({ labels }).at(-1)).toEqual({ kind: "labels", labels });
  });

  it.each([
    ["changeRequest", ["project", "host", "checks", "services", "labels"]],
    ["services", ["project", "host", "changeRequest", "checks", "labels"]],
    ["labels", ["project", "host", "changeRequest", "checks", "services"]],
  ] as const)("drops %s and only %s when it is switched off", (item, expected) => {
    expect(kinds(select({ visible: { ...projectVisible, [item]: false } }))).toEqual(expected);
  });

  it("drops checks and only checks when they are hidden", () => {
    expect(kinds(select({ checksDisplay: "none" }))).toEqual([
      "project",
      "host",
      "changeRequest",
      "services",
      "labels",
    ]);
  });

  it("keeps checks when the change request is hidden", () => {
    // Each control answers for itself. A checks setting that drew nothing because a different
    // switch was off would be lying about its own state.
    const items = select({ visible: { ...projectVisible, changeRequest: false } });
    expect(kinds(items)).toEqual(["project", "host", "checks", "services", "labels"]);
  });

  it("draws nothing for checks when both are off", () => {
    const items = select({
      visible: { ...projectVisible, changeRequest: false },
      checksDisplay: "none",
    });
    expect(kinds(items)).toEqual(["project", "host", "services", "labels"]);
  });

  it("carries the resolved check summary rather than the raw hint", () => {
    const checks = select().find((item) => item.kind === "checks");
    expect(checks).toEqual({
      kind: "checks",
      summary: { state: "passed", completed: 1, total: 1 },
      label: true,
    });
  });

  it("keeps the check summary but drops its word when only the icon is wanted", () => {
    const checks = select({ checksDisplay: "icon" }).find((item) => item.kind === "checks");
    expect(checks).toEqual({
      kind: "checks",
      summary: { state: "passed", completed: 1, total: 1 },
      label: false,
    });
  });

  it("keeps a change request whose forge reports no checks", () => {
    const items = select({ prHint: { ...PR_HINT, checksStatus: undefined } });
    expect(kinds(items)).toEqual(["project", "host", "changeRequest", "services", "labels"]);
  });

  it("hangs the same-name cue on the project item, not beside it as a peer", () => {
    expect(select({ projectNameCue: "mac-mini · ~/dev/chat" })).toContainEqual({
      kind: "project",
      name: "BySpace",
      cue: "mac-mini · ~/dev/chat",
    });
  });

  it("carries no cue when the name is unambiguous", () => {
    expect(select()).toContainEqual({ kind: "project", name: "BySpace", cue: null });
  });

  it("drops the cue when no project name is provided", () => {
    const items = select({ projectName: null, projectNameCue: "mac-mini · ~/dev/chat" });
    expect(items.some((item) => item.kind === "project")).toBe(false);
  });
});
