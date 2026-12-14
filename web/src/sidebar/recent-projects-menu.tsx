import { useCallback, useMemo } from "react";
import { History } from "lucide-react";
import { useTranslation } from "react-i18next";
import { router } from "@/platform/navigation";
import {
  buildProjectWorkspaceRoute,
  recentProjectTargets,
  type RecentProjectTarget,
} from "@/sidebar/project-row-model";
import { useHostRuntimeConnectionStatuses, useHosts } from "@/runtime/host-runtime";
import { SidebarIconButton } from "@/sidebar/sidebar-icon-button";
import { useSidebarModel } from "@/sidebar/sidebar-model";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuTrigger,
} from "@/ui/dropdown-menu";

function RecentProjectItem({
  target,
  onBeforeNavigate,
}: {
  target: RecentProjectTarget;
  onBeforeNavigate: () => void;
}) {
  const select = useCallback(() => {
    onBeforeNavigate();
    router.navigate(buildProjectWorkspaceRoute(target, target.displayName));
  }, [target, onBeforeNavigate]);
  return (
    <DropdownMenuItem onSelect={select}>
      <span className="min-w-0 wrap-anywhere">
        <span className="block">{target.displayName}</span>
        <span className="block text-xs text-muted-foreground">{target.hostLabel}</span>
        {target.pathLabel ? (
          <span className="block text-xs text-muted-foreground">{target.pathLabel}</span>
        ) : null}
      </span>
    </DropdownMenuItem>
  );
}

export function RecentProjectsMenu({ onBeforeNavigate }: { onBeforeNavigate: () => void }) {
  const { t } = useTranslation();
  const { projects, workspaceEntriesByKey } = useSidebarModel();
  const hosts = useHosts();
  const serverIds = useMemo(() => hosts.map((host) => host.serverId), [hosts]);
  const statuses = useHostRuntimeConnectionStatuses(serverIds);
  const targets = useMemo(() => {
    const onlineHosts = new Map<string, string>();
    for (const host of hosts) {
      if (statuses.get(host.serverId) === "online") {
        onlineHosts.set(host.serverId, host.label.trim() || host.serverId);
      }
    }
    return recentProjectTargets({ projects, workspaceEntriesByKey, onlineHosts });
  }, [hosts, projects, statuses, workspaceEntriesByKey]);
  if (!targets.length) return null;
  const label = t("sidebar.actions.recentProjects");
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <SidebarIconButton label={label} tooltipSide="top">
          <History />
        </SidebarIconButton>
      </DropdownMenuTrigger>
      <DropdownMenuContent side="top" align="end" className="w-56">
        <DropdownMenuLabel>{label}</DropdownMenuLabel>
        {targets.map((target) => (
          <RecentProjectItem
            key={target.serverId + ":" + target.projectId}
            target={target}
            onBeforeNavigate={onBeforeNavigate}
          />
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
