import { i18n } from "@/i18n/i18next";
import { confirmDialog } from "@/utils/confirm-dialog";
import { archiveImpactWarnings } from "@/git/worktree-archive-warning";
import type { ProjectReview, ProjectRemoveOutcome } from "./project-remove";

export function confirmProjectRemoval(projectName: string, hostName?: (id: string) => string) {
  return async (reviews: ProjectReview[]) => {
    const sections = [i18n.t("sidebar.project.confirmations.removeMessage", { projectName })];
    for (const { serverId, impact } of reviews) {
      const counts = i18n.t("workspace.git.actions.archiveWarning.projectCounts", {
        workspaces: i18n.t("workspace.git.actions.archiveWarning.workspaceCount", {
          count: impact.workspaces.length,
        }),
        agents: i18n.t("workspace.git.actions.archiveWarning.agentCount", {
          count: impact.workspaces.reduce((n, w) => n + w.agents, 0),
        }),
      });
      const lines = [hostName ? [hostName(serverId), counts].join(" — ") : counts];
      for (const w of impact.workspaces) {
        const reasons = archiveImpactWarnings(w);
        if (reasons.length)
          lines.push(
            i18n.t("workspace.git.actions.archiveWarning.bulkWorkspaceReason", {
              workspaceName: w.name || w.workspaceId,
              reason: reasons.join(" "),
            }),
          );
      }
      sections.push(lines.join("\n"));
    }
    return confirmDialog({
      title: i18n.t("sidebar.project.confirmations.removeTitle"),
      message: sections.join("\n\n"),
      confirmLabel: i18n.t("sidebar.project.confirmations.removeConfirm"),
      cancelLabel: i18n.t("sidebar.project.confirmations.cancel"),
      destructive: true,
    });
  };
}

export function removalProblem(
  outcome: ProjectRemoveOutcome,
  hostName: (id: string) => string = (id) => id,
): string | null {
  const names = (ids: string[]) => ids.map(hostName).join(", ");
  const cleanup = (ids: string[]) =>
    i18n.t("workspace.git.actions.archiveWarning.cleanup", { hosts: names(ids) });
  switch (outcome.kind) {
    case "host_disconnected":
      return i18n.t("sidebar.project.toasts.hostDisconnected");
    case "inspection_failed":
      return i18n.t("workspace.git.actions.archiveWarning.inspectFailed");
    case "changed":
      return i18n.t("workspace.git.actions.archiveWarning.changed");
    case "failed":
      return [
        outcome.removed.length
          ? i18n.t("workspace.git.actions.archiveWarning.partial", {
              removed: names(outcome.removed),
              failed: names(outcome.serverIds),
            })
          : i18n.t("sidebar.project.toasts.removeFailed"),
        outcome.incomplete.length ? cleanup(outcome.incomplete) : "",
      ]
        .filter(Boolean)
        .join("\n");
    case "incomplete":
      return cleanup(outcome.serverIds);
    default:
      return null;
  }
}
