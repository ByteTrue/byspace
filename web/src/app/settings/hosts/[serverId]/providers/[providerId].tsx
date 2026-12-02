import { Redirect, useLocalSearchParams } from "@/platform/navigation";
import { useMemo } from "react";
import { HostRouteBootstrapBoundary } from "@/app/host-route-bootstrap-boundary";
import SettingsScreen from "@/settings/settings-screen";
import { buildSettingsHostSectionRoute, buildSettingsRoute } from "@/utils/host-routes";

export default function SettingsHostProviderDetailRoute() {
  const params = useLocalSearchParams<{ serverId?: string; providerId?: string }>();
  const serverId = typeof params.serverId === "string" ? params.serverId.trim() : "";
  const providerId = typeof params.providerId === "string" ? params.providerId.trim() : "";
  const view = useMemo(
    () => ({ kind: "provider" as const, serverId, providerId }),
    [providerId, serverId],
  );

  if (!serverId) {
    return <Redirect href={buildSettingsRoute()} />;
  }
  if (!providerId) {
    return <Redirect href={buildSettingsHostSectionRoute(serverId, "providers")} />;
  }

  return (
    <HostRouteBootstrapBoundary>
      <SettingsScreen view={view} />
    </HostRouteBootstrapBoundary>
  );
}
