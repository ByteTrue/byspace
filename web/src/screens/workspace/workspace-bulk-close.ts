import type { DaemonConnection } from "@/daemon/daemon-connection";
import type { WorkspaceTabDescriptor } from "@/screens/workspace/workspace-tabs-types";
import { i18n } from "@/i18n/i18next";

export interface BulkCloseAgentTab {
  tabId: string;
  agentId: string;
}

export interface BulkCloseTerminalTab {
  tabId: string;
  terminalId: string;
}

export interface BulkCloseOtherTab {
  tabId: string;
  target: WorkspaceTabDescriptor["target"];
}

export interface BulkClosableTabGroups {
  archiveAgentTabs: BulkCloseAgentTab[];
  layoutOnlyAgentTabs: BulkCloseAgentTab[];
  terminalTabs: BulkCloseTerminalTab[];
  otherTabs: BulkCloseOtherTab[];
}

export interface BulkCloseArchivedAgent {
  agentId: string;
  archivedAt: string;
}

export type BulkCloseArchiveFailure =
  | { kind: "connection" }
  | { kind: "omitted" }
  | { kind: "rejected"; error: unknown };

export interface BulkCloseWorkspaceTabsResult {
  archivedAgents: BulkCloseArchivedAgent[];
  failedArchiveAgentTabs: BulkCloseAgentTab[];
  archiveFailure: BulkCloseArchiveFailure | null;
}

export type BulkCloseAgentTabPolicy = "archive" | "layout-only" | "non-closable" | "unavailable";

interface PlanBulkCloseRetryInput {
  failedTabs: ReadonlyArray<BulkCloseAgentTab>;
  openTabs: ReadonlyArray<Pick<WorkspaceTabDescriptor, "tabId" | "target">>;
  resolvePolicy: (agentId: string) => BulkCloseAgentTabPolicy;
}

export interface BulkCloseConfirmationLabels {
  all: (input: { agents: number; terminals: number; tabs: number }) => string;
  agentsAndTerminals: (input: { agents: number; terminals: number }) => string;
  terminalsAndTabs: (input: { terminals: number; tabs: number }) => string;
  agentsAndTabs: (input: { agents: number; tabs: number }) => string;
  terminals: (input: { terminals: number }) => string;
  tabs: (input: { tabs: number }) => string;
  agents: (input: { agents: number }) => string;
}

export const DEFAULT_BULK_CLOSE_CONFIRMATION_LABELS: BulkCloseConfirmationLabels = {
  all: ({ agents, terminals, tabs }) =>
    `This will archive ${agents} agent(s), close ${terminals} terminal(s), and close ${tabs} tab(s). Any running process in a closed terminal will be stopped immediately.`,
  agentsAndTerminals: ({ agents, terminals }) =>
    `This will archive ${agents} agent(s) and close ${terminals} terminal(s). Any running process in a closed terminal will be stopped immediately.`,
  terminalsAndTabs: ({ terminals, tabs }) =>
    `This will close ${terminals} terminal(s) and close ${tabs} tab(s). Any running process in a closed terminal will be stopped immediately.`,
  agentsAndTabs: ({ agents, tabs }) =>
    `This will archive ${agents} agent(s) and close ${tabs} tab(s).`,
  terminals: ({ terminals }) =>
    `This will close ${terminals} terminal(s). Any running process in a closed terminal will be stopped immediately.`,
  tabs: ({ tabs }) => `This will close ${tabs} tab(s).`,
  agents: ({ agents }) => `This will archive ${agents} agent(s).`,
};

export interface CloseWorkspaceTabWithCleanupInput {
  tabId: string;
  target?: WorkspaceTabDescriptor["target"];
}

export interface CloseBulkWorkspaceTabsInput {
  connection: Pick<DaemonConnection, "closeItems"> | null;
  groups: BulkClosableTabGroups;
  closeTab: (tabId: string, action: () => Promise<void>) => Promise<void>;
  closeWorkspaceTabWithCleanup: (input: CloseWorkspaceTabWithCleanupInput) => void;
  closeLayoutOnlyAgent: (agentId: string) => Promise<void>;
  logLabel: string;
  warn?: (message: string, payload: object) => void;
}

export function classifyBulkClosableTabs(
  tabs: WorkspaceTabDescriptor[],
  resolveAgentCloseKind: (agentId: string) => "archive" | "layout-only" | "non-closable" = () =>
    "archive",
): BulkClosableTabGroups {
  const groups: BulkClosableTabGroups = {
    archiveAgentTabs: [],
    layoutOnlyAgentTabs: [],
    terminalTabs: [],
    otherTabs: [],
  };

  for (const tab of tabs) {
    if (tab.target.kind === "agent") {
      const closeKind = resolveAgentCloseKind(tab.target.agentId);
      if (closeKind === "non-closable") {
        continue;
      }
      const agentTab = { tabId: tab.tabId, agentId: tab.target.agentId };
      if (closeKind === "layout-only") {
        groups.layoutOnlyAgentTabs.push(agentTab);
      } else {
        groups.archiveAgentTabs.push(agentTab);
      }
      continue;
    }
    if (tab.target.kind === "terminal") {
      groups.terminalTabs.push({ tabId: tab.tabId, terminalId: tab.target.terminalId });
      continue;
    }
    groups.otherTabs.push({ tabId: tab.tabId, target: tab.target });
  }

  return groups;
}

export function planBulkCloseRetry(input: PlanBulkCloseRetryInput): BulkClosableTabGroups {
  const groups: BulkClosableTabGroups = {
    archiveAgentTabs: [],
    layoutOnlyAgentTabs: [],
    terminalTabs: [],
    otherTabs: [],
  };
  const openTabsById = new Map(input.openTabs.map((tab) => [tab.tabId, tab]));
  for (const failedTab of input.failedTabs) {
    const openTab = openTabsById.get(failedTab.tabId);
    if (
      !openTab ||
      openTab.target.kind !== "agent" ||
      openTab.target.agentId !== failedTab.agentId
    ) {
      continue;
    }
    const policy = input.resolvePolicy(failedTab.agentId);
    if (policy === "archive") {
      groups.archiveAgentTabs.push({ ...failedTab });
    } else if (policy === "layout-only") {
      groups.layoutOnlyAgentTabs.push({ ...failedTab });
    }
  }
  return groups;
}

export function buildBulkCloseConfirmationMessage(
  input: BulkClosableTabGroups,
  labels: BulkCloseConfirmationLabels = DEFAULT_BULK_CLOSE_CONFIRMATION_LABELS,
): string {
  const { archiveAgentTabs, layoutOnlyAgentTabs, terminalTabs, otherTabs } = input;
  const tabCount = layoutOnlyAgentTabs.length + otherTabs.length;
  if (archiveAgentTabs.length > 0 && terminalTabs.length > 0 && tabCount > 0) {
    return labels.all({
      agents: archiveAgentTabs.length,
      terminals: terminalTabs.length,
      tabs: tabCount,
    });
  }
  if (archiveAgentTabs.length > 0 && terminalTabs.length > 0) {
    return labels.agentsAndTerminals({
      agents: archiveAgentTabs.length,
      terminals: terminalTabs.length,
    });
  }
  if (terminalTabs.length > 0 && tabCount > 0) {
    return labels.terminalsAndTabs({
      terminals: terminalTabs.length,
      tabs: tabCount,
    });
  }
  if (archiveAgentTabs.length > 0 && tabCount > 0) {
    return labels.agentsAndTabs({
      agents: archiveAgentTabs.length,
      tabs: tabCount,
    });
  }
  if (terminalTabs.length > 0) {
    return labels.terminals({ terminals: terminalTabs.length });
  }
  if (tabCount > 0) {
    return labels.tabs({ tabs: tabCount });
  }
  return labels.agents({ agents: archiveAgentTabs.length });
}

export async function closeBulkWorkspaceTabs(
  input: CloseBulkWorkspaceTabsInput,
): Promise<BulkCloseWorkspaceTabsResult> {
  const {
    connection,
    groups,
    closeTab,
    closeWorkspaceTabWithCleanup,
    closeLayoutOnlyAgent,
    logLabel,
    warn,
  } = input;
  const archiveAgentIds = groups.archiveAgentTabs.map((tab) => tab.agentId);
  const terminalIds = groups.terminalTabs.map((tab) => tab.terminalId);

  for (const { tabId, agentId } of groups.layoutOnlyAgentTabs) {
    await closeTab(tabId, async () => {
      try {
        await closeLayoutOnlyAgent(agentId);
      } catch (error) {
        warn?.(`[WorkspaceScreen] Failed to close subagent tab ${logLabel}`, { error, agentId });
        return;
      }
      closeWorkspaceTabWithCleanup({
        tabId,
        target: { kind: "agent", agentId },
      });
    });
  }

  async function closePlainTabs(): Promise<void> {
    await Promise.all([
      ...groups.terminalTabs.map(({ tabId, terminalId }) =>
        closeTab(tabId, async () => {
          closeWorkspaceTabWithCleanup({
            tabId,
            target: { kind: "terminal", terminalId },
          });
        }),
      ),
      ...groups.otherTabs.map(({ tabId, target }) =>
        closeTab(tabId, async () => {
          closeWorkspaceTabWithCleanup({ tabId, target });
        }),
      ),
    ]);
  }

  if (archiveAgentIds.length === 0) {
    if (groups.terminalTabs.length > 0) {
      if (connection) {
        void connection.closeItems({ agentIds: [], terminalIds }).catch((error) => {
          warn?.(`[WorkspaceScreen] Failed to bulk close tabs ${logLabel}`, { error });
        });
      } else {
        warn?.(`[WorkspaceScreen] Failed to bulk close tabs ${logLabel}`, {
          error: new Error(i18n.t("common.errors.daemonConnectionUnavailable")),
        });
      }
    }
    await closePlainTabs();
    return { archivedAgents: [], failedArchiveAgentTabs: [], archiveFailure: null };
  }

  if (!connection) {
    warn?.(`[WorkspaceScreen] Failed to bulk close tabs ${logLabel}`, {
      error: new Error(i18n.t("common.errors.daemonConnectionUnavailable")),
    });
    await closePlainTabs();
    return {
      archivedAgents: [],
      failedArchiveAgentTabs: groups.archiveAgentTabs,
      archiveFailure: { kind: "connection" },
    };
  }

  const archiveOutcome = connection.closeItems({ agentIds: archiveAgentIds, terminalIds }).then(
    (response) => {
      const requestedAgentIds = new Set(archiveAgentIds);
      const archivedAgents = response.agents.filter((result) =>
        requestedAgentIds.has(result.agentId),
      );
      const archivedAgentIds = new Set(archivedAgents.map((result) => result.agentId));
      const failedArchiveAgentTabs = groups.archiveAgentTabs.filter(
        (tab) => !archivedAgentIds.has(tab.agentId),
      );
      return { ok: true as const, archivedAgents, archivedAgentIds, failedArchiveAgentTabs };
    },
    (error: unknown) => ({ ok: false as const, error }),
  );
  const plainTabsPromise = closePlainTabs();
  const archiveTabCloses = groups.archiveAgentTabs.map(({ tabId, agentId }) =>
    closeTab(tabId, async () => {
      const outcome = await archiveOutcome;
      if (!outcome.ok || !outcome.archivedAgentIds.has(agentId)) {
        return;
      }
      closeWorkspaceTabWithCleanup({
        tabId,
        target: { kind: "agent", agentId },
      });
    }),
  );
  await plainTabsPromise;
  const outcome = await archiveOutcome;
  await Promise.all(archiveTabCloses);

  if (!outcome.ok) {
    warn?.(`[WorkspaceScreen] Failed to bulk close tabs ${logLabel}`, { error: outcome.error });
    return {
      archivedAgents: [],
      failedArchiveAgentTabs: groups.archiveAgentTabs,
      archiveFailure: { kind: "rejected", error: outcome.error },
    };
  }

  if (outcome.failedArchiveAgentTabs.length > 0) {
    warn?.(`[WorkspaceScreen] Bulk close did not archive all agents ${logLabel}`, {
      agentIds: outcome.failedArchiveAgentTabs.map((tab) => tab.agentId),
    });
  }

  return {
    archivedAgents: outcome.archivedAgents,
    failedArchiveAgentTabs: outcome.failedArchiveAgentTabs,
    archiveFailure: outcome.failedArchiveAgentTabs.length > 0 ? { kind: "omitted" } : null,
  };
}
