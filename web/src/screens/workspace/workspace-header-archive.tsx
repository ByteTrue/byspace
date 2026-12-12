import { useState } from "react";
import { Archive } from "lucide-react";
import { useTranslation } from "react-i18next";
import { useWorkspace } from "@/stores/session-store-hooks";
import type { WorkspaceDescriptor } from "@/stores/session-store";
import { isHomeWorkspace } from "@/chief/home-workspace";
import { useCheckoutStatusQuery } from "@/git/use-status-query";
import { useWorkspaceArchive } from "@/workspace/use-workspace-archive";
import { redirectIfArchivingActiveWorkspace } from "@/sidebar/workspace-archive-redirect";
import { Button } from "@/ui/button";

interface WorkspaceHeaderArchiveProps {
  serverId: string;
  workspaceId: string;
  disabled: boolean;
  onClose: () => void;
}

export function WorkspaceHeaderArchive(props: WorkspaceHeaderArchiveProps) {
  const workspace = useWorkspace(props.serverId, props.workspaceId);
  if (!workspace || isHomeWorkspace(workspace)) return null;
  return <WorkspaceArchiveAction {...props} workspace={workspace} />;
}

function WorkspaceArchiveAction({
  serverId,
  workspaceId,
  disabled,
  onClose,
  workspace,
}: WorkspaceHeaderArchiveProps & { workspace: WorkspaceDescriptor }) {
  const { t } = useTranslation();
  const [pending, setPending] = useState(false);
  const { status } = useCheckoutStatusQuery({ serverId, cwd: workspace.workspaceDirectory });
  const controller = useWorkspaceArchive({
    serverId,
    workspaceId,
    workspaceKind: workspace.workspaceKind,
    path: workspace.workspaceDirectory,
    name: workspace.name,
    isDirty: status?.isDirty,
    aheadOfOrigin: status?.aheadOfOrigin,
    onSetHiding: setPending,
    onArchiveStarted: () => {
      onClose();
      redirectIfArchivingActiveWorkspace({
        serverId,
        workspaceId,
        activeWorkspaceSelection: { serverId, workspaceId },
      });
    },
  });
  const waitingForRisk = workspace.workspaceKind === "worktree" && !status;
  return (
    <Button
      variant="ghost"
      size="lg"
      className="w-full justify-start"
      data-testid="workspace-header-archive-workspace"
      disabled={disabled || pending || waitingForRisk}
      onClick={controller.archive}
    >
      <Archive />
      {t("sidebar.workspace.actions.archive")}
    </Button>
  );
}
