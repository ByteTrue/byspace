import { SetupRow } from "./setup-guide";
// Port of archive/expo-app:packages/app/src/screens/settings-screen.tsx: the settings sidebar, detail pane, General and About. Same logic, DOM view.
import { SidebarSlotPortal } from "@/app/sidebar-slot";
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
  type KeyboardEvent,
  type FocusEvent,
} from "react";
import type { ComponentType, ReactNode } from "react";
import { Switch } from "@/ui/switch";
import { useRouter } from "@/platform/navigation";
import { useSettingsHostSelection } from "@/app/settings/visit";
import { cn } from "cn";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import {
  ArrowLeft,
  Settings,
  Palette,
  PanelLeft,
  MessageSquare,
  Keyboard,
  Server,
  Laptop,
  Layers,
  Boxes,
  Crown,
  FolderOpen,
  Gauge,
  Smartphone,
  Globe,
  Sparkles,
  Plug,
  SquareTerminal,
  Info,
  Bell,
  Plus,
  FolderGit2,
  ChevronsUpDown,
  type LucideIcon,
  Cable,
} from "lucide-react";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/ui/select";
import { SidebarHeaderRow } from "@/sidebar/sidebar-header-row";
import {
  SidebarContent,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
} from "@/ui/sidebar";
import { HostIcon } from "@/hosts/host-icon";
import { HostPicker as SharedHostPicker } from "@/hosts/host-picker";
import { HostStatusDot } from "@/hosts/host-status-dot";
import { SettingsSection } from "@/components/settings/headings/settings-section";
import { AppearanceSection, ChatSection } from "@/settings/appearance/appearance-section";
import { SidebarNavSection } from "@/settings/appearance/sidebar-nav-section";
import {
  useAppSettings,
  parseTerminalScrollbackLines,
  type AppSettings,
} from "@/hooks/use-settings";
import { useHosts } from "@/runtime/host-runtime";
import {
  orderHostsLocalFirst,
  resolveActiveHostServerId,
  type HostProfile,
} from "@/types/host-connection";
import { BackHeader } from "@/components/headers/back-header";
import { ScreenHeader } from "@/components/headers/screen-header";
import { AddHostMethodModal } from "@/hosts/add-host-method-modal";
import { AddHostModal } from "@/hosts/add-host-modal";
import { PairLinkModal } from "@/hosts/pair-link-modal";
import { Button } from "@/ui/button";

import { CommunityLinks } from "@/screens/community-links";
import { WebPushSection } from "@/settings/web-push-section";
import { NotificationsSection } from "@/settings/notifications-section";
import { SendingSection } from "@/settings/sending-section";
import { KeyboardShortcutsSection } from "@/settings/keyboard-shortcuts-section";
import { HostDetailPage, HostsSection } from "@/settings/device-hosts-page";
import { RetainedPanel } from "@/widgets/retained-panel";
import { useWindowDimensions } from "@/platform/use-window-dimensions";
import { ProviderDetailPage } from "@/provider-settings/provider-detail-page";
import { WebAppActions } from "@/app/web-app";
import { resolveAppVersion } from "@/utils/app-version";
import { openChangelog } from "@/changelog/open-changelog";
import { useAppDiagnosticStore } from "@/diagnostics/store";
import {
  LANGUAGE_OPTIONS,
  formatLanguageOptionLabel,
  parseAppLanguage,
  type AppLanguage,
  type SupportedLocale,
} from "@/i18n/locales";
import { HostRelayPage } from "@/settings/host-relay-section";
import {
  HostAgentProfilesPage,
  HostChiefPage,
  HostDaemonPage,
  HostDevicesPage,
  HostProvidersPage,
  HostTerminalsPage,
  HostToolsPage,
  HostUsagePage,
  HostMcpHubPage,
  HostWorkspacesPage,
} from "@/settings/host-page";

import { McpServerSettings } from "@/mcp-server/settings-page";
import ProjectsScreen from "@/projects/projects-screen";
import ProjectSettingsScreen from "@/projects/project-settings-screen";
import { useIsCompactFormFactor } from "@/constants/layout";
import { useLocalDaemonServerId } from "@/hooks/use-is-local-daemon";
import {
  buildSettingsHostSectionRoute,
  buildSettingsSectionRoute,
  normalizeHostSectionSlug,
  normalizeSettingsSectionSlug,
  type HostSectionSlug,
  type SettingsSectionSlug,
} from "@/utils/host-routes";
import {
  openDeviceHostSettings,
  returnFromSettings,
  type SettingsView,
} from "@/navigation/settings-navigation";
import { useThemeObject } from "@/app/theme-object";
import { formatVersionWithPrefix } from "@/lib/format-version";
import { ICON_SIZE } from "@/styles/theme";
import { Input } from "@/ui/input";
import { SettingsRow, SettingsCard } from "@/components/settings";

function selectOnFocus(event: FocusEvent<HTMLInputElement>): void {
  event.currentTarget.select();
}

// ---------------------------------------------------------------------------
// View model
// ---------------------------------------------------------------------------

interface SidebarSectionItem {
  id: SettingsSectionSlug;
  labelKey: string;
  icon: LucideIcon;
}

const SIDEBAR_SECTION_ITEMS: SidebarSectionItem[] = [
  { id: "general", labelKey: "settings.sections.general", icon: Settings },
  { id: "hosts", labelKey: "settings.sections.hosts", icon: Laptop },
  { id: "appearance", labelKey: "settings.sections.appearance", icon: Palette },
  { id: "sidebar", labelKey: "settings.sections.sidebar", icon: PanelLeft },
  { id: "chat", labelKey: "settings.sections.chat", icon: MessageSquare },
  { id: "shortcuts", labelKey: "settings.sections.shortcuts", icon: Keyboard },
  { id: "notifications", labelKey: "settings.sections.notifications", icon: Bell },
  { id: "about", labelKey: "settings.sections.about", icon: Info },
];

interface HostSectionItem {
  id: HostSectionSlug;
  labelKey: string;
  icon: LucideIcon;
}

const HOST_SECTION_ITEMS: HostSectionItem[] = [
  { id: "providers", labelKey: "settings.hostSections.providers", icon: Boxes },
  { id: "agent-profiles", labelKey: "settings.hostSections.agentProfiles", icon: Layers },
  { id: "tools", labelKey: "settings.hostSections.tools", icon: Sparkles },
  { id: "mcp-hub", labelKey: "settings.hostSections.mcpHub", icon: Plug },
  { id: "chief", labelKey: "settings.hostSections.chief", icon: Crown },
  { id: "projects", labelKey: "settings.hostSections.projects", icon: FolderOpen },
  { id: "workspaces", labelKey: "settings.hostSections.workspaces", icon: FolderGit2 },
  { id: "usage", labelKey: "usage.title", icon: Gauge },
  { id: "terminals", labelKey: "settings.hostSections.terminals", icon: SquareTerminal },
  { id: "devices", labelKey: "settings.hostSections.devices", icon: Smartphone },
  { id: "mcp-server", labelKey: "settings.hostSections.mcpServer", icon: Cable },
  { id: "daemon", labelKey: "settings.hostSections.daemon", icon: Server },
  { id: "relay", labelKey: "settings.hostSections.relay", icon: Globe },
];

function renderHostSettingsContent(view: Extract<SettingsView, { kind: "host" }>): ReactNode {
  const section = normalizeHostSectionSlug(view.section) ?? "daemon";
  switch (section) {
    case "providers":
      return <HostProvidersPage serverId={view.serverId} />;
    case "agent-profiles":
      return <HostAgentProfilesPage serverId={view.serverId} />;
    case "tools":
      return <HostToolsPage serverId={view.serverId} />;
    case "mcp-hub":
      return <HostMcpHubPage serverId={view.serverId} />;
    case "mcp-server":
      return <McpServerSettings serverId={view.serverId} />;
    case "chief":
      return <HostChiefPage serverId={view.serverId} />;
    case "projects":
      return <ProjectsScreen serverId={view.serverId} />;
    case "workspaces":
      return <HostWorkspacesPage serverId={view.serverId} />;
    case "usage":
      return <HostUsagePage key={view.serverId} serverId={view.serverId} />;
    case "terminals":
      return <HostTerminalsPage serverId={view.serverId} />;
    case "devices":
      return <HostDevicesPage serverId={view.serverId} />;
    case "relay":
      return <HostRelayPage serverId={view.serverId} />;
    case "daemon":
      return <HostDaemonPage serverId={view.serverId} />;
  }
}

// ---------------------------------------------------------------------------
// Trigger + sidebar style helpers
// ---------------------------------------------------------------------------

function getActiveLocale(language: string | undefined): SupportedLocale {
  const parsed = parseAppLanguage(language);
  return parsed && parsed !== "system" ? parsed : "en";
}

// ---------------------------------------------------------------------------
// Section components
// ---------------------------------------------------------------------------

interface GeneralSectionProps {
  settings: AppSettings;
  handleLanguageChange: (language: AppLanguage) => void;
}

function GeneralSection({ settings, handleLanguageChange }: GeneralSectionProps) {
  const { t, i18n } = useTranslation();
  const activeLocale = getActiveLocale(i18n.language);
  const handleLanguageValue = useCallback(
    (value: string) => {
      const option = LANGUAGE_OPTIONS.find((candidate) => candidate.value === value);
      if (option) handleLanguageChange(option.value);
    },
    [handleLanguageChange],
  );
  const selectedLanguageOption = LANGUAGE_OPTIONS.find(
    (option) => option.value === settings.language,
  );
  const selectedLanguageLabel = selectedLanguageOption
    ? formatLanguageOptionLabel(
        selectedLanguageOption,
        activeLocale,
        t(selectedLanguageOption.labelKey),
      )
    : settings.language;

  return (
    <SettingsSection title={t("settings.general.title")}>
      <SettingsCard>
        <SettingsRow
          label={t("settings.general.language.label")}
          hint={t("settings.general.language.description")}
        >
          <Select value={settings.language} onValueChange={handleLanguageValue}>
            <SelectTrigger aria-label={selectedLanguageLabel}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent align="end">
              {LANGUAGE_OPTIONS.map((option) => (
                <SelectItem key={option.value} value={option.value}>
                  {formatLanguageOptionLabel(option, activeLocale, t(option.labelKey))}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </SettingsRow>
        <SetupRow />
      </SettingsCard>
    </SettingsSection>
  );
}

interface EditorSectionProps {
  settings: AppSettings;
  handleVimKeybindingsChange: (enabled: boolean) => void;
}

function EditorSection({ settings, handleVimKeybindingsChange }: EditorSectionProps) {
  const { t } = useTranslation();

  return (
    <SettingsSection title={t("settings.editor.title")}>
      <SettingsCard>
        <SettingsRow
          label={t("settings.editor.vimKeybindings")}
          hint={t("settings.editor.vimHint")}
        >
          <Switch
            checked={settings.vimKeybindings}
            onCheckedChange={handleVimKeybindingsChange}
            aria-label={t("settings.editor.vimKeybindings")}
            data-testid="vim-keybindings-toggle"
          />
        </SettingsRow>
      </SettingsCard>
    </SettingsSection>
  );
}

interface TerminalSectionProps {
  settings: AppSettings;
  handleTerminalScrollbackLinesChange: (lines: number) => void;
}

function TerminalSection({ settings, handleTerminalScrollbackLinesChange }: TerminalSectionProps) {
  const { t } = useTranslation();
  const [terminalScrollbackValue, setTerminalScrollbackValue] = useState(
    String(settings.terminalScrollbackLines),
  );

  const handleTerminalScrollbackChangeText = useCallback((value: string) => {
    setTerminalScrollbackValue(value.replace(/[^\d]/g, ""));
  }, []);
  const handleTerminalScrollbackInput = useCallback(
    (event: ChangeEvent<HTMLInputElement>) =>
      handleTerminalScrollbackChangeText(event.target.value),
    [handleTerminalScrollbackChangeText],
  );

  const commitTerminalScrollback = useCallback(() => {
    const parsed = parseTerminalScrollbackLines(terminalScrollbackValue);
    const nextValue = parsed ?? settings.terminalScrollbackLines;
    setTerminalScrollbackValue(String(nextValue));
    if (nextValue !== settings.terminalScrollbackLines) {
      handleTerminalScrollbackLinesChange(nextValue);
    }
  }, [
    handleTerminalScrollbackLinesChange,
    settings.terminalScrollbackLines,
    terminalScrollbackValue,
  ]);
  const handleCommitTerminalScrollbackEnter = useCallback(
    (event: KeyboardEvent<HTMLInputElement>) => {
      if (event.key === "Enter" && !event.nativeEvent.isComposing) commitTerminalScrollback();
    },
    [commitTerminalScrollback],
  );

  useEffect(() => {
    setTerminalScrollbackValue(String(settings.terminalScrollbackLines));
  }, [settings.terminalScrollbackLines]);

  return (
    <SettingsSection title={t("settings.general.terminal")}>
      <SettingsCard>
        <SettingsRow
          label={t("settings.general.terminalScrollback.label")}
          hint={t("settings.general.terminalScrollback.description")}
        >
          <Input
            value={terminalScrollbackValue}
            onChange={handleTerminalScrollbackInput}
            onBlur={commitTerminalScrollback}
            onKeyDown={handleCommitTerminalScrollbackEnter}
            inputMode="numeric"
            onFocus={selectOnFocus}
            className="w-28 text-right"
            aria-label={t("settings.general.terminalScrollback.accessibilityLabel")}
          />
        </SettingsRow>
      </SettingsCard>
    </SettingsSection>
  );
}

interface AboutSectionProps {
  appVersionText: string;
}

function AboutSection({ appVersionText }: AboutSectionProps) {
  const { t } = useTranslation();
  const openAppDiagnostic = useAppDiagnosticStore((state) => state.open);
  const whatsNewRow = useMemo(() => <WhatsNewRow />, []);
  const diagnosticRow = useMemo(
    () => (
      <SettingsRow
        testID="app-diagnostic-row"
        label={t("settings.diagnostics.app.rowTitle")}
        hint={t("settings.diagnostics.app.rowHint")}
      >
        <Button variant="secondary" size="sm" onClick={openAppDiagnostic}>
          {t("settings.diagnostics.app.run")}
        </Button>
      </SettingsRow>
    ),
    [openAppDiagnostic, t],
  );
  return (
    <>
      <SettingsSection title={t("settings.about.title")}>
        <SettingsCard>
          <SettingsRow label={t("settings.about.appVersion")} hint={t("settings.about.thisDevice")}>
            <span className="text-xs text-muted-foreground">{appVersionText}</span>
          </SettingsRow>
          <WebAppActions />
          {whatsNewRow}
        </SettingsCard>
      </SettingsSection>
      <SettingsSection title={t("settings.diagnostics.title")}>
        <SettingsCard>{diagnosticRow}</SettingsCard>
      </SettingsSection>
      <div className="mt-4">
        <CommunityLinks />
      </div>
    </>
  );
}

function WhatsNewRow() {
  const { t } = useTranslation();
  return (
    <SettingsRow
      label={t("changelog.title")}
      hint={t("settings.about.whatsNewHint")}
      onPress={openChangelog}
      link
      testID="settings-whats-new"
    />
  );
}

/** Web: the built-in daemon option never shows (desktop-only affordance). */
function useEnableBuiltInDaemonOption(): { visible: false; onPress: () => void } {
  return { visible: false, onPress: () => undefined };
}

// ---------------------------------------------------------------------------
// Sidebar
// ---------------------------------------------------------------------------

/**
 * Local daemon first, then remaining hosts in their existing order.
 */
function useSortedHosts(hosts: HostProfile[], localServerId: string | null): HostProfile[] {
  return useMemo(() => orderHostsLocalFirst(hosts, localServerId), [hosts, localServerId]);
}

interface SidebarSectionButtonProps {
  itemId: SettingsSectionSlug;
  label: string;
  icon: LucideIcon;
  isSelected: boolean;
  onSelect: (section: SettingsSectionSlug) => void;
}

function SidebarSectionButton({
  itemId,
  label,
  icon: IconComponent,
  isSelected,
  onSelect,
}: SidebarSectionButtonProps) {
  const handlePress = useCallback(() => {
    onSelect(itemId);
  }, [onSelect, itemId]);
  return (
    <SidebarMenuItem>
      <SidebarMenuButton
        isActive={isSelected}
        aria-current={isSelected ? "page" : undefined}
        onClick={handlePress}
        data-testid={`settings-section-${itemId}`}
      >
        <IconComponent />
        <span>{label}</span>
      </SidebarMenuButton>
    </SidebarMenuItem>
  );
}

interface SidebarHostSectionButtonProps {
  itemId: HostSectionSlug;
  label: string;
  icon: LucideIcon;
  isSelected: boolean;
  onSelect: (section: HostSectionSlug) => void;
}

function SidebarHostSectionButton({
  itemId,
  label,
  icon: IconComponent,
  isSelected,
  onSelect,
}: SidebarHostSectionButtonProps) {
  const handlePress = useCallback(() => {
    onSelect(itemId);
  }, [onSelect, itemId]);
  return (
    <SidebarMenuItem>
      <SidebarMenuButton
        isActive={isSelected}
        aria-current={isSelected ? "page" : undefined}
        onClick={handlePress}
        data-testid={`settings-host-section-${itemId}`}
      >
        <IconComponent />
        <span>{label}</span>
      </SidebarMenuButton>
    </SidebarMenuItem>
  );
}

interface HostPickerProps {
  activeServerId: string | null;
  sortedHosts: HostProfile[];
  onSelectHost: (serverId: string) => void;
  onAddHost: () => void;
  enableBuiltInDaemonOption: { visible: boolean; onPress: () => void };
}

function HostPicker({
  activeServerId,
  sortedHosts,
  onSelectHost,
  onAddHost,
  enableBuiltInDaemonOption,
}: HostPickerProps) {
  const { t } = useTranslation();
  const theme = useThemeObject();
  const [isOpen, setIsOpen] = useState(false);
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const activeHost =
    sortedHosts.find((host) => host.serverId === activeServerId) ?? sortedHosts[0] ?? null;

  const handleOpen = useCallback(() => setIsOpen(true), []);
  const hostOptionTestID = useCallback(
    (serverId: string) => `settings-host-picker-item-${serverId}`,
    [],
  );

  return (
    <SharedHostPicker
      hosts={sortedHosts}
      value={activeServerId ?? ""}
      onSelect={onSelectHost}
      open={isOpen}
      onOpenChange={setIsOpen}
      anchorRef={triggerRef}
      includeAddHost
      onAddHost={onAddHost}
      includeEnableBuiltInDaemon={enableBuiltInDaemonOption.visible}
      onEnableBuiltInDaemon={enableBuiltInDaemonOption.onPress}
      showActiveConnection
      searchable={false}
      title={t("settings.hostPicker.switchHost")}
      desktopMinWidth={240}
      addHostTestID="settings-add-host"
      hostOptionTestID={hostOptionTestID}
    >
      <SidebarMenuItem>
        <SidebarMenuButton
          ref={triggerRef}
          onClick={handleOpen}
          aria-label={t("settings.hostPicker.switchHost")}
          data-testid="settings-host-picker"
        >
          {activeHost ? (
            <span className="flex flex-row items-center gap-1.5">
              <HostStatusDot serverId={activeHost.serverId} />
              <HostIcon
                serverId={activeHost.serverId}
                size={ICON_SIZE.sm}
                fallbackColor={theme.colors.foregroundMuted}
              />
            </span>
          ) : null}
          <span>{activeHost?.label ?? t("settings.groups.host")}</span>
          <ChevronsUpDown className="ml-auto" />
        </SidebarMenuButton>
      </SidebarMenuItem>
    </SharedHostPicker>
  );
}

interface SettingsSidebarProps {
  view: SettingsView;
  onSelectSection: (section: SettingsSectionSlug) => void;
  onSelectHostSection: (section: HostSectionSlug) => void;
  onSelectHost: (serverId: string) => void;
  onAddHost: () => void;
  onBackToWorkspace: () => void;
  activeHostServerId: string | null;
  layout: "desktop" | "mobile";
}

function SettingsSidebar({
  view,
  onSelectSection,
  onSelectHostSection,
  onSelectHost,
  onAddHost,
  onBackToWorkspace,
  activeHostServerId,
  layout,
}: SettingsSidebarProps) {
  const { t } = useTranslation();
  const hosts = useHosts();
  const localServerId = useLocalDaemonServerId();
  const sortedHosts = useSortedHosts(hosts, localServerId);
  const hasHosts = sortedHosts.length > 0;
  const enableBuiltInDaemonOption = useEnableBuiltInDaemonOption();
  const items = SIDEBAR_SECTION_ITEMS;
  const isDesktop = layout === "desktop";
  let selectedSectionId: SettingsSectionSlug | null = null;
  if (view.kind === "section") selectedSectionId = view.section;
  if (view.kind === "deviceHost") selectedSectionId = "hosts";
  let selectedHostSection: HostSectionSlug | null = null;
  if (view.kind === "host") selectedHostSection = view.section;
  if (view.kind === "project") selectedHostSection = "projects";
  if (view.kind === "provider") selectedHostSection = "providers";

  const sidebarBody = (
    <>
      <SidebarGroup>
        <SidebarGroupLabel>{t("settings.groups.device")}</SidebarGroupLabel>
        <SidebarGroupContent>
          <SidebarMenu>
            {items.map((item) => (
              <SidebarSectionButton
                key={item.id}
                itemId={item.id}
                label={t(item.labelKey)}
                icon={item.icon}
                isSelected={selectedSectionId === item.id}
                onSelect={onSelectSection}
              />
            ))}
          </SidebarMenu>
        </SidebarGroupContent>
      </SidebarGroup>
      <SidebarGroup>
        {hasHosts ? (
          <>
            <SidebarGroupLabel>{t("settings.groups.host")}</SidebarGroupLabel>
            <SidebarGroupContent>
              <SidebarMenu>
                <HostPicker
                  activeServerId={activeHostServerId}
                  sortedHosts={sortedHosts}
                  onSelectHost={onSelectHost}
                  onAddHost={onAddHost}
                  enableBuiltInDaemonOption={enableBuiltInDaemonOption}
                />
                {HOST_SECTION_ITEMS.map((item) => (
                  <SidebarHostSectionButton
                    key={item.id}
                    itemId={item.id}
                    label={t(item.labelKey)}
                    icon={item.icon}
                    isSelected={selectedHostSection === item.id}
                    onSelect={onSelectHostSection}
                  />
                ))}
              </SidebarMenu>
            </SidebarGroupContent>
          </>
        ) : (
          <SidebarGroupContent>
            <SidebarMenu>
              <SidebarMenuItem>
                <SidebarMenuButton onClick={onAddHost} data-testid="settings-add-host">
                  <Plus />
                  <span>{t("settings.addHost")}</span>
                </SidebarMenuButton>
              </SidebarMenuItem>
              {enableBuiltInDaemonOption.visible ? (
                <SidebarMenuItem>
                  <SidebarMenuButton
                    onClick={enableBuiltInDaemonOption.onPress}
                    data-testid="settings-enable-built-in-daemon"
                  >
                    <Server />
                    <span>{t("settings.enableBuiltInDaemon")}</span>
                  </SidebarMenuButton>
                </SidebarMenuItem>
              ) : null}
            </SidebarMenu>
          </SidebarGroupContent>
        )}
      </SidebarGroup>
    </>
  );

  if (!isDesktop) {
    return (
      <nav
        aria-label={t("settings.title")}
        className="p-2 [&_[data-sidebar=menu]]:gap-0.5 [&_[data-sidebar=menu]]:overflow-hidden [&_[data-sidebar=menu]]:rounded-2xl [&_[data-sidebar=menu-button]]:h-[52px] [&_[data-sidebar=menu-button]]:gap-3 [&_[data-sidebar=menu-button]]:rounded-none [&_[data-sidebar=menu-button]]:bg-muted/40 [&_[data-sidebar=menu-button]]:px-4 [&_[data-sidebar=menu-button]]:text-base [&_[data-sidebar=group-label]]:px-4 [&_[data-sidebar=group-label]]:text-sm"
        data-testid="settings-sidebar"
      >
        {sidebarBody}
      </nav>
    );
  }
  return (
    <nav
      aria-label={t("settings.title")}
      className="flex min-h-0 flex-1 flex-col bg-muted/60 [&_[data-sidebar=menu]]:gap-0.5 [&_[data-sidebar=menu-button]]:h-7 [&_[data-sidebar=menu-button]]:font-normal [&_[data-sidebar=menu-button]]:text-muted-foreground [&_[data-sidebar=menu-button][aria-current=page]]:bg-foreground/10 [&_[data-sidebar=menu-button][aria-current=page]]:text-foreground [&_[data-sidebar=menu-button]]:before:hidden"
      data-testid="settings-sidebar"
    >
      <SidebarHeaderRow
        icon={ArrowLeft}
        label={t("settings.backToWorkspace")}
        onPress={onBackToWorkspace}
        testID="settings-back-to-workspace"
      />
      <SidebarContent data-testid="settings-sidebar-scroll-body">{sidebarBody}</SidebarContent>
    </nav>
  );
}

// ---------------------------------------------------------------------------
// Main screen
// ---------------------------------------------------------------------------

export interface SettingsScreenProps {
  view: SettingsView;
  openAddHostIntent?: string | null;
}

function resolveActiveSettingsView(view: SettingsView, isCompactLayout: boolean): SettingsView {
  if (view.kind === "root" && !isCompactLayout) {
    return { kind: "section", section: "general" };
  }
  if (view.kind === "section") {
    const normalized = normalizeSettingsSectionSlug(view.section);
    return normalized ? { kind: "section", section: normalized } : view;
  }
  if (view.kind === "host") {
    const normalized = normalizeHostSectionSlug(view.section);
    return normalized ? { kind: "host", serverId: view.serverId, section: normalized } : view;
  }
  return view;
}

interface SettingsDetailHeader {
  title: string;
  Icon: ComponentType<{ size: number; color: string }>;
  titleAccessory?: ReactNode;
}

function resolveSettingsDetailHeader(
  activeView: SettingsView,
  t: TFunction,
): SettingsDetailHeader | null {
  if (activeView.kind === "host") {
    const item = HOST_SECTION_ITEMS.find((s) => s.id === activeView.section);
    if (!item) return null;
    return { title: t(item.labelKey), Icon: item.icon };
  }
  if (activeView.kind === "section") {
    const item = SIDEBAR_SECTION_ITEMS.find((s) => s.id === activeView.section);
    if (!item) return null;
    return { title: t(item.labelKey), Icon: item.icon };
  }
  if (activeView.kind === "deviceHost") {
    const item = SIDEBAR_SECTION_ITEMS.find((s) => s.id === "hosts");
    return { title: t("settings.sections.hosts"), Icon: item?.icon ?? Server };
  }
  if (activeView.kind === "project") {
    return { title: t("settings.projects"), Icon: FolderGit2 };
  }
  if (activeView.kind === "provider") {
    return { title: t("settings.hostSections.providers"), Icon: Boxes };
  }
  return null;
}

interface SettingsContentInput {
  activeView: SettingsView;
  settings: AppSettings;
  appVersionText: string;
  isCompactLayout: boolean;
  onBackFromDetail: () => void;
  onHostRemoved: () => void;
  onSelectHost: (serverId: string) => void;
  onAddHost: () => void;
  onLanguageChange: (language: AppLanguage) => void;
  onVimKeybindingsChange: (value: boolean) => void;
  onTerminalScrollbackLinesChange: (value: number) => void;
}

function renderSettingsContent({
  activeView,
  settings,
  appVersionText,
  isCompactLayout,
  onBackFromDetail,
  onHostRemoved,
  onSelectHost,
  onAddHost,
  onLanguageChange,
  onVimKeybindingsChange,
  onTerminalScrollbackLinesChange,
}: SettingsContentInput): ReactNode {
  if (
    activeView.kind === "section" &&
    !SIDEBAR_SECTION_ITEMS.some((item) => item.id === activeView.section)
  ) {
    return null;
  }
  if (activeView.kind === "host") {
    return renderHostSettingsContent(activeView);
  }
  if (activeView.kind === "project") {
    return (
      <ProjectSettingsPane
        key={activeView.serverId}
        view={activeView}
        onBack={onBackFromDetail}
        showBackToProjects={!isCompactLayout}
      />
    );
  }
  if (activeView.kind === "provider") {
    return (
      <ProviderSettingsPane key={activeView.serverId} view={activeView} onBack={onBackFromDetail} />
    );
  }
  if (activeView.kind === "deviceHost") {
    return (
      <HostDetailPage
        serverId={activeView.serverId}
        onBack={onBackFromDetail}
        onHostRemoved={onHostRemoved}
      />
    );
  }
  if (activeView.kind === "section") {
    switch (activeView.section) {
      case "general":
        return <GeneralSection settings={settings} handleLanguageChange={onLanguageChange} />;
      case "hosts":
        return <HostsSection onSelectHost={onSelectHost} onAddHost={onAddHost} />;
      case "appearance":
        return <AppearanceSection />;
      case "sidebar":
        return <SidebarNavSection />;
      case "chat":
        return (
          <>
            <SendingSection />
            <ChatSection />
            <EditorSection
              settings={settings}
              handleVimKeybindingsChange={onVimKeybindingsChange}
            />
            <TerminalSection
              settings={settings}
              handleTerminalScrollbackLinesChange={onTerminalScrollbackLinesChange}
            />
          </>
        );
      case "shortcuts":
        return <KeyboardShortcutsSection />;
      case "notifications":
        return (
          <>
            <NotificationsSection />
            <WebPushSection />
          </>
        );
      case "about":
        return <AboutSection appVersionText={appVersionText} />;
    }
  }
  return null;
}

function SettingsSplitPane({
  kind,
  list,
  children,
}: {
  kind: "provider" | "project";
  list: ReactNode;
  children: ReactNode;
}) {
  const { width } = useWindowDimensions();
  return (
    <div className="flex h-full">
      <RetainedPanel
        active={width >= 1240}
        className="w-[360px] flex-none overflow-y-auto border-r px-4 pt-6"
        testID={kind + "-list-pane"}
      >
        {list}
      </RetainedPanel>
      <div className="min-w-0 flex-1 overflow-y-auto">
        <div className="mx-auto max-w-[720px] p-4 pt-6">{children}</div>
      </div>
    </div>
  );
}

function ProviderSettingsPane({
  view,
  onBack,
}: {
  view: Extract<SettingsView, { kind: "provider" }>;
  onBack: () => void;
}) {
  const list = useMemo(
    () => <HostProvidersPage serverId={view.serverId} selectedProviderId={view.providerId} />,
    [view.serverId, view.providerId],
  );
  return (
    <SettingsSplitPane kind="provider" list={list}>
      <ProviderDetailPage
        key={view.providerId}
        serverId={view.serverId}
        providerId={view.providerId}
        onBack={onBack}
      />
    </SettingsSplitPane>
  );
}

function ProjectSettingsPane({
  view,
  onBack,
  showBackToProjects,
}: {
  view: Extract<SettingsView, { kind: "project" }>;
  onBack: () => void;
  showBackToProjects: boolean;
}) {
  const { t } = useTranslation();
  return (
    <SettingsSplitPane
      kind="project"
      list={
        <>
          <h1 className="mb-6 ml-1 text-[26px] leading-8 font-normal">{t("settings.projects")}</h1>
          <ProjectsScreen serverId={view.serverId} selectedProjectId={view.projectId} />
        </>
      }
    >
      <ProjectSettingsScreen
        key={view.projectId}
        serverId={view.serverId}
        projectId={view.projectId}
        onBackToProjects={onBack}
        showBackToProjects={showBackToProjects}
      />
    </SettingsSplitPane>
  );
}

// The sidebar changes the sibling index on compact screens. Return the keyed
// provider/project pane directly so its inputs and scroll positions survive the resize.
function renderDetailPane(view: SettingsView, content: ReactNode, desktopHeading?: ReactNode) {
  if (view.kind === "provider" || view.kind === "project") {
    return (
      <div key={view.kind} className="min-h-0 flex-1 pb-[env(safe-area-inset-bottom)]">
        {content}
      </div>
    );
  }
  const isWideDetail = view.kind === "host" && view.section === "agent-profiles";
  const detailKey = isWideDetail ? "agent-profiles" : undefined;
  const detailContainerClass = cn(
    "mx-auto flex w-full flex-col p-4 pt-6",
    isWideDetail ? "max-w-[1040px]" : "max-w-[720px]",
  );
  return (
    <div
      key={view.kind === "host" && view.section === "devices" ? view.serverId : detailKey}
      className="min-h-0 flex-1 overflow-y-auto pb-[env(safe-area-inset-bottom)]"
    >
      <div className={detailContainerClass}>
        {desktopHeading}
        {content}
      </div>
    </div>
  );
}

export default function SettingsScreen({ view, openAddHostIntent = null }: SettingsScreenProps) {
  const router = useRouter();
  const { t } = useTranslation();
  const { settings, isLoading: settingsLoading, updateSettings } = useAppSettings();
  const [isAddHostMethodVisible, setIsAddHostMethodVisible] = useState(false);
  const [isDirectHostVisible, setIsDirectHostVisible] = useState(false);
  const [isPasteLinkVisible, setIsPasteLinkVisible] = useState(false);
  const addHostOpenerRef = useRef<HTMLElement | null>(null);
  const lastOpenedAddHostIntentRef = useRef<string | null>(null);
  const beforeLeaveRef = useRef<(() => boolean | Promise<boolean>) | null>(null);
  const _registerBeforeLeave = useCallback((guard: (() => boolean | Promise<boolean>) | null) => {
    beforeLeaveRef.current = guard;
  }, []);
  const runWhenAllowed = useCallback((action: () => void) => {
    const guard = beforeLeaveRef.current;
    if (!guard) {
      action();
      return;
    }
    const result = guard();
    if (typeof result === "boolean") {
      if (result) action();
      return;
    }
    void result.then((allowed) => {
      if (allowed) action();
      return;
    });
  }, []);
  const appVersion = resolveAppVersion();
  const appVersionText = formatVersionWithPrefix(appVersion);
  const isCompactLayout = useIsCompactFormFactor();
  const activeView = useMemo<SettingsView>(
    () => resolveActiveSettingsView(view, isCompactLayout),
    [isCompactLayout, view],
  );
  const hosts = useHosts();
  const localServerId = useLocalDaemonServerId();
  const sortedHosts = useSortedHosts(hosts, localServerId);
  const [selectedSettingsHostServerId, setSelectedSettingsHostServerId] =
    useSettingsHostSelection();

  const activeHostServerId = useMemo(() => {
    if (
      activeView.kind === "host" ||
      activeView.kind === "project" ||
      activeView.kind === "provider"
    ) {
      return activeView.serverId;
    }
    return resolveActiveHostServerId({
      selectedServerId: selectedSettingsHostServerId,
      localServerId,
      hosts,
      orderedHosts: sortedHosts,
    });
  }, [activeView, selectedSettingsHostServerId, localServerId, hosts, sortedHosts]);

  const handleLanguageChange = useCallback(
    (language: AppLanguage) => {
      void updateSettings({ language });
    },
    [updateSettings],
  );

  const handleTerminalScrollbackLinesChange = useCallback(
    (terminalScrollbackLines: number) => {
      void updateSettings({ terminalScrollbackLines });
    },
    [updateSettings],
  );

  const handleVimKeybindingsChange = useCallback(
    (vimKeybindings: boolean) => {
      void updateSettings({ vimKeybindings });
    },
    [updateSettings],
  );

  const closeAddConnectionFlow = useCallback(() => {
    setIsAddHostMethodVisible(false);
    setIsDirectHostVisible(false);
    setIsPasteLinkVisible(false);
  }, []);

  const goBackToAddConnectionMethods = useCallback(() => {
    setIsDirectHostVisible(false);
    setIsPasteLinkVisible(false);
    setIsAddHostMethodVisible(true);
  }, []);

  const handleAddHost = useCallback(() => {
    const opener = document.activeElement;
    addHostOpenerRef.current = opener instanceof HTMLElement ? opener : null;
    setIsAddHostMethodVisible(true);
  }, []);

  useEffect(() => {
    if (!openAddHostIntent || lastOpenedAddHostIntentRef.current === openAddHostIntent) {
      return;
    }
    lastOpenedAddHostIntentRef.current = openAddHostIntent;
    if (openAddHostIntent.startsWith("pair-link")) {
      setIsAddHostMethodVisible(false);
      setIsDirectHostVisible(false);
      setIsPasteLinkVisible(true);
      return;
    }
    if (openAddHostIntent.startsWith("direct")) {
      setIsAddHostMethodVisible(false);
      addHostOpenerRef.current = null;
      setIsDirectHostVisible(true);
      setIsPasteLinkVisible(false);
      return;
    }
    handleAddHost();
  }, [handleAddHost, openAddHostIntent]);

  const handleSelectDirectConnection = useCallback(() => {
    setIsAddHostMethodVisible(false);
    setIsDirectHostVisible(true);
  }, []);

  const handleSelectPasteLink = useCallback(() => {
    setIsAddHostMethodVisible(false);
    setIsPasteLinkVisible(true);
  }, []);

  const handleHostAdded = useCallback(
    ({ serverId }: { serverId: string }) => {
      setSelectedSettingsHostServerId(serverId);
      openDeviceHostSettings(serverId);
    },
    [setSelectedSettingsHostServerId],
  );

  const handleOpenDeviceHostSettings = useCallback((serverId: string) => {
    openDeviceHostSettings(serverId);
  }, []);

  const handleSelectSection = useCallback(
    (section: SettingsSectionSlug) => {
      runWhenAllowed(() => {
        const target = buildSettingsSectionRoute(section);
        if (isCompactLayout) {
          router.push(target);
        } else {
          router.replace(target);
        }
      });
    },
    [isCompactLayout, router, runWhenAllowed],
  );

  const handleSelectHost = useCallback(
    (serverId: string) => {
      runWhenAllowed(() => {
        setSelectedSettingsHostServerId(serverId);
        if (activeView.kind === "project") {
          const target = buildSettingsHostSectionRoute(serverId, "projects");
          if (isCompactLayout) {
            router.push(target);
          } else {
            router.replace(target);
          }
          return;
        }
        if (activeView.kind === "provider") {
          const target = buildSettingsHostSectionRoute(serverId, "providers");
          if (isCompactLayout) {
            router.push(target);
          } else {
            router.replace(target);
          }
          return;
        }
        if (activeView.kind !== "host") {
          return;
        }
        const target = buildSettingsHostSectionRoute(serverId, activeView.section);
        if (isCompactLayout) {
          router.push(target);
        } else {
          router.replace(target);
        }
      });
    },
    [activeView, isCompactLayout, router, runWhenAllowed, setSelectedSettingsHostServerId],
  );

  const handleSelectHostSection = useCallback(
    (section: HostSectionSlug) => {
      runWhenAllowed(() => {
        if (!activeHostServerId) {
          handleAddHost();
          return;
        }
        const target = buildSettingsHostSectionRoute(activeHostServerId, section);
        if (isCompactLayout) {
          router.push(target);
        } else {
          router.replace(target);
        }
      });
    },
    [activeHostServerId, handleAddHost, isCompactLayout, router, runWhenAllowed],
  );

  const handleHostRemoved = useCallback(() => {
    const fallback = buildSettingsSectionRoute("hosts");
    if (isCompactLayout) {
      router.dismissTo(fallback);
    } else {
      router.replace(fallback);
    }
  }, [isCompactLayout, router]);

  const handleBackFromDetail = useCallback(() => {
    runWhenAllowed(() => {
      if (activeView.kind === "deviceHost" && !isCompactLayout) {
        router.replace(buildSettingsSectionRoute("hosts"));
        return;
      }
      returnFromSettings(activeView);
    });
  }, [activeView, isCompactLayout, router, runWhenAllowed]);

  const handleBackToWorkspace = useCallback(() => {
    runWhenAllowed(() => {
      returnFromSettings({ kind: "root" });
    });
  }, [runWhenAllowed]);

  const detailHeader = resolveSettingsDetailHeader(activeView, t);

  const content = renderSettingsContent({
    activeView,
    settings,
    appVersionText,
    isCompactLayout,
    onBackFromDetail: handleBackFromDetail,
    onHostRemoved: handleHostRemoved,
    onSelectHost: handleOpenDeviceHostSettings,
    onAddHost: handleAddHost,
    onLanguageChange: handleLanguageChange,
    onVimKeybindingsChange: handleVimKeybindingsChange,
    onTerminalScrollbackLinesChange: handleTerminalScrollbackLinesChange,
  });

  if (settingsLoading) {
    return (
      <div className="flex h-full flex-1 items-center justify-center bg-background">
        <span className="text-sm text-foreground">{t("settings.loading")}</span>
      </div>
    );
  }

  const hasInlineDetailHeader =
    activeView.kind === "provider" ||
    activeView.kind === "deviceHost" ||
    (activeView.kind === "host" && activeView.section === "providers");
  const desktopPageHeading =
    detailHeader && !hasInlineDetailHeader ? (
      <div className="mb-7 flex items-center justify-between gap-4">
        <h1
          className="ml-1 min-w-0 truncate text-[26px] leading-8 font-normal text-foreground"
          data-testid="settings-detail-header-title"
        >
          {detailHeader.title}
        </h1>
        {detailHeader.titleAccessory}
      </div>
    ) : null;

  const addHostModals = (
    <>
      <AddHostMethodModal
        visible={isAddHostMethodVisible}
        onClose={closeAddConnectionFlow}
        onDirectConnection={handleSelectDirectConnection}
        onPasteLink={handleSelectPasteLink}
      />
      <AddHostModal
        visible={isDirectHostVisible}
        onClose={closeAddConnectionFlow}
        onCancel={goBackToAddConnectionMethods}
        onSaved={handleHostAdded}
        returnFocusRef={isAddHostMethodVisible ? undefined : addHostOpenerRef}
      />
      <PairLinkModal
        visible={isPasteLinkVisible}
        onClose={closeAddConnectionFlow}
        onCancel={goBackToAddConnectionMethods}
        onSaved={handleHostAdded}
      />
    </>
  );

  // Mobile root: full-screen sidebar-as-list.
  if (isCompactLayout && activeView.kind === "root") {
    return (
      <div className="flex h-full min-h-0 flex-1 flex-col bg-background">
        <BackHeader title={t("settings.title")} onBack={handleBackToWorkspace} />
        <div className="min-h-0 flex-1 overflow-y-auto pb-[env(safe-area-inset-bottom)]">
          <SettingsSidebar
            view={activeView}
            onSelectSection={handleSelectSection}
            onSelectHostSection={handleSelectHostSection}
            onSelectHost={handleSelectHost}
            onAddHost={handleAddHost}
            onBackToWorkspace={handleBackToWorkspace}
            activeHostServerId={activeHostServerId}
            layout="mobile"
          />
        </div>
        {addHostModals}
      </div>
    );
  }

  if (isCompactLayout) {
    return (
      <div
        data-settings-surface=""
        className="group/settings flex h-full min-h-0 flex-1 flex-col bg-background"
      >
        <BackHeader
          title={detailHeader?.title}
          titleAccessory={detailHeader?.titleAccessory}
          onBack={handleBackFromDetail}
        />
        {renderDetailPane(activeView, content)}
        {addHostModals}
      </div>
    );
  }

  return (
    <div
      data-settings-surface=""
      className="group/settings flex h-full min-h-0 flex-1 flex-col"
      data-testid="settings-detail-pane"
    >
      <SidebarSlotPortal>
        <SettingsSidebar
          view={activeView}
          onSelectSection={handleSelectSection}
          onSelectHostSection={handleSelectHostSection}
          onSelectHost={handleSelectHost}
          onAddHost={handleAddHost}
          onBackToWorkspace={handleBackToWorkspace}
          activeHostServerId={activeHostServerId}
          layout="desktop"
        />
      </SidebarSlotPortal>
      <ScreenHeader borderless />
      {renderDetailPane(activeView, content, desktopPageHeading)}
      {addHostModals}
    </div>
  );
}
