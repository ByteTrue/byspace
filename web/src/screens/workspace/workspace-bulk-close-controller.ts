import type {
  BulkCloseAgentTab,
  BulkCloseAgentTabPolicy,
  BulkCloseArchiveFailure,
  BulkCloseArchivedAgent,
  BulkCloseWorkspaceTabsResult,
  BulkClosableTabGroups,
  CloseBulkWorkspaceTabsInput,
} from "@/screens/workspace/workspace-bulk-close";
import {
  closeBulkWorkspaceTabs,
  planBulkCloseRetry,
} from "@/screens/workspace/workspace-bulk-close";
import type { WorkspaceTabDescriptor } from "@/screens/workspace/workspace-tabs-types";

interface CloseBulkTabsInput {
  groups: BulkClosableTabGroups;
  logLabel: string;
  confirm?: () => Promise<boolean>;
}

interface FailedBatch {
  tabs: BulkCloseAgentTab[];
  failure: BulkCloseArchiveFailure;
  logLabel: string;
}

export interface BulkCloseFailureNotice {
  failureCount: number;
  failure: BulkCloseArchiveFailure;
  isRetrying: boolean;
  onRetry: () => void;
  onDismiss: () => void;
}

export interface WorkspaceBulkCloseControllerPort extends Pick<
  CloseBulkWorkspaceTabsInput,
  "closeTab" | "closeWorkspaceTabWithCleanup" | "closeLayoutOnlyAgent" | "warn"
> {
  getConnection: () => CloseBulkWorkspaceTabsInput["connection"];
  getConnectionEpoch: () => number;
  isTabClosing: (tabId: string) => boolean;
  getWorkspaceTabs: () => ReadonlyArray<Pick<WorkspaceTabDescriptor, "tabId" | "target">>;
  resolveRetryPolicy: (agentId: string) => BulkCloseAgentTabPolicy;
  applyArchivedAgents: (results: BulkCloseArchivedAgent[]) => void;
  onClosedTabIds: (tabIds: ReadonlySet<string>) => void;
  showFailure: (notice: BulkCloseFailureNotice) => void;
  dismissFailure: () => void;
}

export interface WorkspaceBulkCloseController {
  isPending: (tabId?: string) => boolean;
  setActive: (active: boolean) => void;
  dispose: () => void;
  closeTabs: (input: CloseBulkTabsInput) => Promise<boolean>;
  retry: () => Promise<void>;
}

export function createWorkspaceBulkCloseController(
  port: WorkspaceBulkCloseControllerPort,
): WorkspaceBulkCloseController {
  let pending: Set<string> | null = null;
  let active = true;
  let disposed = false;
  let failure: FailedBatch | null = null;

  function clearFailure() {
    if (!failure) return;
    failure = null;
    port.dismissFailure();
  }

  function present(batch: FailedBatch, isRetrying: boolean) {
    failure = batch;
    port.showFailure({
      failureCount: batch.tabs.length,
      failure: batch.failure,
      isRetrying,
      onRetry: () => {
        if (failure === batch) void retry();
      },
      onDismiss: () => {
        if (failure === batch) failure = null;
      },
    });
  }

  function settle(
    result: BulkCloseWorkspaceTabsResult,
    closed: ReadonlySet<string>,
    input: CloseBulkTabsInput,
    retrying: boolean,
  ) {
    const previous = retrying ? null : failure;
    const archived = new Set(result.archivedAgents.map((agent) => agent.agentId));
    const remaining = new Map<string, BulkCloseAgentTab>();
    for (const tab of previous?.tabs ?? []) {
      if (!closed.has(tab.tabId) && !archived.has(tab.agentId)) remaining.set(tab.tabId, tab);
    }
    if (result.failure) {
      for (const tab of result.failedAgentTabs) remaining.set(tab.tabId, tab);
      present(
        { tabs: [...remaining.values()], failure: result.failure, logLabel: input.logLabel },
        false,
      );
    } else if (remaining.size === 0) {
      clearFailure();
    } else if (previous && remaining.size !== previous.tabs.length) {
      present({ ...previous, tabs: [...remaining.values()] }, false);
    }
  }

  function confirmationStillApplies(groups: BulkClosableTabGroups) {
    const open = new Map(port.getWorkspaceTabs().map((tab) => [tab.tabId, tab.target]));
    function matches(tab: BulkCloseAgentTab, policy: BulkCloseAgentTabPolicy) {
      const target = open.get(tab.tabId);
      return (
        target?.kind === "agent" &&
        target.agentId === tab.agentId &&
        port.resolveRetryPolicy(tab.agentId) === policy
      );
    }
    return (
      groups.archiveAgentTabs.every((tab) => matches(tab, "archive")) &&
      groups.layoutOnlyAgentTabs.every((tab) => matches(tab, "layout-only"))
    );
  }

  function handleLostConnection(
    input: CloseBulkTabsInput,
    closed: ReadonlySet<string>,
    retrying: FailedBatch | null,
  ) {
    if (port.getConnection()) {
      // A replacement connection owns its own snapshot, not this RPC's reply.
      if (retrying && failure === retrying) clearFailure();
      return;
    }
    const { archiveAgentTabs, layoutOnlyAgentTabs } = input.groups;
    const failedAgentTabs = [...archiveAgentTabs, ...layoutOnlyAgentTabs].filter(
      (tab) => !closed.has(tab.tabId),
    );
    if (failedAgentTabs.length) {
      settle(
        { archivedAgents: [], failedAgentTabs, failure: { kind: "connection" } },
        closed,
        input,
        retrying !== null,
      );
    }
  }

  async function attempt(
    input: CloseBulkTabsInput,
    retrying: FailedBatch | null,
  ): Promise<boolean> {
    if (!active || pending) return false;
    const { groups } = input;
    const request = new Set(
      [
        ...groups.archiveAgentTabs,
        ...groups.layoutOnlyAgentTabs,
        ...groups.terminalTabs,
        ...groups.otherTabs,
      ].map((tab) => tab.tabId),
    );
    if ([...request].some(port.isTabClosing)) return false;
    pending = request;
    const connection = port.getConnection();
    const epoch = port.getConnectionEpoch();
    const isCurrent = () =>
      pending === request &&
      port.getConnection() === connection &&
      port.getConnectionEpoch() === epoch;
    const closed = new Set<string>();
    function stillOwned() {
      if (isCurrent()) return true;
      if (pending === request) handleLostConnection(input, closed, retrying);
      return false;
    }
    try {
      if (input.confirm && !(await input.confirm())) return false;
      if (!stillOwned() || !confirmationStillApplies(groups)) return false;
      if (retrying) present(retrying, true);
      const result = await closeBulkWorkspaceTabs({
        ...input,
        isCurrent,
        connection,
        closeTab: port.closeTab,
        closeLayoutOnlyAgent: port.closeLayoutOnlyAgent,
        closeWorkspaceTabWithCleanup: (tab) => {
          if (!isCurrent()) return;
          port.closeWorkspaceTabWithCleanup(tab);
          closed.add(tab.tabId);
        },
        warn: port.warn,
      });
      // A covered workspace can regain focus before the daemon answers. Only
      // this attempt's lifetime, not the current focus bit, identifies its owner.
      if (!stillOwned()) return false;
      if (result.archivedAgents.length) port.applyArchivedAgents(result.archivedAgents);
      port.onClosedTabIds(closed);
      settle(result, closed, input, retrying !== null);
      return !result.failure;
    } finally {
      if (pending === request) pending = null;
    }
  }

  async function retry() {
    if (!active || pending || !failure) return;
    const groups = planBulkCloseRetry({
      failedTabs: failure.tabs,
      openTabs: port.getWorkspaceTabs(),
      resolvePolicy: port.resolveRetryPolicy,
    });
    if (!groups.archiveAgentTabs.length && !groups.layoutOnlyAgentTabs.length) {
      clearFailure();
      return;
    }
    await attempt({ groups, logLabel: failure.logLabel }, failure);
  }

  function setActive(next: boolean) {
    if (disposed || active === next) return;
    active = next;
    if (!active) {
      pending = null;
      clearFailure();
    }
  }

  return {
    isPending: (tabId) => pending !== null && (tabId === undefined || pending.has(tabId)),
    setActive,
    dispose() {
      setActive(false);
      disposed = true;
    },
    closeTabs: (input) => attempt(input, null),
    retry,
  };
}
