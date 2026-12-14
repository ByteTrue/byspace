import { describe, expect, it } from "vitest";
import type { CommandCenterContribution } from "./contributions";
import {
  buildContributionSections,
  joinSubtitleParts,
  moveActiveResultId,
  PINNED_SECTION_BAND,
  preserveActiveResultId,
  projectCommandCenterRows,
  type CommandCenterWorkspaceResult,
} from "./results";
import { createWorkspaceRanker } from "./workspace-search";

function contribution(input: {
  id: string;
  group: string;
  groupRank: number;
  visibility?: "always" | "query";
}): CommandCenterContribution {
  return {
    ...input,
    rank: 0,
    keywords: [input.id],
    visibility: input.visibility ?? "always",
    run: () => undefined,
    presentation: {
      kind: "action",
      title: input.id,
      sectionTitle: input.group,
    },
  };
}

function action(input: {
  id: string;
  group: string;
  groupRank: number;
  rank?: number;
  title: string;
  subtitle?: string;
  keywords?: readonly string[];
  visibility?: "always" | "query";
}): CommandCenterContribution {
  return {
    id: input.id,
    group: input.group,
    groupRank: input.groupRank,
    rank: input.rank ?? 0,
    keywords: input.keywords ?? [],
    visibility: input.visibility ?? "always",
    run: () => undefined,
    presentation: {
      kind: "action",
      title: input.title,
      subtitle: input.subtitle,
      sectionTitle: input.group,
    },
  };
}

function choice(input: {
  id: string;
  group: string;
  groupRank: number;
  rank?: number;
  path: readonly [string, ...string[]];
  keywords?: readonly string[];
}): CommandCenterContribution {
  return {
    id: input.id,
    group: input.group,
    groupRank: input.groupRank,
    rank: input.rank ?? 0,
    keywords: input.keywords ?? [],
    visibility: "query",
    run: () => undefined,
    presentation: { kind: "choice", path: input.path, selected: false },
  };
}

function schedulesAction(): CommandCenterContribution {
  return action({
    id: "schedules",
    group: "actions",
    groupRank: 0,
    rank: 4,
    title: "Schedules",
    keywords: ["schedules", "scheduled", "automation", "recurring"],
  });
}

function autoModeChoice(): CommandCenterContribution {
  return choice({
    id: "mode:auto",
    group: "modes",
    groupRank: 1.2,
    path: ["Mode", "Auto mode"],
    keywords: ["access", "permission", "approval", "mode"],
  });
}

function workspace(
  id: string,
  title = id,
  subtitle = "host",
  activityAt: Date | null = null,
): CommandCenterWorkspaceResult {
  return {
    kind: "workspace",
    serverId: "server",
    workspaceId: "workspace",
    id,
    title,
    subtitle,
    project: { viewKey: "project", name: "project", iconDataUri: null },
    changeRequestNumber: null,
    activityAt,
    agents: [],
    matchedAgent: null,
    archivedAgentId: null,
    background: false,
    run: () => undefined,
    openAgent: () => undefined,
  };
}

function minutesAgo(minutes: number): Date {
  return new Date(Date.UTC(2026, 9, 18, 12, 0) - minutes * 60_000);
}

function sectionResultIds(sections: ReturnType<typeof buildContributionSections>): string[] {
  const ids: string[] = [];
  for (const section of sections) {
    for (const result of section.results) ids.push(result.id);
  }
  return ids;
}

const resultId = (result: { id: string }) => result.id;

describe("Command Center result projection", () => {
  it("query-gates model choices and orders the sections into groups", () => {
    const contributions = [
      contribution({ id: "settings", group: "actions", groupRank: 0 }),
      contribution({ id: "opus", group: "models", groupRank: 1, visibility: "query" }),
    ];
    const emptySections = buildContributionSections(contributions, "");
    expect(sectionResultIds(emptySections)).toEqual(["settings"]);

    const sections = buildContributionSections(contributions, "o");
    const projection = projectCommandCenterRows([
      ...sections,
      {
        id: "workspaces",
        band: PINNED_SECTION_BAND,
        rank: 2,
        title: "Workspaces",
        results: [workspace("workspace:1")],
      },
    ]);
    const groupIds = projection.groups.map((group) => [group.key, group.results.map(resultId)]);
    expect(groupIds).toEqual([
      ["models", ["opus"]],
      ["workspaces", ["workspace:1"]],
    ]);
    expect(projection.selectableResults.map(resultId)).toEqual(["opus", "workspace:1"]);
  });

  it("shows query-only actions only when their group matches a search", () => {
    const contributions = [
      contribution({ id: "settings", group: "actions", groupRank: 0 }),
      contribution({ id: "home", group: "actions", groupRank: 0, visibility: "query" }),
    ];

    expect(sectionResultIds(buildContributionSections(contributions, ""))).toEqual(["settings"]);
    expect(sectionResultIds(buildContributionSections(contributions, "home"))).toEqual(["home"]);
  });

  it("lists query-only actions without a query when asked to browse them", () => {
    const contributions = [
      contribution({ id: "settings", group: "actions", groupRank: 0 }),
      contribution({ id: "opus", group: "models", groupRank: 1, visibility: "query" }),
    ];

    expect(
      sectionResultIds(buildContributionSections(contributions, "", { includeQueryOnly: true })),
    ).toEqual(["settings", "opus"]);
  });

  it("preserves active selection by id and falls back to the first result", () => {
    const first = workspace("workspace:first");
    const second = workspace("workspace:second");
    expect(preserveActiveResultId(second.id, [first, second])).toBe(second.id);
    expect(preserveActiveResultId("missing", [first, second])).toBe(first.id);
    expect(preserveActiveResultId(first.id, [])).toBeNull();
  });

  it("wraps keyboard selection in both directions", () => {
    const first = workspace("workspace:first");
    const second = workspace("workspace:second");
    expect(moveActiveResultId(second.id, [first, second], "next")).toBe(first.id);
    expect(moveActiveResultId(first.id, [first, second], "previous")).toBe(second.id);
  });
});

describe("Command Center relevance ordering", () => {
  it("ranks a label match above a hidden-keyword match at every prefix", () => {
    for (const query of ["a", "au", "aut", "auto"]) {
      const sections = buildContributionSections([schedulesAction(), autoModeChoice()], query);
      expect(
        sections.map((section) => section.id),
        `query ${query}`,
      ).toEqual(["modes", "actions"]);
      expect(sectionResultIds(sections), `query ${query}`).toEqual(["mode:auto", "schedules"]);
    }
  });

  it("prefers a visible label over an exact hidden keyword", () => {
    const sections = buildContributionSections(
      [
        action({
          id: "schedules",
          group: "actions",
          groupRank: 0,
          rank: 0,
          title: "Schedules",
          keywords: ["automation"],
        }),
        action({
          id: "automation-hub",
          group: "actions",
          groupRank: 0,
          rank: 1,
          title: "Automation hub",
        }),
      ],
      "automation",
    );

    expect(sectionResultIds(sections)).toEqual(["automation-hub", "schedules"]);
  });

  it("does not flip a higher-ranked prefix match when a shorter title completes on the last letter", () => {
    const contributions = [
      action({
        id: "workspace:rename",
        group: "workspace",
        groupRank: -1,
        rank: 21,
        title: "Rename workspace",
      }),
      action({
        id: "tab:rename-current",
        group: "workspace",
        groupRank: -1,
        rank: 33,
        title: "Rename",
      }),
    ];

    for (const query of ["r", "re", "ren", "rena", "renam", "rename"]) {
      expect(sectionResultIds(buildContributionSections(contributions, query)), query).toEqual([
        "workspace:rename",
        "tab:rename-current",
      ]);
    }
  });

  it("does not let a mid-phrase whole word leapfrog a start-of-title prefix mid-word", () => {
    const contributions = [
      action({
        id: "workspace:pin",
        group: "workspace",
        groupRank: -1,
        rank: 20,
        title: "Pin to top",
      }),
      action({
        id: "workspace:toggle-explorer-sidebar",
        group: "workspace",
        groupRank: -1,
        rank: 25,
        title: "Toggle Explorer sidebar",
      }),
    ];

    for (const query of ["t", "to"]) {
      expect(sectionResultIds(buildContributionSections(contributions, query)), query).toEqual([
        "workspace:toggle-explorer-sidebar",
        "workspace:pin",
      ]);
    }
  });
});

describe("workspace ranking", () => {
  const rank = (rows: readonly CommandCenterWorkspaceResult[], query: string) =>
    createWorkspaceRanker()(rows, query).map((row) => row.id);

  it("puts the best match first even when it sorts last alphabetically", () => {
    const rows = [
      workspace("a", "Zebra design system"),
      workspace("b", "Alpha lab notes"),
      workspace("c", "Label as Design"),
    ];

    expect(rank(rows, "lab des")).toEqual(["c"]);
  });

  it("orders rows in the same match tier by recency, not by where the word sits", () => {
    const rows = [
      workspace("older", "Deliver sidebar usage", "host", minutesAgo(60)),
      workspace("newer", "design the cli interface to expose usage data", "host", minutesAgo(5)),
    ];

    expect(rank(rows, "usage")).toEqual(["newer", "older"]);
  });

  it("keeps a better match tier above a more recent weaker match", () => {
    const rows = [
      workspace("subsequence", "Fix stuck toast", "fix/updating-messages", minutesAgo(1)),
      workspace("whole-word", "Usage hover card", "host", minutesAgo(600)),
    ];

    expect(rank(rows, "usage")).toEqual(["whole-word", "subsequence"]);
  });

  it("drops a row when one token matches nothing", () => {
    const rows = [workspace("a", "Label as Design")];

    expect(rank(rows, "lab zzz")).toEqual([]);
  });
});

describe("joinSubtitleParts", () => {
  it("joins all present parts with a middle dot", () => {
    expect(joinSubtitleParts(["a", "b", "c"])).toBe("a · b · c");
  });

  it("drops null and undefined parts", () => {
    expect(joinSubtitleParts(["host", null, "master"])).toBe("host · master");
    expect(joinSubtitleParts(["host", undefined, "master"])).toBe("host · master");
  });
});
