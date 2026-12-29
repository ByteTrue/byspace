import type { ArchiveImpact } from "@/daemon/daemon-connection";
import type { CheckoutStatusConnection } from "@/git/checkout-status-cache";
import { confirmDialog } from "@/utils/confirm-dialog";
import { i18n } from "@/i18n/i18next";

export interface WorktreeArchiveRisk {
  impact?: ArchiveImpact["workspaces"][number];
  isDirty?: boolean | null;
  aheadOfOrigin?: number | null;
  diffStat?: { additions: number; deletions: number } | null;
}

export interface WorktreeArchiveRiskInput {
  archiveHasUncommittedChanges?: boolean | null;
  archiveUnpushedCommitCount?: number | null;
  diffStat?: WorktreeArchiveRisk["diffStat"];
}

export interface WorktreeArchiveConfirmationInput extends WorktreeArchiveRisk {
  workspaceName: string;
}

export interface WorktreeArchiveWarningLabels {
  title: (workspaceName: string) => string;
  confirm: string;
  cancel: string;
  uncommittedChanges: string;
  uncommittedChangesWithDiff: (diffStat: string) => string;
  addedLine: (count: number) => string;
  deletedLine: (count: number) => string;
  unpushedCommit: (count: number) => string;
  unpushedUnknown: string;
}

export const DEFAULT_WORKTREE_ARCHIVE_WARNING_LABELS: WorktreeArchiveWarningLabels = {
  title: (workspaceName) => i18n.t("workspace.git.actions.archiveWarning.title", { workspaceName }),
  confirm: i18n.t("workspace.git.actions.archiveWarning.confirm"),
  cancel: i18n.t("workspace.git.actions.archiveWarning.cancel"),
  uncommittedChanges: i18n.t("workspace.git.actions.archiveWarning.uncommittedChanges"),
  uncommittedChangesWithDiff: (diffStat) =>
    i18n.t("workspace.git.actions.archiveWarning.uncommittedChangesWithDiff", { diffStat }),
  addedLine: (count) =>
    count === 1
      ? i18n.t("workspace.git.actions.archiveWarning.addedLine", { count })
      : i18n.t("workspace.git.actions.archiveWarning.addedLines", { count }),
  deletedLine: (count) =>
    count === 1
      ? i18n.t("workspace.git.actions.archiveWarning.deletedLine", { count })
      : i18n.t("workspace.git.actions.archiveWarning.deletedLines", { count }),
  unpushedCommit: (count) =>
    count === 1
      ? i18n.t("workspace.git.actions.archiveWarning.unpushedCommit", { count })
      : i18n.t("workspace.git.actions.archiveWarning.unpushedCommits", { count }),
  unpushedUnknown: i18n.t("workspace.git.actions.archiveWarning.unpushedUnknown"),
};

export async function readWorktreeArchiveRisk(
  connection: CheckoutStatusConnection,
  workspaceDirectory: string,
): Promise<Pick<WorktreeArchiveRisk, "isDirty" | "aheadOfOrigin">> {
  const status = await connection.getCheckoutStatus(workspaceDirectory);
  if (status.error) {
    throw new Error(status.error.message);
  }
  return { isDirty: status.isDirty ?? false, aheadOfOrigin: status.aheadOfOrigin };
}

export function resolveWorktreeArchiveRisk(input: {
  latest: WorktreeArchiveRisk | null;
  previous?: WorktreeArchiveRisk;
  latestFailed?: boolean;
}): WorktreeArchiveRisk {
  if (input.latestFailed) {
    return {
      isDirty: input.latest?.isDirty ?? input.previous?.isDirty,
      aheadOfOrigin: null,
    };
  }
  return input.latest ?? input.previous ?? {};
}

export function shouldWaitForWorktreeArchiveRisk(isLoading: boolean): boolean {
  return isLoading;
}

export function toWorktreeArchiveRisk(input: WorktreeArchiveRiskInput): WorktreeArchiveRisk {
  return {
    isDirty: input.archiveHasUncommittedChanges,
    aheadOfOrigin: input.archiveUnpushedCommitCount,
    diffStat: input.diffStat,
  };
}

function formatDiffStat(
  diffStat: WorktreeArchiveRisk["diffStat"],
  labels: WorktreeArchiveWarningLabels,
): string | null {
  if (!diffStat) {
    return null;
  }

  const parts: string[] = [];
  if (diffStat.additions > 0) {
    parts.push(labels.addedLine(diffStat.additions));
  }
  if (diffStat.deletions > 0) {
    parts.push(labels.deletedLine(diffStat.deletions));
  }

  return parts.length > 0 ? parts.join(", ") : null;
}

export function archiveImpactWarnings(item: ArchiveImpact["workspaces"][number]): string[] {
  const warnings: string[] = [];
  if (item.running)
    warnings.push(i18n.t("workspace.git.actions.archiveWarning.running", { count: item.running }));
  if (item.terminals)
    warnings.push(
      i18n.t("workspace.git.actions.archiveWarning.terminals", { count: item.terminals }),
    );
  if (item.shared) warnings.push(i18n.t("workspace.git.actions.archiveWarning.shared"));
  if (item.dirty && !item.dispose)
    warnings.push(i18n.t("workspace.git.actions.archiveWarning.retained"));
  return warnings;
}

function hasUncommittedChanges({ isDirty, diffStat }: WorktreeArchiveRisk): boolean {
  return isDirty ?? (!!diffStat && (diffStat.additions > 0 || diffStat.deletions > 0));
}

export function buildWorktreeArchiveRiskReasons(
  input: WorktreeArchiveRisk,
  labels: WorktreeArchiveWarningLabels = DEFAULT_WORKTREE_ARCHIVE_WARNING_LABELS,
): string[] {
  const reasons = input.impact ? archiveImpactWarnings(input.impact) : [];
  if (input.impact && !input.impact.dispose) {
    if (reasons.length && !input.impact.shared && !input.impact.dirty)
      reasons.push(i18n.t("workspace.git.actions.archiveWarning.keepCheckout"));
    return reasons;
  }
  if (hasUncommittedChanges(input)) {
    const diffStatLabel = formatDiffStat(input.diffStat, labels);
    reasons.push(
      diffStatLabel ? labels.uncommittedChangesWithDiff(diffStatLabel) : labels.uncommittedChanges,
    );
  }

  if (input.impact?.dirty) reasons.push(i18n.t("workspace.git.actions.archiveWarning.loss"));
  if (input.aheadOfOrigin == null) {
    reasons.push(labels.unpushedUnknown);
  } else if (input.aheadOfOrigin > 0) {
    reasons.push(labels.unpushedCommit(input.aheadOfOrigin));
  }

  if (input.impact?.dispose && !input.impact.dirty && reasons.length)
    reasons.push(i18n.t("workspace.git.actions.archiveWarning.removeCheckout"));
  return reasons;
}

export function buildWorktreeArchiveConfirmationMessage(
  input: WorktreeArchiveConfirmationInput,
  labels: WorktreeArchiveWarningLabels = DEFAULT_WORKTREE_ARCHIVE_WARNING_LABELS,
): string | null {
  const reasons = buildWorktreeArchiveRiskReasons(input, labels);
  if (reasons.length === 0) {
    return null;
  }

  return reasons.join("\n");
}

export async function confirmRiskyWorktreeArchive(
  input: WorktreeArchiveConfirmationInput,
  labels: WorktreeArchiveWarningLabels = DEFAULT_WORKTREE_ARCHIVE_WARNING_LABELS,
): Promise<boolean> {
  const message = buildWorktreeArchiveConfirmationMessage(input, labels);
  if (!message) {
    return true;
  }

  return await confirmDialog({
    title: labels.title(input.workspaceName),
    message,
    confirmLabel:
      input.impact?.dirty && input.impact.dispose
        ? i18n.t("workspace.git.actions.archiveWarning.discard")
        : labels.confirm,
    cancelLabel: labels.cancel,
    destructive: true,
  });
}

export async function confirmRiskyBulkWorktreeArchive(
  input: {
    totalCount: number;
    riskyWorkspaces: readonly WorktreeArchiveConfirmationInput[];
  },
  labels: WorktreeArchiveWarningLabels = DEFAULT_WORKTREE_ARCHIVE_WARNING_LABELS,
): Promise<boolean> {
  const lines: string[] = [];
  let singleRisky: WorktreeArchiveConfirmationInput | null = null;
  for (const workspace of input.riskyWorkspaces) {
    const reasons = buildWorktreeArchiveRiskReasons(workspace, labels);
    if (reasons.length === 0) continue;
    singleRisky = workspace;
    lines.push(
      i18n.t("workspace.git.actions.archiveWarning.bulkWorkspaceReason", {
        workspaceName: workspace.workspaceName,
        reason: reasons.join(", "),
      }),
    );
  }
  if (lines.length === 0) {
    return true;
  }
  if (input.totalCount === 1 && singleRisky) {
    return await confirmRiskyWorktreeArchive(singleRisky, labels);
  }

  return await confirmDialog({
    title: i18n.t("workspace.git.actions.archiveWarning.bulkTitle", {
      count: input.totalCount,
    }),
    message: lines.join("\n"),
    confirmLabel: input.riskyWorkspaces.some((w) => w.impact?.dirty && w.impact.dispose)
      ? i18n.t("workspace.git.actions.archiveWarning.discard")
      : labels.confirm,
    cancelLabel: labels.cancel,
    destructive: true,
  });
}
