import { finishWorkspaceTraversal } from "@/navigation/workspace-route-navigation";
import { useProjectPickerHost } from "@/navigation/use-project-picker-host";
import { CompactExplorerSidebarHost } from "@/app/compact-explorer-sidebar-host";
import { useCallback, useEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import { Outlet, useLocation } from "react-router";
import { useStoreReady } from "@/app/_layout";
import { CommandCenter } from "@/command-center/command-center";
import { CommandCenterProvider } from "@/command-center/provider";
import { CommandCenterRootActions } from "@/command-center/root-registration";
import { CommandCenterWorkspaceActions } from "@/command-center/workspace-registration";
import { HostChooserModal } from "@/hosts/host-chooser";
import {
  canDesktopAppSidebarShare,
  resolveDesktopAppContentMinimum,
  resolveDesktopSidebarVisibility,
  resolveDesktopSidebarWidth,
} from "@/app/desktop-sidebar-layout";
import { SidebarModelProvider } from "@/sidebar/sidebar-model";
import { WorkspacePinShortcutHandler } from "@/app/workspace-pin-shortcut-handler";
import { WorkspaceRenameHost } from "@/app/workspace-rename-host";
import { WorkspaceShortcutTargetsSubscriber } from "@/app/workspace-shortcut-targets-subscriber";
import { WorktreeSetupCalloutSource } from "@/app/worktree-setup-callout-source";
import { useIsCompactFormFactor } from "@/constants/layout";
import { useActiveWorktreeNewAction } from "@/app/use-active-worktree-new-action";
import { useCompactWebViewportZoomLock } from "@/platform/use-compact-web-viewport-zoom-lock";
import { useGlobalNewWorkspaceAction } from "@/app/use-global-new-workspace-action";
import { useKeyboardShortcuts } from "@/app/use-keyboard-shortcuts";
import { useImportSession } from "@/screens/use-import-session";
import { useOpenAddProject } from "@/hooks/use-open-add-project";
import { useAppSettings } from "@/hooks/use-settings";
import { useKeyboardActionDispatcher } from "@/keyboard/keyboard-action-dispatcher-context";
import { useHosts } from "@/runtime/host-runtime";
import { usePanelStore } from "@/stores/panel-store";
import { getNextThemePreference } from "@/styles/theme";
import {
  parseHostWorkspaceRouteFromPathname,
  parseServerIdFromPathname,
} from "@/utils/host-routes";
import { AppSidebar } from "@/app/app-sidebar";
import { SidebarResizeRail } from "@/app/sidebar-resize-rail";
import { SidebarSlotProvider } from "@/app/sidebar-slot";
import { WorkspaceLayer } from "@/app/workspace-layer";
import { Sidebar, SidebarInset, SidebarProvider, useSidebar } from "@/ui/sidebar";
import { useWindowDimensions } from "@/platform/use-window-dimensions";
import { cn } from "cn";

const ignoreOpenChange = () => {};

// Routes that stand alone without app chrome, as in the Expo app's root layout.
const STANDALONE_ONBOARDING_ROUTES = new Set(["", "/", "/welcome", "/pair-scan"]);

function isSettingsPathname(pathname: string): boolean {
  return (
    pathname === "/settings" || pathname.startsWith("/settings/") || pathname.endsWith("/settings")
  );
}

/**
 * The compact sidebar is shadcn's sheet; its open state mirrors the panel store's mobile panel so
 * shared code that opens or closes "agent-list" drives it, and a dismissed sheet updates the store.
 */
function MobileSidebarSync() {
  const { isMobile, openMobile, setOpenMobile } = useSidebar();
  const target = usePanelStore((state) => state.mobilePanel.target);
  const showMobileAgent = usePanelStore((state) => state.showMobileAgent);
  const showMobileAgentList = usePanelStore((state) => state.showMobileAgentList);
  const storeOpen = isMobile && target === "agent-list";
  const panelActionsRef = useRef({ isMobile, target, showMobileAgent, showMobileAgentList });

  useEffect(() => {
    panelActionsRef.current = { isMobile, target, showMobileAgent, showMobileAgentList };
  }, [isMobile, showMobileAgent, showMobileAgentList, target]);

  useEffect(() => {
    setOpenMobile(storeOpen);
  }, [setOpenMobile, storeOpen]);

  // Only a change of the sheet itself is a user action to mirror back.
  useEffect(() => {
    const current = panelActionsRef.current;
    if (!current.isMobile) return;
    if (openMobile && current.target !== "agent-list") current.showMobileAgentList();
    if (!openMobile && current.target === "agent-list") current.showMobileAgent();
  }, [openMobile, panelActionsRef]);

  return null;
}

export function AppChrome() {
  const isCompactLayout = useIsCompactFormFactor();
  // As the Expo app's AppContainer: on a phone the page does not zoom (pinch, or iOS zooming into
  // a focused field).
  useCompactWebViewportZoomLock(isCompactLayout);
  return <AppChromeContent />;
}

function AppChromeContent() {
  const sidebarScrollTop = useRef(0);
  // The closing sidebar still owns Escape; open the next modal after its layer is removed.
  const pendingSidebarAction = useRef<(() => void) | null>(null);
  const { pathname, key } = useLocation();
  useEffect(() => finishWorkspaceTraversal(key), [key]);
  const hosts = useHosts();
  const storeReady = useStoreReady();
  const isCompactLayout = useIsCompactFormFactor();
  const { width: viewportWidth } = useWindowDimensions();
  const keyboardActionDispatcher = useKeyboardActionDispatcher();
  const { open: openImportSession, sheet: importSessionSheet } = useImportSession();
  const { settings, updateSettings } = useAppSettings();
  const openAddProject = useOpenAddProject();
  const pickerHostId = useProjectPickerHost()?.serverId;
  const showMobileAgent = usePanelStore((state) => state.showMobileAgent);
  const runSidebarAction = useCallback(
    (action: () => void) => {
      if (isCompactLayout) {
        pendingSidebarAction.current = action;
        showMobileAgent();
        return;
      }
      action();
    },
    [isCompactLayout, showMobileAgent],
  );
  const addProjectFromSidebar = useCallback(
    () => runSidebarAction(() => openAddProject(pickerHostId)),
    [openAddProject, pickerHostId, runSidebarAction],
  );
  const importFromSidebar = useCallback(
    () => runSidebarAction(openImportSession),
    [openImportSession, runSidebarAction],
  );
  const handleSidebarCloseAutoFocus = useCallback((event: Event) => {
    const action = pendingSidebarAction.current;
    if (!action) return;
    pendingSidebarAction.current = null;
    event.preventDefault();
    action();
  }, []);
  useEffect(
    () => () => {
      pendingSidebarAction.current = null;
    },
    [],
  );

  const routeServerId = useMemo(() => parseServerIdFromPathname(pathname), [pathname]);
  const hasInvalidHostParam =
    routeServerId !== null && !hosts.some((host) => host.serverId === routeServerId);
  const isSettingsRoute = isSettingsPathname(pathname);
  const chromeEnabled =
    storeReady &&
    !STANDALONE_ONBOARDING_ROUTES.has(pathname) &&
    !isSettingsRoute &&
    !hasInvalidHostParam;

  const toggleMobileAgentList = usePanelStore((state) => state.toggleMobileAgentList);
  const toggleDesktopAgentList = usePanelStore((state) => state.toggleDesktopAgentList);
  const exitFocusMode = usePanelStore((state) => state.exitFocusMode);
  const isFocusModeEnabled = usePanelStore((state) => state.desktop.focusModeEnabled);
  const isDesktopAgentListOpen = usePanelStore((state) => state.desktop.agentListOpen);
  const storedSidebarWidth = usePanelStore((state) => state.sidebarWidth);
  const sidebarWidth = resolveDesktopSidebarWidth({
    requestedWidth: storedSidebarWidth,
    viewportWidth,
  });
  // shadcn's width variable; while the rail drags, the rail writes it directly (sidebar-resize-rail).
  const providerStyle = useMemo(
    () => ({ "--sidebar-width": `${sidebarWidth}px` }) as CSSProperties,
    [sidebarWidth],
  );
  const isWorkspaceFocusModeEnabled =
    parseHostWorkspaceRouteFromPathname(pathname) !== null && isFocusModeEnabled;
  const toggleAgentList = useCallback(
    () => (isCompactLayout ? toggleMobileAgentList() : toggleDesktopAgentList()),
    [isCompactLayout, toggleMobileAgentList, toggleDesktopAgentList],
  );

  const cycleTheme = useCallback(() => {
    void updateSettings({ theme: getNextThemePreference(settings.theme) });
  }, [settings.theme, updateSettings]);

  const toggleBothSidebars = useCallback(() => {
    // The focused workspace owns the explorer, so it answers first; elsewhere there is only the list.
    if (keyboardActionDispatcher.dispatch({ id: "sidebar.toggle.both", scope: "sidebar" })) return;
    toggleAgentList();
  }, [keyboardActionDispatcher, toggleAgentList]);

  const keyboardShortcutsEnabled = chromeEnabled || pathname.startsWith("/settings");
  useKeyboardShortcuts({
    enabled: keyboardShortcutsEnabled,
    isMobile: isCompactLayout,
    isWorkspaceFocusModeEnabled,
    toggleAgentList,
    toggleBothSidebars,
    exitFocusMode,
    cycleTheme,
  });
  useActiveWorktreeNewAction();
  useGlobalNewWorkspaceAction();

  const desktopSidebarVisible = resolveDesktopSidebarVisibility({
    chromeEnabled,
    isCompactLayout,
    isMounted: !isWorkspaceFocusModeEnabled,
    isOpen: isDesktopAgentListOpen,
    canShare: canDesktopAppSidebarShare({
      contentMinimumWidth: resolveDesktopAppContentMinimum({ isSettingsRoute }),
      sidebarWidth,
      viewportWidth,
    }),
  });
  // The sidebar stays subscribed while collapsed (it stays mounted, offcanvas): re-subscribing on
  // every expand refetched every host's directory and re-rendered the list through the animation.
  const sidebarActive = chromeEnabled;
  // One desktop sidebar for every route: the workspace list, or the navigation a route renders
  // into it (Settings, through SidebarSlotPortal). Settings on a phone is its own full page.
  const [slotElement, setSlotElement] = useState<HTMLDivElement | null>(null);
  const [slotClaimed, setSlotClaimed] = useState(false);
  const sidebarSlot = useMemo(
    () => ({ element: slotElement, setClaimed: setSlotClaimed }),
    [slotElement],
  );
  const routeOwnsSidebar = !chromeEnabled && slotClaimed;
  const framed = !(isSettingsRoute && isCompactLayout);
  const sidebarOpen = routeOwnsSidebar ? !isCompactLayout : desktopSidebarVisible;
  // Keep one workspace ancestry across breakpoints so drafts and pending actions survive.
  // Memoized: toggling the sidebar must not re-render the page beneath it.
  const content = useMemo(() => {
    const routed = (
      <WorkspaceLayer>
        <Outlet />
      </WorkspaceLayer>
    );
    return (
      <CompactExplorerSidebarHost enabled={chromeEnabled && isCompactLayout}>
        {routed}
      </CompactExplorerSidebarHost>
    );
  }, [chromeEnabled, isCompactLayout]);

  return (
    <CommandCenterProvider>
      <SidebarModelProvider active={sidebarActive}>
        <SidebarSlotProvider value={sidebarSlot}>
          <SidebarProvider
            open={sidebarOpen}
            onOpenChange={ignoreOpenChange}
            style={providerStyle}
            className="h-svh **:data-[slot=sidebar-container]:transition-none **:data-[slot=sidebar-gap]:transition-none"
          >
            <MobileSidebarSync />
            {/* One element for both, so a workspace covered by Settings stays mounted (the
              workspace layer); Settings on a phone run full-bleed as a plain block. */}
            {importSessionSheet}
            {framed ? (
              <Sidebar data-testid="left-sidebar" onCloseAutoFocus={handleSidebarCloseAutoFocus}>
                {chromeEnabled ? (
                  <AppSidebar
                    onAddProject={addProjectFromSidebar}
                    onImportSession={importFromSidebar}
                    scrollTopRef={sidebarScrollTop}
                  />
                ) : (
                  <div ref={setSlotElement} className="flex min-h-0 flex-1 flex-col" />
                )}
                {/* Focus mode hides the sidebar on purpose; the rail would only toggle it unseen.
                A route's own navigation cannot be collapsed: the rail only resizes it. */}
                {(chromeEnabled || routeOwnsSidebar) &&
                !isCompactLayout &&
                !isWorkspaceFocusModeEnabled ? (
                  <SidebarResizeRail
                    width={sidebarWidth}
                    viewportWidth={viewportWidth}
                    collapsible={!routeOwnsSidebar}
                  />
                ) : null}
              </Sidebar>
            ) : null}
            <SidebarInset
              className={cn("min-h-0 overflow-hidden", !framed && "block flex-1 bg-transparent")}
            >
              {content}
            </SidebarInset>
          </SidebarProvider>
        </SidebarSlotProvider>
        <WorkspaceShortcutTargetsSubscriber enabled={keyboardShortcutsEnabled} />
      </SidebarModelProvider>
      <WorktreeSetupCalloutSource />
      <CommandCenterRootActions />
      <CommandCenterWorkspaceActions />
      <WorkspacePinShortcutHandler />
      <WorkspaceRenameHost />
      <CommandCenter />
      <HostChooserModal />
    </CommandCenterProvider>
  );
}
