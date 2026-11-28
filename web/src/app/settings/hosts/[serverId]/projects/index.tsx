import { useLocalSearchParams } from "@/platform/navigation";
import { useMemo } from "react";
import { HostRouteBootstrapBoundary } from "@/app/host-route-bootstrap-boundary";
import SettingsScreen from "@/settings/settings-screen";
import { normalizeProjectSettingsRouteId } from "@/utils/host-routes";

export default function SettingsHostProjectsRoute() {
  const params = useLocalSearchParams<{ serverId?: string | string[] }>();
  const serverId = normalizeProjectSettingsRouteId(params.serverId);
  const view = useMemo(
    () => ({ kind: "host" as const, serverId, section: "projects" as const }),
    [serverId],
  );

  return (
    <HostRouteBootstrapBoundary>
      <SettingsScreen view={view} />
    </HostRouteBootstrapBoundary>
  );
}
