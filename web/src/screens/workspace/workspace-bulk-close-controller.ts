import type { DaemonConnection } from "@/daemon/daemon-connection";
import type { ToastApi } from "@/widgets/toast-host";
import {
  closeBulkWorkspaceTabs,
  planBulkCloseRetry,
  type BulkCloseAgentTab,
  type BulkCloseAgentTabPolicy,
  type BulkCloseArchiveFailure,
  type BulkCloseArchivedAgent,
  type BulkCloseWorkspaceTabsResult,
  type BulkClosableTabGroups,
  type CloseWorkspaceTabWithCleanupInput,
} from "@/screens/workspace/workspace-bulk-close";
import {
  bulkCloseArchiveFailureToastId,
  showBulkCloseFailureToast,
  type BulkCloseFailureTarget,
} from "@/screens/workspace/workspace-bulk-close-failure-toast";
import type { WorkspaceTabDescriptor } from "@/screens/workspace/workspace-tabs-types";

interface WorkspaceBulkCloseFailureRecord {
  failedTabs: BulkCloseAgentTab[];
  failure: BulkCloseArchiveFailure;
  logLabel: string;
}

interface CloseBulkTabsInput {
  groups: BulkClosableTabGroups;
  logLabel: string;
}

interface BulkCloseAttemptOutcome {
  result: BulkCloseWorkspaceTabsResult;
  closedTabIds: ReadonlySet<string>;
}

export interface WorkspaceBulkCloseControllerPort {
  target: BulkCloseFailureTarget;
  getConnection: () => Pick<DaemonConnection, "closeItems"> | null;
  getWorkspaceTabs: () => ReadonlyArray<Pick<WorkspaceTabDescriptor, "tabId" | "target">>;
  resolveRetryPolicy: (agentId: string) => BulkCloseAgentTabPolicy;
  closeTab: (tabId: string, action: () => Promise<void>) => Promise<void>;
  closeWorkspaceTabWithCleanup: (input: CloseWorkspaceTabWithCleanupInput) => void;
  closeLayoutOnlyAgent: (agentId: string) => Promise<void>;
  applyArchivedAgents: (results: BulkCloseArchivedAgent[]) => void;
  onClosedTabIds: (tabIds: ReadonlySet<string>) => void;
  toast: Pick<ToastApi, "show" | "dismiss">;
  warn: (message: string, payload: object) => void;
}

export interface WorkspaceBulkCloseController {
  isPending: () => boolean;
  setActive: (active: boolean) => void;
  dispose: () => void;
  closeTabs: (input: CloseBulkTabsInput) => Promise<boolean>;
  retry: () => Promise<void>;
}

function mergeFailedTabs(
  existing: ReadonlyArray<BulkCloseAgentTab>,
  incoming: ReadonlyArray<BulkCloseAgentTab>,
): BulkCloseAgentTab[] {
  const seen = new Set<string>();
  const merged: BulkCloseAgentTab[] = [];
  for (const tab of [...existing, ...incoming]) {
    const key = `${tab.tabId}\u0000${tab.agentId}`;
    if (seen.has(key)) {
      continue;
    }
    seen.add(key);
    merged.push(tab);
  }
  return merged;
}

function closedTabIdsForAttempt(
  groups: BulkClosableTabGroups,
  result: BulkCloseWorkspaceTabsResult,
): Set<string> {
  const failedTabIds = new Set(result.failedArchiveAgentTabs.map((tab) => tab.tabId));
  return new Set(
    [
      ...groups.layoutOnlyAgentTabs,
      ...groups.terminalTabs,
      ...groups.otherTabs,
      ...groups.archiveAgentTabs.filter((tab) => !failedTabIds.has(tab.tabId)),
    ].map((tab) => tab.tabId),
  );
}

export function createWorkspaceBulkCloseController(
  port: WorkspaceBulkCloseControllerPort,
): WorkspaceBulkCloseController {
  const toastId = bulkCloseArchiveFailureToastId(port.target);
  let pending = false;
  let active = true;
  let disposed = false;
  let failure: WorkspaceBulkCloseFailureRecord | null = null;

  function clearFailure(): void {
    failure = null;
    port.toast.dismiss(toastId);
  }

  function presentFailure(record: WorkspaceBulkCloseFailureRecord, isRetrying: boolean): void {
    if (!active || disposed) {
      return;
    }
    showBulkCloseFailureToast({
      toast: port.toast,
      target: port.target,
      failureCount: record.failedTabs.length,
      failure: record.failure,
      isRetrying,
      onRetry: () => {
        void retry();
      },
    });
  }

  async function executeAttempt(
    groups: BulkClosableTabGroups,
    logLabel: string,
  ): Promise<BulkCloseAttemptOutcome> {
    const result = await closeBulkWorkspaceTabs({
      connection: port.getConnection(),
      groups,
      closeTab: port.closeTab,
      closeLayoutOnlyAgent: port.closeLayoutOnlyAgent,
      closeWorkspaceTabWithCleanup: port.closeWorkspaceTabWithCleanup,
      logLabel,
      warn: port.warn,
    });
    if (result.archivedAgents.length > 0) {
      port.applyArchivedAgents(result.archivedAgents);
    }
    const closedTabIds = closedTabIdsForAttempt(groups, result);
    port.onClosedTabIds(closedTabIds);
    return { result, closedTabIds };
  }

  async function retry(): Promise<void> {
    if (pending || disposed || !active || !failure) {
      return;
    }
    const currentFailure = failure;
    const retryGroups = planBulkCloseRetry({
      failedTabs: currentFailure.failedTabs,
      openTabs: port.getWorkspaceTabs(),
      resolvePolicy: port.resolveRetryPolicy,
    });
    const retryableCount =
      retryGroups.archiveAgentTabs.length + retryGroups.layoutOnlyAgentTabs.length;
    if (retryableCount === 0) {
      clearFailure();
      return;
    }

    pending = true;
    presentFailure(currentFailure, true);
    try {
      const { result } = await executeAttempt(retryGroups, currentFailure.logLabel);
      if (!active || disposed) {
        failure = null;
        return;
      }
      if (result.failedArchiveAgentTabs.length > 0 && result.archiveFailure) {
        failure = {
          failedTabs: result.failedArchiveAgentTabs,
          failure: result.archiveFailure,
          logLabel: currentFailure.logLabel,
        };
        presentFailure(failure, false);
      } else {
        clearFailure();
      }
    } finally {
      pending = false;
    }
  }

  async function closeTabs(input: CloseBulkTabsInput): Promise<boolean> {
    if (pending || disposed) {
      return false;
    }
    pending = true;
    try {
      const { result, closedTabIds } = await executeAttempt(input.groups, input.logLabel);
      if (!active || disposed) {
        failure = null;
        return result.failedArchiveAgentTabs.length === 0;
      }

      const archivedAgentIds = new Set(result.archivedAgents.map((agent) => agent.agentId));
      const existing = failure;
      const survivingExisting = existing
        ? existing.failedTabs.filter(
            (tab) => !closedTabIds.has(tab.tabId) && !archivedAgentIds.has(tab.agentId),
          )
        : [];

      if (result.failedArchiveAgentTabs.length > 0 && result.archiveFailure) {
        failure = {
          failedTabs: mergeFailedTabs(survivingExisting, result.failedArchiveAgentTabs),
          failure: result.archiveFailure,
          logLabel: input.logLabel,
        };
        presentFailure(failure, false);
      } else if (existing && survivingExisting.length === 0) {
        clearFailure();
      } else if (existing && survivingExisting.length < existing.failedTabs.length) {
        failure = { ...existing, failedTabs: survivingExisting };
        presentFailure(failure, false);
      }

      return result.failedArchiveAgentTabs.length === 0;
    } finally {
      pending = false;
    }
  }

  return {
    isPending: () => pending,
    setActive(nextActive) {
      if (disposed || active === nextActive) {
        return;
      }
      active = nextActive;
      if (!active) {
        clearFailure();
      }
    },
    dispose() {
      if (disposed) {
        return;
      }
      disposed = true;
      active = false;
      clearFailure();
    },
    closeTabs,
    retry,
  };
}
