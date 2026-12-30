import { isHomeProjectViewKey } from "@/chief/home-workspace";
import { useEffect, useMemo, useState } from "react";
import { useHostProjects } from "@/projects/host-projects";
import { HostRouteBootstrapBoundary } from "@/app/host-route-bootstrap-boundary";
import { Redirect } from "@/platform/navigation";
import { useHostRouteServerId } from "@/navigation/host-route-context";
import {
  resolveHostIndexRoute,
  resolveWorkspaceSelectionStatus,
} from "@/navigation/host-runtime-bootstrap";
import { StartupSplashScreen } from "@/screens/startup-splash-screen";
import { useHasHydratedWorkspaces, useWorkspaceExists } from "@/stores/session-store-hooks";
import {
  useIsLastWorkspaceSelectionHydrated,
  useLastWorkspaceSelection,
} from "@/stores/navigation-active-workspace-store";

export default function HostIndexRoute() {
  return (
    <HostRouteBootstrapBoundary>
      <HostIndex />
    </HostRouteBootstrapBoundary>
  );
}

function HostIndex() {
  const serverId = useHostRouteServerId();
  const workspaceSelection = useLastWorkspaceSelection();
  const isWorkspaceSelectionLoaded = useIsLastWorkspaceSelectionHydrated();
  const workspaceSelectionWorkspaceId =
    workspaceSelection?.serverId === serverId ? workspaceSelection.workspaceId : null;
  const hasHydratedWorkspaces = useHasHydratedWorkspaces(serverId);
  const workspaceSelectionExists = useWorkspaceExists(serverId, workspaceSelectionWorkspaceId);

  const serverIds = useMemo(() => (serverId ? [serverId] : []), [serverId]);
  const projects = useHostProjects(serverIds);
  // A different Host can already be online. Bound the wait for this Host's own directory.
  const [timedOutHost, setTimedOutHost] = useState<string | null>(null);
  useEffect(() => {
    if (!serverId || hasHydratedWorkspaces) return;
    const timeout = setTimeout(() => setTimedOutHost(serverId), 5000);
    return () => clearTimeout(timeout);
  }, [serverId, hasHydratedWorkspaces]);

  if (!serverId || !isWorkspaceSelectionLoaded) {
    return <StartupSplashScreen />;
  }

  const href = resolveHostIndexRoute({
    serverId,
    workspaceSelection,
    workspaceSelectionStatus: resolveWorkspaceSelectionStatus({
      hasHydratedWorkspaces,
      workspaceExists: workspaceSelectionExists,
    }),
    projectStatus: resolveStartupProjects(
      projects.some((project) => !isHomeProjectViewKey(project.viewKey)),
      hasHydratedWorkspaces,
      timedOutHost === serverId,
    ),
  });
  return href ? <Redirect href={href} /> : <StartupSplashScreen />;
}

function resolveStartupProjects(hasProjects: boolean, hydrated: boolean, timedOut: boolean) {
  if (hasProjects) return "available";
  if (hydrated) return "empty";
  return timedOut ? "unavailable" : "loading";
}
