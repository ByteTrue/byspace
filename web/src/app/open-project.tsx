import { HostRouteBootstrapBoundary } from "@/app/host-route-bootstrap-boundary";
import { Redirect, useLocalSearchParams } from "@/platform/navigation";
import { buildNewWorkspaceRoute } from "@/utils/host-routes";

/** Compatibility for persisted project-picker links; the composer is the canonical entry. */
export default function OpenProjectRoute() {
  const { serverId } = useLocalSearchParams<{ serverId?: string }>();
  return (
    <HostRouteBootstrapBoundary>
      <Redirect
        href={buildNewWorkspaceRoute({
          serverId: typeof serverId === "string" ? serverId : undefined,
        })}
      />
    </HostRouteBootstrapBoundary>
  );
}
