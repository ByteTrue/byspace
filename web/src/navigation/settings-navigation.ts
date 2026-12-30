import { router, type Href } from "@/platform/navigation";
import { navigateToLastWorkspace } from "@/stores/navigation-active-workspace-store";
import {
  buildDeviceHostSettingsRoute,
  buildNewWorkspaceRoute,
  buildProjectSettingsRoute,
  buildProjectsSettingsRoute,
  buildProviderSettingsRoute,
  buildSettingsHostSectionRoute,
  buildSettingsRoute,
  buildSettingsSectionRoute,
  type HostSectionSlug,
  type SettingsSectionSlug,
} from "@/utils/host-routes";

export type SettingsView =
  | { kind: "root" }
  | { kind: "section"; section: SettingsSectionSlug }
  | { kind: "deviceHost"; serverId: string }
  | { kind: "host"; serverId: string; section: HostSectionSlug }
  | { kind: "project"; serverId: string; projectId: string }
  | { kind: "provider"; serverId: string; providerId: string };

export function openHostOverview(serverId: string): void {
  router.push(buildSettingsHostSectionRoute(serverId, "daemon"));
}

export function openDeviceHostSettings(serverId: string): void {
  router.push(buildDeviceHostSettingsRoute(serverId));
}

export function openProjectSettings(serverId: string, projectId: string): void {
  router.push(buildProjectSettingsRoute(serverId, projectId));
}

export function openProviderSettings(serverId: string, providerId: string): void {
  router.push(buildProviderSettingsRoute(serverId, providerId));
}

export function returnFromSettings(view: SettingsView): void {
  if (view.kind === "root") {
    if (!navigateToLastWorkspace()) {
      router.replace(buildNewWorkspaceRoute());
    }
    return;
  }

  let parent: Href = buildSettingsRoute();
  if (view.kind === "deviceHost") parent = buildSettingsSectionRoute("hosts");
  if (view.kind === "project") parent = buildProjectsSettingsRoute(view.serverId);
  if (view.kind === "provider") parent = buildSettingsHostSectionRoute(view.serverId, "providers");
  router.dismissTo(parent as Href);
}
