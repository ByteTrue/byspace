import { useMemo } from "react";
import { NO_PROJECT_VIEW_KEY } from "./workspace-structure";
import { useWorkspaceStructure } from "@/stores/session-store-hooks";
import { type HostProjectListItem } from "@/projects/host-project-model";

export {
  canCreateWorkspaceForHostProject,
  canCreateWorktreeForProjectKind,
  canHostPlacementAcceptNewWorkspace,
  filterWorkspaceProjectsForHost,
  getHostProjectPlacement,
  getHostProjectSourceDirectory,
  getHostProjectId,
  getWorktreeSupportForHostProject,
  hostProjectFromRoute,
  hostProjectFromWorkspace,
  resolveHostProjectCandidate,
  resolveExactHostProjectCandidate,
  resolveEquivalentHostProjectCandidate,
  resolveInitialProject,
  resolveInitialWorkspaceProject,
  resolveInitialWorktreeProject,
  resolveSelectedHostProject,
  type HostProjectListItem,
  type HostProjectRouteContext,
} from "@/projects/host-project-model";

export function useHostProjects(serverIds: string[]): HostProjectListItem[] {
  const workspaceStructure = useWorkspaceStructure(serverIds);
  return useMemo(
    () => workspaceStructure.projects.filter((project) => project.viewKey !== NO_PROJECT_VIEW_KEY),
    [workspaceStructure.projects],
  );
}
