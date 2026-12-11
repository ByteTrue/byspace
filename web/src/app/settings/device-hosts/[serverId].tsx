import { Redirect, useLocalSearchParams } from "@/platform/navigation";
import { useMemo } from "react";
import SettingsScreen from "@/settings/settings-screen";
import { buildSettingsSectionRoute } from "@/utils/host-routes";

export default function SettingsDeviceHostRoute() {
  const params = useLocalSearchParams<{ serverId?: string }>();
  const serverId = typeof params.serverId === "string" ? params.serverId.trim() : "";
  const view = useMemo(() => ({ kind: "deviceHost" as const, serverId }), [serverId]);

  if (!serverId) {
    return <Redirect href={buildSettingsSectionRoute("hosts")} />;
  }

  return <SettingsScreen view={view} />;
}
