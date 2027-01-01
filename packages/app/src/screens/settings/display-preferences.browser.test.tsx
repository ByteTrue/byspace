import { useHosts, useHostRegistryLoaded } from "@/runtime/host-runtime";
import { useRouteHostId } from "@/navigation/route-location";
import AsyncStorage from "@react-native-async-storage/async-storage";
import { AppearanceProvider } from "@/appearance/provider";
import { ThemePicker } from "@/appearance/theme-picker";
import React, { useState, type ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import { I18nextProvider } from "react-i18next";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";
import { CoreRegistriesProvider } from "@/core-actions/testing";
import { i18n } from "@/i18n/i18next";
import { SidebarDisplayPreferencesMenu } from "@/components/sidebar/display-preferences/menu";
import { SendingSection } from "./general/sending-section";
import { OpenLocationSection } from "./open-location/open-location-section";
import { MuteAudioWhileDictatingRow } from "./voice/mute-audio-row";
import { SidebarNavSection } from "./sidebar/sidebar-nav-section";
import { FilesSection } from "./files-section";
import type { SidebarWorkspaceEntry } from "@/hooks/use-sidebar-workspaces-list";
import { SidebarWorkspaceRowContent } from "@/components/sidebar/sidebar-workspace-row-content";
import {
  SidebarWorkspaceTrailingContent,
  useSidebarWorkspaceTrailing,
} from "@/components/sidebar/workspace-trailing";
import { APP_SETTINGS_KEY, loadAppSettingsFromStorage } from "@/hooks/use-settings";

// Keep the host list empty. Neither the app shell nor a connection is mounted.
vi.mock("@/runtime/host-runtime");
vi.mock("@/navigation/route-location");
vi.mock("@/components/sidebar/workspaces/model", () => ({
  useSidebarDisplayModel: () => ({
    allProjects: [],
    resolvedProjectFilters: [],
    resolvedLabelFilter: { labels: [] },
  }),
}));

vi.mock("@/workspace-labels/manager-modal");
vi.mock("@/plugins/sidebar-view");

beforeEach(() => {
  vi.mocked(useHosts).mockReturnValue([]);
  vi.mocked(useHostRegistryLoaded).mockReturnValue(false);
  vi.mocked(useRouteHostId).mockReturnValue(null);
});
beforeEach(async () => {
  await i18n.changeLanguage("en");
});
afterEach(async () => {
  cleanup();
  await AsyncStorage.removeItem(APP_SETTINGS_KEY);
});
function show(children: ReactNode) {
  return render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nextProvider i18n={i18n}>
        <CoreRegistriesProvider>{children}</CoreRegistriesProvider>
      </I18nextProvider>
    </QueryClientProvider>,
  );
}
const workspace: SidebarWorkspaceEntry = {
  workspaceKey: "sample:one",
  workspaceId: "one",
  serverId: "sample",
  projectViewKey: "demo",
  projectName: "Example",
  projectRootPath: "/example",
  workspaceDirectory: "/example",
  workspaceDirectoryLabel: "Example",
  projectKind: "git",
  workspaceKind: "local_checkout",
  name: "Design notes",
  title: "Design notes",
  currentBranch: "blue",
  statusBucket: "done",
  statusEnteredAt: new Date("2026-01-06T12:00Z"),
  waitingOn: 0,
  heartbeatCount: 0,
  createdAt: null,
  lastUserMessageAt: null,
  archivingAt: null,
  diffStat: { additions: 4, deletions: 2 },
  prHint: { url: "#sample", number: 7, state: "open", forge: "github", checksStatus: "success" },
  archiveHasUncommittedChanges: null,
  archiveUnpushedCommitCount: null,
  scripts: [],
  hasRunningScripts: false,
};
function Display() {
  const trailing = useSidebarWorkspaceTrailing();
  return (
    <>
      <SidebarDisplayPreferencesMenu />
      <SidebarWorkspaceRowContent
        workspace={workspace}
        backdrop="surfaceSidebar"
        isHovered={false}
        isLoading={false}
      >
        <SidebarWorkspaceTrailingContent
          workspace={workspace}
          trailing={trailing}
          backdrop="surfaceSidebar"
        />
      </SidebarWorkspaceRowContent>
    </>
  );
}
async function click(id: string) {
  await userEvent.click(await screen.findByTestId(id));
}
async function checked(id: string, value: boolean) {
  await waitFor(() =>
    expect(screen.getByTestId(id).getAttribute("aria-checked")).toBe(String(value)),
  );
}

it("changes the visible shortcut hint without submitting anything", async () => {
  show(<SendingSection />);
  await userEvent.click(await screen.findByRole("button", { name: "Send shortcut: Enter" }));
  await userEvent.click(await screen.findByText("Ctrl+Enter"));
  await screen.findByRole("button", { name: "Send shortcut: Ctrl+Enter" });
  await screen.findByText(/Enter inserts a new line/);
});
it("changes only the displayed link destination preference", async () => {
  show(<OpenLocationSection />);
  await userEvent.click(await screen.findByRole("button", { name: /service URL: Ask/ }));
  await userEvent.click(await screen.findByText("External browser"));
  await screen.findByRole("button", { name: /service URL: External browser/ });
});
it("changes the mute row check without any audio input or output", async () => {
  function Row() {
    const [value, setValue] = useState(true);
    return <MuteAudioWhileDictatingRow value={value} onChange={setValue} />;
  }
  show(<Row />);
  const toggle = await screen.findByLabelText("Mute audio while dictating");
  expect(toggle.getAttribute("aria-checked")).toBe("true");
  await userEvent.click(toggle);
  await waitFor(() => expect(toggle.getAttribute("aria-checked")).toBe("false"));
});
it("changes the workspace title source and displays the selection on reopen", async () => {
  show(<Display />);
  await click("sidebar-display-preferences-menu");
  await click("sidebar-display-title-source");
  expect(screen.getByTestId("sidebar-workspace-title-sample:one").textContent).toBe("Design notes");
  await click("sidebar-workspace-title-source-branch");
  await waitFor(() =>
    expect(screen.getByTestId("sidebar-workspace-title-sample:one").textContent).toBe("blue"),
  );
  await click("sidebar-display-preferences-menu");
  await click("sidebar-display-title-source");
  await checked("sidebar-workspace-title-source-branch", true);
});
it("changes row labels, trailing space and checks display", async () => {
  show(<Display />);
  await click("sidebar-display-preferences-menu");
  await click("sidebar-display-show");
  const checks = screen.getByTestId("sidebar-workspace-checks-passed");
  const accessible = checks.getAttribute("aria-label");
  expect(accessible).toBeTruthy();
  expect(checks.textContent).not.toBe("");
  expect(screen.getByTestId("sidebar-workspace-timestamp")).toBeTruthy();
  expect(screen.queryByTestId("sidebar-workspace-branch")).toBeNull();
  await click("sidebar-row-item-branch");
  expect((await screen.findByTestId("sidebar-workspace-branch")).textContent).toContain("blue");
  for (const id of ["sidebar-row-item-labels", "sidebar-workspace-trailing-timestamp"]) {
    await checked(id, true);
    await click(id);
    await checked(id, false);
  }
  expect(screen.queryByTestId("sidebar-workspace-timestamp")).toBeNull();
  await click("sidebar-workspace-trailing-diff");
  await screen.findByTestId("sidebar-workspace-diff-stat");
  await checked("sidebar-workspace-trailing-diff", true);
  await click("sidebar-display-checks");
  await click("sidebar-checks-display-icon");
  await waitFor(() =>
    expect(screen.getByTestId("sidebar-workspace-checks-passed").textContent).toBe(""),
  );
  await click("sidebar-display-preferences-menu");
  await click("sidebar-display-show");
  await click("sidebar-display-checks");
  await checked("sidebar-checks-display-icon", true);
  expect(screen.getByTestId("sidebar-workspace-checks-passed").getAttribute("aria-label")).toBe(
    accessible,
  );
});
it("does not offer stale contributed header or badge choices with an empty catalog", async () => {
  await AsyncStorage.setItem(
    APP_SETTINGS_KEY,
    JSON.stringify({
      sidebarNavItems: [{ key: "plugin:sample:item", visible: true }],
      sidebarPluginRowBadgeItems: { "sample/dot": true },
    }),
  );
  expect(await loadAppSettingsFromStorage()).toMatchObject({
    sidebarNavItems: [{ key: "plugin:sample:item", visible: true }],
    sidebarPluginRowBadgeItems: { "sample/dot": true },
  });
  show(
    <>
      <SidebarNavSection />
      <SidebarDisplayPreferencesMenu />
    </>,
  );
  await click("sidebar-display-preferences-menu");
  await click("sidebar-display-show");
  await screen.findByTestId("sidebar-row-item-labels");
  expect(screen.queryByTestId("sidebar-nav-section-header")).toBeNull();
  expect(screen.queryByTestId("sidebar-plugin-row-badge-items-separator")).toBeNull();
});
it("chooses and forgets a built-in Markdown viewer without opening a file", async () => {
  await AsyncStorage.setItem(
    APP_SETTINGS_KEY,
    JSON.stringify({ filePanelAssociations: { "ext:md": "missing" } }),
  );
  show(<FilesSection />);
  const row = within(await screen.findByTestId("file-panel-settings-row-ext:md"));
  await userEvent.click(row.getByRole("button", { name: /^\.md: Not on/ }));
  await userEvent.click(await screen.findByText(/Markdown/));
  await row.findByRole("button", { name: /^\.md: Markdown/ });
  await userEvent.click(row.getByText("Ask again"));
  await waitFor(() => expect(screen.queryByTestId("file-panel-settings-row-ext:md")).toBeNull());
});

it("falls back from an unavailable saved theme and lets the user select Light", async () => {
  const id = "sample/theme/ink";
  await AsyncStorage.setItem(
    APP_SETTINGS_KEY,
    JSON.stringify({
      theme: "plugin",
      pluginThemeId: id,
      pluginThemeSnapshot: {
        id,
        serverId: "fixture",
        contribution: {
          id: "ink",
          name: "Ink sample",
          appearance: "dark",
          colors: {
            background: "#141414",
            foreground: "#ffffff",
            raised: "#272727",
            control: "#343434",
            border: "#414141",
            mutedForeground: "#dddddd",
            ring: "#ffcc88",
          },
        },
      },
    }),
  );
  expect(await loadAppSettingsFromStorage()).toMatchObject({
    theme: "plugin",
    pluginThemeId: id,
    pluginThemeSnapshot: { id, contribution: { name: "Ink sample" } },
  });
  show(
    <AppearanceProvider>
      <ThemePicker />
    </AppearanceProvider>,
  );
  const system = await screen.findByRole("radio", { name: "System" });
  await waitFor(() => expect(system.getAttribute("aria-checked")).toBe("true"));
  expect(screen.queryByRole("radio", { name: "Ink sample" })).toBeNull();
  const light = screen.getByRole("radio", { name: "Light" });
  await userEvent.click(light);
  await waitFor(() => expect(light.getAttribute("aria-checked")).toBe("true"));
  expect(system.getAttribute("aria-checked")).toBe("false");
  await waitFor(async () =>
    expect((await loadAppSettingsFromStorage()).pluginThemeSnapshot).toBeNull(),
  );
});
