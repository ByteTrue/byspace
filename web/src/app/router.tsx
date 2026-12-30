import { createBrowserRouter, Navigate } from "react-router";
import HostAgentRoute from "@/app/h/[serverId]/agent/[agentId]";
import HostTerminalRoute from "@/app/h/[serverId]/terminal/[terminalId]";
import HostIndexRoute from "@/app/h/[serverId]/index";
import NewWorkspaceRoute from "@/app/new";
import OpenProjectRoute from "@/app/open-project";
import SchedulesRoute from "@/app/schedules";
import PairScanRoute from "@/app/pair-scan";
import SessionsRoute from "@/app/sessions";
import WelcomeRoute from "@/app/welcome";
import StartupIndexRoute from "@/app/index";
import { SettingsVisit } from "@/app/settings/visit";
import SettingsHostIndexRoute from "@/app/settings/hosts/[serverId]/index";
import SettingsSectionRoute from "@/app/settings/[section]";
import SettingsHostSectionRoute from "@/app/settings/hosts/[serverId]/[hostSection]";
import SettingsDeviceHostRoute from "@/app/settings/device-hosts/[serverId]";
import SettingsHostProjectsRoute from "@/app/settings/hosts/[serverId]/projects/index";
import SettingsHostProjectDetailRoute from "@/app/settings/hosts/[serverId]/projects/[projectId]";
import SettingsHostProviderDetailRoute from "@/app/settings/hosts/[serverId]/providers/[providerId]";
import { Root } from "@/app/root";
import { HostLayout, SettingsIndexRoute } from "@/app/routes";
import { WORKSPACE_ROUTE } from "@/app/workspace-layer";
import { notificationLaunchRoute } from "./notification-routing";

// Consume a cold push click before the index route can restore a different workspace.
const launchRoute = notificationLaunchRoute(window.location.hash);
if (launchRoute) window.history.replaceState(window.history.state, "", launchRoute);

export const router = createBrowserRouter([
  {
    path: "/",
    element: <Root />,
    children: [
      { index: true, element: <StartupIndexRoute /> },
      { path: "welcome", element: <WelcomeRoute /> },
      { path: "pair-scan", element: <PairScanRoute /> },
      { path: "new", element: <NewWorkspaceRoute /> },
      { path: "open-project", element: <OpenProjectRoute /> },
      { path: "sessions", element: <SessionsRoute /> },
      { path: "schedules", element: <SchedulesRoute /> },
      {
        path: "settings",
        element: <SettingsVisit />,
        children: [
          { index: true, element: <SettingsIndexRoute /> },
          { path: ":section", element: <SettingsSectionRoute /> },
          { path: "device-hosts/:serverId", element: <SettingsDeviceHostRoute /> },
          { path: "hosts/:serverId", element: <SettingsHostIndexRoute /> },
          {
            path: "hosts/:serverId/:hostSection",
            element: <SettingsHostSectionRoute />,
          },
          {
            path: "hosts/:serverId/projects",
            element: <SettingsHostProjectsRoute />,
          },
          {
            path: "hosts/:serverId/projects/:projectId",
            element: <SettingsHostProjectDetailRoute />,
          },
          {
            path: "hosts/:serverId/providers/:providerId",
            element: <SettingsHostProviderDetailRoute />,
          },
        ],
      },
      {
        path: "h/:serverId",
        element: <HostLayout />,
        children: [
          { index: true, element: <HostIndexRoute /> },
          { path: "open-project", element: <OpenProjectRoute /> },
          // Rendered by the shell's WorkspaceLayer, which keeps it mounted under pushed screens.
          WORKSPACE_ROUTE,
          { path: "agent/:agentId", element: <HostAgentRoute /> },
          { path: "terminal/:terminalId", element: <HostTerminalRoute /> },
        ],
      },
      { path: "*", element: <Navigate to="/" replace /> },
    ],
  },
]);
