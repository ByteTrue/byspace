import type { CommandCenterContribution } from "./contributions";
import {
  buildContributionSections,
  LEADING_SECTION_BAND,
  PINNED_SECTION_BAND,
  type CommandCenterFileResult,
  type CommandCenterResultSection,
  type CommandCenterWorkspaceResult,
} from "./results";
import type { CommandCenterTab } from "./tabs";
import type { WorkspaceRanker } from "./workspace-search";

/**
 * How many workspaces All leads with before anything is typed. Background workspaces are left
 * out, as the sidebar leaves them out by default.
 */
const RECENT_WORKSPACE_LIMIT = 3;

export interface CommandCenterSectionTitles {
  recentWorkspaces: string;
  workspaces: string;
  files: string;
  archived: string;
  recentlyArchived: string;
  showAllArchived: string;
}

export interface CommandCenterSectionsInput {
  tab: CommandCenterTab;
  showAllArchived(): void;
  query: string;
  rankWorkspaces: WorkspaceRanker;
  workspaces: readonly CommandCenterWorkspaceResult[];
  /** Host results for the current query, newest first at rest. */
  archivedWorkspaces: readonly CommandCenterWorkspaceResult[];
  /**
   * The host matched the archived workspaces for this exact query. Its search forgives typos,
   * so its matches stay even when the app cannot score them. Results from the previous
   * query must match on their own.
   */
  archivedMatchedByHost: boolean;
  /**
   * The sidebar's Show background preference. Without a query, Workspaces lists background
   * workspaces only when the sidebar does; a query finds them either way.
   */
  showBackground: boolean;
  /** The open workspace's result ID. Recent workspaces leaves it out: the user is already there. */
  currentWorkspaceId: string | null;
  contributions: readonly CommandCenterContribution[];
  files: readonly CommandCenterFileResult[];
  titles: CommandCenterSectionTitles;
}

function recentWorkspacesSection(input: CommandCenterSectionsInput): CommandCenterResultSection {
  const recent = input
    .rankWorkspaces(input.workspaces, "")
    .filter((workspace) => workspace.id !== input.currentWorkspaceId && !workspace.background)
    .slice(0, RECENT_WORKSPACE_LIMIT);
  return {
    id: "recent-workspaces",
    band: LEADING_SECTION_BAND,
    rank: 0,
    title: input.titles.recentWorkspaces,
    results: recent,
  };
}

/** Keep active results in their own section when archived matches arrive. */
function workspacesSection(input: CommandCenterSectionsInput): CommandCenterResultSection {
  const listed =
    input.query.trim() || input.showBackground
      ? input.workspaces
      : input.workspaces.filter((workspace) => !workspace.background);
  const active = input.rankWorkspaces(listed, input.query);
  return {
    id: "workspaces",
    band: PINNED_SECTION_BAND,
    rank: 2,
    title: input.titles.workspaces,
    results: active,
  };
}

function archiveSection(input: CommandCenterSectionsInput): CommandCenterResultSection {
  const preview = !input.query.trim() && input.tab !== "archived";
  const limit = input.tab === "all" ? 2 : 3;
  const rows = input.rankWorkspaces(input.archivedWorkspaces, input.query, {
    keepUnmatched: input.archivedMatchedByHost,
  });
  const results: CommandCenterResultSection["results"][number][] = preview
    ? rows.slice(0, limit)
    : rows;
  if (preview && rows.length > 0) {
    const run = input.showAllArchived;
    results.push({
      id: "archive.show-all",
      kind: "contribution",
      run,
      contribution: {
        id: "archive.show-all",
        group: "archived",
        groupRank: 0,
        rank: 0,
        keywords: [],
        visibility: "always",
        run,
        presentation: { kind: "action", title: input.titles.showAllArchived },
      },
    });
  }
  const heading =
    preview && input.tab === "all" ? input.titles.recentlyArchived : input.titles.archived;
  return {
    id: "archived",
    band: preview && input.tab === "all" ? LEADING_SECTION_BAND : PINNED_SECTION_BAND,
    rank: 3,
    title: input.tab === "archived" ? undefined : heading,
    results,
  };
}
function filesSection(input: CommandCenterSectionsInput): CommandCenterResultSection {
  return {
    id: "files",
    band: PINNED_SECTION_BAND,
    rank: 4,
    title: input.titles.files,
    results: input.files,
  };
}

/**
 * The sections a tab shows. All mixes every kind and leads with recent workspaces until
 * something is typed; every other tab lists everything of its one kind.
 */
export function buildCommandCenterSections(
  input: CommandCenterSectionsInput,
): CommandCenterResultSection[] {
  switch (input.tab) {
    case "all": {
      const actions = buildContributionSections(input.contributions, input.query);
      if (!input.query.trim())
        return [recentWorkspacesSection(input), archiveSection(input), ...actions];
      return [...actions, workspacesSection(input), archiveSection(input), filesSection(input)];
    }
    case "workspaces":
      return [workspacesSection(input), archiveSection(input)];
    case "archived":
      return [archiveSection(input)];
    case "files":
      return [filesSection(input)];
    case "actions":
      return buildContributionSections(input.contributions, input.query, {
        includeQueryOnly: true,
      });
  }
}
